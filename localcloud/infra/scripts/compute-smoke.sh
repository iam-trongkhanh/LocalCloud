#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/../.."
bash infra/scripts/ensure-env.sh

if ! docker version >/dev/null 2>&1; then
  echo "Docker provider unavailable: Docker daemon is not reachable" >&2
  exit 1
fi

docker compose -f infra/docker-compose.yml build api
docker compose -f infra/docker-compose.yml up -d postgres
docker compose -f infra/docker-compose.yml run --rm api go run github.com/pressly/goose/v3/cmd/goose@v3.24.1 -dir ./migrations postgres "postgres://localcloud:localcloud@postgres:5432/localcloud?sslmode=disable" up
docker compose -f infra/docker-compose.yml run --rm api go run ./cmd/seed
docker compose -f infra/docker-compose.yml up --build -d api

for _ in {1..60}; do
  if curl -fsS http://localhost:8080/readyz >/dev/null; then
    break
  fi
  sleep 1
done

cookie="$(mktemp)"
suffix="$(date +%s)"
second_octet=$(((suffix % 45) + 150))
third_octet=$((((suffix / 45) % 240) + 1))
instance_id=""
vpc_id=""
subnet_id=""
igw_id=""
rtb_id=""
route_id=""
assoc_id=""
sg_id=""
rule_id=""

json_field() {
  python3 -c 'import json,sys; data=json.load(sys.stdin); expr=sys.argv[1]; cur=data
for part in expr.split("."):
    if part:
        cur=cur[int(part)] if isinstance(cur, list) else cur.get(part)
print("" if cur is None else cur)' "$1"
}

cleanup_all() {
  if [ -n "$instance_id" ]; then
    curl -sS -X DELETE -b "$cookie" "http://localhost:8080/v1/instances/$instance_id" >/dev/null || true
  fi
  [ -n "$rule_id" ] && curl -sS -X DELETE -b "$cookie" "http://localhost:8080/v1/security-groups/$sg_id/rules/$rule_id" >/dev/null || true
  [ -n "$assoc_id" ] && curl -sS -X DELETE -b "$cookie" "http://localhost:8080/v1/route-table-associations/$assoc_id" >/dev/null || true
  [ -n "$route_id" ] && curl -sS -X DELETE -b "$cookie" "http://localhost:8080/v1/route-tables/$rtb_id/routes/$route_id" >/dev/null || true
  [ -n "$igw_id" ] && curl -sS -X POST -b "$cookie" "http://localhost:8080/v1/internet-gateways/$igw_id/detach" >/dev/null || true
  [ -n "$igw_id" ] && curl -sS -X DELETE -b "$cookie" "http://localhost:8080/v1/internet-gateways/$igw_id" >/dev/null || true
  [ -n "$subnet_id" ] && curl -sS -X DELETE -b "$cookie" "http://localhost:8080/v1/subnets/$subnet_id" >/dev/null || true
  [ -n "$rtb_id" ] && curl -sS -X DELETE -b "$cookie" "http://localhost:8080/v1/route-tables/$rtb_id" >/dev/null || true
  [ -n "$sg_id" ] && curl -sS -X DELETE -b "$cookie" "http://localhost:8080/v1/security-groups/$sg_id" >/dev/null || true
  [ -n "$vpc_id" ] && curl -sS -X DELETE -b "$cookie" "http://localhost:8080/v1/vpcs/$vpc_id" >/dev/null || true
}
trap cleanup_all EXIT

curl -fsS -c "$cookie" -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"admin123"}' \
  http://localhost:8080/v1/auth/login >/dev/null

provider_json="$(curl -fsS -b "$cookie" http://localhost:8080/v1/provider-capabilities)"
docker_healthy="$(python3 -c 'import json,sys; data=json.load(sys.stdin); docker=next((p for p in data["data"]["providers"] if p["name"]=="docker"), None); print(bool(docker and docker["enabled"] and docker["healthy"])); print("" if not docker else docker.get("reason",""), file=sys.stderr)' <<<"$provider_json")"
if [ "$docker_healthy" != "True" ]; then
  echo "Docker provider is not healthy; compute-smoke requires Docker socket access" >&2
  exit 1
