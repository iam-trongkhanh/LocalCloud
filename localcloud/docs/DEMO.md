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
