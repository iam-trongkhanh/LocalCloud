# LocalCloud Console

LocalCloud Console is a local-first cloud control plane for Cloud, DevOps, and Platform Engineering practice. It is not a CI/CD dashboard. V1 implements IAM, audit, quotas, deterministic fake cost, provider capability awareness, reconcile jobs, resource explorer, VPC/networking resources, IaC, and an access-key authenticated CLI.

Phase 3-5 services appear as planned or disabled only. They do not show mock runtime resources.

## Quick Start

```bash
cd localcloud
cp apps/api/.env.example apps/api/.env
cp apps/web/.env.example apps/web/.env
make doctor
make migrate
make seed
make dev
```

Open the web console at `http://localhost:5173`.

Default local login:

- username: `admin`
- password: `admin123`

This seed password is intentionally insecure and only for local development.

## Acceptance Commands

```bash
make doctor
make dev
make migrate
make seed
make test
make e2e
make cli-smoke
```

`make dev` starts PostgreSQL, API, and Web through Docker Compose. `make migrate` runs goose migrations. `make seed` inserts the local org/account/project/environment, admin user, seed policies, quotas, and disabled provider capabilities.

## CLI

Build or run the CLI from `apps/cli`:

```bash
localcloud auth configure --endpoint http://localhost:8080 --access-key-id <id> --secret-access-key <secret>
localcloud auth whoami
localcloud vpc create --name dev-vpc --cidr 10.0.0.0/16
localcloud stack plan --file examples/vpc.yaml
localcloud stack apply --file examples/vpc.yaml
```

The CLI uses local development headers `X-LC-Access-Key-Id` and `X-LC-Secret-Access-Key`. V1 does not claim AWS SigV4 compatibility.

## Fake Local Cost Model

Costs are deterministic local simulation only:

| Resource | Monthly cost |
| --- | ---: |
| VPC | 0.00 |
| Subnet | 0.05 |
| Route table | 0.05 |
| Route | 0.01 |
| Internet gateway | 0.10 |
| Security group | 0.03 |
| Security group rule | 0.005 |
| IaC stack | 0.02 |

Deleted resources do not count toward current estimated monthly cost.

## OpenAPI

The API contract is documented in `docs/openapi.yaml`. You can view it with any OpenAPI viewer or import it into an API client.

## Known Limitations

- V1 networking is a logical control plane and data model. It does not create real AWS networking or host network isolation.
- Runtime providers such as Kubernetes, MinIO, Prometheus, Loki, Argo CD, Jenkins, Docker provider, and a local registry are disabled in V1.
- Sessions and access-key auth are local-development mechanisms.
- Phase 3-5 service APIs return `501 NOT_IMPLEMENTED` unless implemented later.
