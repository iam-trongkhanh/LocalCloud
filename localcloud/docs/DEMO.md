# Demo

## Flow 1: IAM

1. Run `make migrate`, `make seed`, and `make dev`.
2. Login as `admin` / `admin123`.
3. Confirm the top bar shows `dev-account`, `default-project`, `dev`, and `local-1` from `/v1/me`.
4. Create user `dev-user`.
5. Create group `Developers`.
6. Add `dev-user` to `Developers`.
7. Create or use `DevNetworkAccess`.
8. Attach policy to the group.
9. Generate an access key and copy the secret once.
10. Confirm access key lists do not show the secret.

## Flow 2: Create Network

Create `dev-vpc`, public and private subnets, an IGW, route table, IGW route, route table association, and security groups. The public subnet starts with `public_ready=false` and becomes true only after the IGW route and association exist.

## Flow 3: Governance

View quota usage, deterministic fake cost, audit trail, permission simulator decisions, denied CLI events, and provider capabilities.

## Flow 4: IaC

```bash
localcloud stack plan --file examples/vpc.yaml
localcloud stack apply --file examples/vpc.yaml
localcloud stack destroy --id stack-xxxx
```

After destroy, quota and cost update because deleted resources no longer count.

## Flow 5: Phase 3A Compute

Prerequisites: Docker Desktop is running, Docker provider is healthy, a VPC exists, a public subnet has `public_ready=true`, and a security group allows inbound TCP 80 from `0.0.0.0/0`.

1. Open Provider Capabilities and confirm Docker is enabled and healthy. Kubernetes remains planned/disabled.
2. Go to Compute.
3. Launch `nginx:alpine` as `lc.micro` in the public-ready subnet.
4. Enable a local public endpoint on container port 80. It binds to `127.0.0.1` by default.
5. Wait for the reconcile job to finish. The instance should become `RUNNING`.
6. Open the local public endpoint, then view real Docker logs, stats, instance events, audit events, quota, and cost.
7. Stop, start, restart, sync, and terminate the instance. Start keeps the same Docker container. Terminate removes the container and releases IP and port allocations.

Jenkins demo: choose `jenkins/jenkins:lts-jdk21`. `lc.medium` must be rejected; `lc.large` is the minimum and `lc.xlarge` is recommended. Jenkins may keep running while application readiness is still starting. LocalCloud does not claim persistent Jenkins data and does not show a fake initial-password button.