fi

vpc_id="$(curl -fsS -b "$cookie" -H 'Content-Type: application/json' \
  -d "{\"name\":\"compute-vpc-$suffix\",\"cidr\":\"10.$second_octet.$third_octet.0/24\"}" \
  http://localhost:8080/v1/vpcs | json_field data.id)"
subnet_id="$(curl -fsS -b "$cookie" -H 'Content-Type: application/json' \
  -d "{\"name\":\"compute-public-$suffix\",\"vpcId\":\"$vpc_id\",\"cidr\":\"10.$second_octet.$third_octet.0/25\",\"availabilityZone\":\"local-1a\",\"public\":true}" \
  http://localhost:8080/v1/subnets | json_field data.id)"
igw_id="$(curl -fsS -b "$cookie" -H 'Content-Type: application/json' \
  -d "{\"name\":\"compute-igw-$suffix\"}" \
  http://localhost:8080/v1/internet-gateways | json_field data.id)"
curl -fsS -b "$cookie" -H 'Content-Type: application/json' \
  -d "{\"vpcId\":\"$vpc_id\"}" \
  "http://localhost:8080/v1/internet-gateways/$igw_id/attach" >/dev/null
rtb_id="$(curl -fsS -b "$cookie" -H 'Content-Type: application/json' \
  -d "{\"name\":\"compute-rt-$suffix\",\"vpcId\":\"$vpc_id\"}" \
  http://localhost:8080/v1/route-tables | json_field data.id)"
curl -fsS -b "$cookie" -H 'Content-Type: application/json' \
  -d "{\"destinationCidr\":\"0.0.0.0/0\",\"targetType\":\"internet_gateway\",\"targetId\":\"$igw_id\"}" \
  "http://localhost:8080/v1/route-tables/$rtb_id/routes" | json_field data.id >/tmp/localcloud-compute-route-id
route_id="$(cat /tmp/localcloud-compute-route-id)"
curl -fsS -b "$cookie" -H 'Content-Type: application/json' \
  -d "{\"routeTableId\":\"$rtb_id\",\"subnetId\":\"$subnet_id\"}" \
  http://localhost:8080/v1/route-table-associations | json_field data.id >/tmp/localcloud-compute-assoc-id
assoc_id="$(cat /tmp/localcloud-compute-assoc-id)"

public_ready="$(curl -fsS -b "$cookie" "http://localhost:8080/v1/subnets/$subnet_id" | json_field data.publicReady)"
if [ "$public_ready" != "true" ] && [ "$public_ready" != "True" ]; then
  echo "subnet did not become public_ready=true" >&2
  exit 1
fi

sg_id="$(curl -fsS -b "$cookie" -H 'Content-Type: application/json' \
  -d "{\"name\":\"compute-sg-$suffix\",\"vpcId\":\"$vpc_id\"}" \
  http://localhost:8080/v1/security-groups | json_field data.id)"
curl -fsS -b "$cookie" -H 'Content-Type: application/json' \
  -d '{"direction":"inbound","protocol":"tcp","fromPort":80,"toPort":80,"sourceCidr":"0.0.0.0/0"}' \
  "http://localhost:8080/v1/security-groups/$sg_id/rules" | json_field data.id >/tmp/localcloud-compute-rule-id
rule_id="$(cat /tmp/localcloud-compute-rule-id)"

launch_body="{\"name\":\"compute-nginx-$suffix\",\"imageId\":\"nginx:alpine\",\"instanceType\":\"lc.micro\",\"vpcId\":\"$vpc_id\",\"subnetId\":\"$subnet_id\",\"securityGroupIds\":[\"$sg_id\"],\"publicEndpoint\":{\"enabled\":true,\"containerPort\":80,\"protocol\":\"http\"},\"env\":{\"APP_ENV\":\"smoke\"}}"
launch_json="$(curl -fsS -b "$cookie" -H 'Content-Type: application/json' -H "Idempotency-Key: compute-smoke-$suffix" \
  -d "$launch_body" http://localhost:8080/v1/instances)"
instance_id="$(json_field data.instance.id <<<"$launch_json")"
status="$(json_field data.instance.status <<<"$launch_json")"
if [ "$status" != "RUNNING" ]; then
  echo "expected instance RUNNING after inline reconcile, got $status" >&2
  echo "$launch_json" >&2
  exit 1
fi

detail="$(curl -fsS -b "$cookie" "http://localhost:8080/v1/instances/$instance_id")"
container_id="$(json_field data.providerBinding.providerResourceId <<<"$detail")"
test -n "$container_id"

curl -fsS -b "$cookie" "http://localhost:8080/v1/instances/$instance_id/logs?tail=100" >/dev/null
curl -fsS -b "$cookie" "http://localhost:8080/v1/instances/$instance_id/stats" >/dev/null

curl -fsS -X POST -b "$cookie" "http://localhost:8080/v1/instances/$instance_id/stop" >/dev/null
curl -fsS -X POST -b "$cookie" "http://localhost:8080/v1/instances/$instance_id/start" >/dev/null
after_start="$(curl -fsS -b "$cookie" "http://localhost:8080/v1/instances/$instance_id" | json_field data.providerBinding.providerResourceId)"
if [ "$after_start" != "$container_id" ]; then
  echo "start did not keep the same Docker container" >&2
  exit 1
fi
curl -fsS -X POST -b "$cookie" "http://localhost:8080/v1/instances/$instance_id/restart" >/dev/null
curl -fsS -X POST -b "$cookie" "http://localhost:8080/v1/instances/$instance_id/sync" >/dev/null
curl -fsS -b "$cookie" "http://localhost:8080/v1/instances/$instance_id/events" >/dev/null
curl -fsS -X DELETE -b "$cookie" "http://localhost:8080/v1/instances/$instance_id" >/dev/null
trap - EXIT

if docker ps -a --filter "label=localcloud.instance_id=$instance_id" --format '{{.ID}}' | grep -q .; then
  echo "LocalCloud container still exists after terminate" >&2
  exit 1
fi

active_ip="$(docker compose -f infra/docker-compose.yml exec -T postgres psql -U localcloud -d localcloud -tAc "select count(*) from ip_allocations where resource_id='$instance_id' and released_at is null")"
active_port="$(docker compose -f infra/docker-compose.yml exec -T postgres psql -U localcloud -d localcloud -tAc "select count(*) from public_port_allocations where resource_id='$instance_id' and released_at is null")"
test "$active_ip" = "0"
test "$active_port" = "0"

curl -fsS -b "$cookie" http://localhost:8080/v1/usage >/dev/null
curl -fsS -b "$cookie" http://localhost:8080/v1/costs >/dev/null
curl -fsS -b "$cookie" 'http://localhost:8080/v1/audit-events?limit=500' | grep -q 'compute:LaunchInstance'

curl -fsS -X DELETE -b "$cookie" "http://localhost:8080/v1/security-groups/$sg_id/rules/$rule_id" >/dev/null || true
curl -fsS -X DELETE -b "$cookie" "http://localhost:8080/v1/route-table-associations/$assoc_id" >/dev/null || true
curl -fsS -X DELETE -b "$cookie" "http://localhost:8080/v1/route-tables/$rtb_id/routes/$route_id" >/dev/null || true
curl -fsS -X POST -b "$cookie" "http://localhost:8080/v1/internet-gateways/$igw_id/detach" >/dev/null || true
curl -fsS -X DELETE -b "$cookie" "http://localhost:8080/v1/internet-gateways/$igw_id" >/dev/null || true
curl -fsS -X DELETE -b "$cookie" "http://localhost:8080/v1/subnets/$subnet_id" >/dev/null || true
curl -fsS -X DELETE -b "$cookie" "http://localhost:8080/v1/route-tables/$rtb_id" >/dev/null || true
curl -fsS -X DELETE -b "$cookie" "http://localhost:8080/v1/security-groups/$sg_id" >/dev/null || true
curl -fsS -X DELETE -b "$cookie" "http://localhost:8080/v1/vpcs/$vpc_id" >/dev/null || true

echo "compute smoke passed"
