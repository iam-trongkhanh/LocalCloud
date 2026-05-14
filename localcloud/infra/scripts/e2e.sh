#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/../.."
bash infra/scripts/ensure-env.sh
docker compose -f infra/docker-compose.yml build api
docker compose -f infra/docker-compose.yml up -d postgres
docker compose -f infra/docker-compose.yml run --rm api go run github.com/pressly/goose/v3/cmd/goose@v3.24.1 -dir ./migrations postgres "postgres://localcloud:localcloud@postgres:5432/localcloud?sslmode=disable" up
docker compose -f infra/docker-compose.yml run --rm api go run ./cmd/seed
docker compose -f infra/docker-compose.yml up --build -d api

for i in {1..60}; do
  if curl -fsS http://localhost:8080/readyz >/dev/null; then
    break
  fi
  sleep 1
done

cookie="$(mktemp)"
suffix="$(date +%s)"
second_octet=$(( (suffix % 55) + 200 ))
third_octet=$(( ((suffix / 55) % 250) + 1 ))
curl -fsS -c "$cookie" -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"admin123"}' \
  http://localhost:8080/v1/auth/login >/tmp/localcloud-login.json

cleanup_smoke_resources() {
  for igw_id in $(curl -fsS -b "$cookie" 'http://localhost:8080/v1/internet-gateways?limit=500' | python3 -c 'import json,sys; data=json.load(sys.stdin); [print(i["id"]) for i in data.get("items", []) if i.get("name", "").startswith("e2e-igw")]'); do
    curl -fsS -X POST -b "$cookie" "http://localhost:8080/v1/internet-gateways/$igw_id/detach" >/dev/null || true
    curl -fsS -X DELETE -b "$cookie" "http://localhost:8080/v1/internet-gateways/$igw_id" >/dev/null || true
  done
  for subnet_id in $(curl -fsS -b "$cookie" 'http://localhost:8080/v1/subnets?limit=500' | python3 -c 'import json,sys; data=json.load(sys.stdin); [print(i["id"]) for i in data.get("items", []) if i.get("name", "").startswith("e2e-public")]'); do
    curl -fsS -X DELETE -b "$cookie" "http://localhost:8080/v1/subnets/$subnet_id" >/dev/null || true
  done
  for vpc_id in $(curl -fsS -b "$cookie" 'http://localhost:8080/v1/vpcs?limit=500' | python3 -c 'import json,sys; data=json.load(sys.stdin); [print(i["id"]) for i in data.get("items", []) if i.get("name", "").startswith(("e2e-vpc", "cli-vpc"))]'); do
    curl -fsS -X DELETE -b "$cookie" "http://localhost:8080/v1/vpcs/$vpc_id" >/dev/null || true
  done
}

cleanup_smoke_resources

vpc_body="{\"name\":\"e2e-vpc-$suffix\",\"cidr\":\"10.$second_octet.$third_octet.0/24\",\"tags\":{\"owner\":\"e2e\",\"run\":\"$suffix\"}}"
vpc_first="$(curl -fsS -b "$cookie" -H 'Content-Type: application/json' -H "Idempotency-Key: e2e-vpc-$suffix" \
  -d "$vpc_body" http://localhost:8080/v1/vpcs)"
vpc_second="$(curl -fsS -b "$cookie" -H 'Content-Type: application/json' -H "Idempotency-Key: e2e-vpc-$suffix" \
  -d "$vpc_body" http://localhost:8080/v1/vpcs)"
vpc_id="$(python3 -c 'import json,sys; print(json.load(sys.stdin)["data"]["id"])' <<<"$vpc_first")"
vpc_second_id="$(python3 -c 'import json,sys; print(json.load(sys.stdin)["data"]["id"])' <<<"$vpc_second")"
test "$vpc_id" = "$vpc_second_id"
conflict_status="$(curl -sS -o /tmp/localcloud-idempotency-conflict.json -w '%{http_code}' -b "$cookie" -H 'Content-Type: application/json' -H "Idempotency-Key: e2e-vpc-$suffix" \
  -d "{\"name\":\"e2e-vpc-conflict-$suffix\",\"cidr\":\"10.$second_octet.$third_octet.0/24\"}" http://localhost:8080/v1/vpcs)"
test "$conflict_status" = "409"

igw_json="$(curl -fsS -b "$cookie" -H 'Content-Type: application/json' \
  -d "{\"name\":\"e2e-igw-$suffix\"}" http://localhost:8080/v1/internet-gateways)"
igw_id="$(python3 -c 'import json,sys; print(json.load(sys.stdin)["data"]["id"])' <<<"$igw_json")"
attach_json="$(curl -fsS -b "$cookie" -H 'Content-Type: application/json' \
  -d "{\"vpcId\":\"$vpc_id\"}" "http://localhost:8080/v1/internet-gateways/$igw_id/attach")"
attach_job="$(python3 -c 'import json,sys; print(json.load(sys.stdin)["data"]["reconcileJobId"])' <<<"$attach_json")"
curl -fsS -b "$cookie" "http://localhost:8080/v1/reconcile-jobs/$attach_job" >/dev/null
curl -fsS -X POST -b "$cookie" "http://localhost:8080/v1/internet-gateways/$igw_id/detach" >/dev/null
curl -fsS -X DELETE -b "$cookie" "http://localhost:8080/v1/internet-gateways/$igw_id" >/dev/null

subnet_id="$(curl -fsS -b "$cookie" -H 'Content-Type: application/json' \
  -d "{\"name\":\"e2e-public-$suffix\",\"vpcId\":\"$vpc_id\",\"cidr\":\"10.$second_octet.$third_octet.0/25\",\"availabilityZone\":\"local-1a\",\"public\":true}" \
  http://localhost:8080/v1/subnets | python3 -c 'import json,sys; print(json.load(sys.stdin)["data"]["id"])')"

ready="$(curl -fsS -b "$cookie" "http://localhost:8080/v1/subnets/$subnet_id" | python3 -c 'import json,sys; print(json.load(sys.stdin)["data"]["publicReady"])')"
test "$ready" = "False" -o "$ready" = "false"

curl -fsS -b "$cookie" http://localhost:8080/v1/provider-capabilities >/dev/null
curl -fsS -b "$cookie" http://localhost:8080/v1/resources >/dev/null
tagged_resource="$(curl -fsS -b "$cookie" 'http://localhost:8080/v1/resources?tag=owner=e2e' | python3 -c 'import json,sys; data=json.load(sys.stdin); print(any(i.get("id") == "'"$vpc_id"'" and i.get("tags", {}).get("owner") == "e2e" for i in data.get("items", [])))')"
test "$tagged_resource" = "True"
curl -fsS -b "$cookie" http://localhost:8080/v1/costs >/dev/null

echo "e2e passed"
