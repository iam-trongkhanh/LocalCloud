#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/../.."
bash infra/scripts/ensure-env.sh
docker compose -f infra/docker-compose.yml build api cli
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

suffix="$(date +%s)"
second_octet=$(( (suffix % 55) + 200 ))
third_octet=$(( ((suffix / 55) % 250) + 1 ))
cookie="$(mktemp)"
curl -fsS -c "$cookie" -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"admin123"}' \
  http://localhost:8080/v1/auth/login >/dev/null

cleanup_smoke_resources() {
  for subnet_id in $(curl -fsS -b "$cookie" 'http://localhost:8080/v1/subnets?limit=500' | python3 -c 'import json,sys; data=json.load(sys.stdin); [print(i["id"]) for i in data.get("items", []) if i.get("name", "").startswith("e2e-public")]'); do
    curl -fsS -X DELETE -b "$cookie" "http://localhost:8080/v1/subnets/$subnet_id" >/dev/null || true
  done
  for vpc_id in $(curl -fsS -b "$cookie" 'http://localhost:8080/v1/vpcs?limit=500' | python3 -c 'import json,sys; data=json.load(sys.stdin); [print(i["id"]) for i in data.get("items", []) if i.get("name", "").startswith(("e2e-vpc", "cli-vpc"))]'); do
    curl -fsS -X DELETE -b "$cookie" "http://localhost:8080/v1/vpcs/$vpc_id" >/dev/null || true
  done
}

cleanup_smoke_resources

user_id="$(curl -fsS -b "$cookie" -H 'Content-Type: application/json' \
  -d "{\"username\":\"dev-user-$suffix\"}" http://localhost:8080/v1/iam/users | python3 -c 'import json,sys; print(json.load(sys.stdin)["data"]["id"])')"

policy="{\"name\":\"CliVpcOnly-$suffix\",\"document\":{\"Version\":\"2026-05-13\",\"Statement\":[{\"Effect\":\"Allow\",\"Action\":[\"vpc:CreateVpc\",\"vpc:ListVpcs\",\"audit:ListEvents\"],\"Resource\":\"*\"}]}}"
policy_id="$(curl -fsS -b "$cookie" -H 'Content-Type: application/json' -d "$policy" http://localhost:8080/v1/iam/policies | python3 -c 'import json,sys; print(json.load(sys.stdin)["data"]["id"])')"
curl -fsS -b "$cookie" -H 'Content-Type: application/json' \
  -d "{\"policyId\":\"$policy_id\",\"principalType\":\"user\",\"principalId\":\"$user_id\"}" \
  http://localhost:8080/v1/iam/attach-policy >/dev/null

key_json="$(curl -fsS -b "$cookie" -H 'Content-Type: application/json' \
  -d "{\"userId\":\"$user_id\"}" http://localhost:8080/v1/iam/access-keys)"
key_id="$(python3 -c 'import json,sys; print(json.load(sys.stdin)["data"]["accessKeyId"])' <<<"$key_json")"
secret="$(python3 -c 'import json,sys; print(json.load(sys.stdin)["data"]["secretAccessKey"])' <<<"$key_json")"

cfg="$(mktemp -d)"
export LOCALCLOUD_CONFIG_HOME="$cfg"
docker compose -f infra/docker-compose.yml run --rm -e LOCALCLOUD_CONFIG_HOME=/tmp/lc-cli -v "$cfg:/tmp/lc-cli" cli auth configure --endpoint http://api:8080 --access-key-id "$key_id" --secret-access-key "$secret"
docker compose -f infra/docker-compose.yml run --rm -e LOCALCLOUD_CONFIG_HOME=/tmp/lc-cli -v "$cfg:/tmp/lc-cli" cli vpc create --name "cli-vpc-$suffix" --cidr "10.$second_octet.$third_octet.0/24"
if docker compose -f infra/docker-compose.yml run --rm -e LOCALCLOUD_CONFIG_HOME=/tmp/lc-cli -v "$cfg:/tmp/lc-cli" cli sg create --name should-fail --vpc vpc-nope; then
  echo "expected sg create to fail"
  exit 1
fi
curl -fsS -b "$cookie" 'http://localhost:8080/v1/audit-events?result=DENIED' | grep -q 'DENIED'
echo "cli smoke passed"
