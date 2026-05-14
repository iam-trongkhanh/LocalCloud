# LocalCloud Console

LocalCloud Console is a local-first cloud control plane for Cloud, DevOps, and Platform Engineering practice. It is not a CI/CD dashboard. V1 implements IAM, audit, quotas, deterministic fake cost, provider capability awareness, reconcile jobs, resource explorer, VPC/networking resources, IaC, and an access-key authenticated CLI.

Phase 3A adds Docker-backed Compute: EC2-like LocalCloud instances backed by real local Docker containers. Kubernetes, Storage, Database service, Monitoring, DevOps, and persistent volumes remain planned or disabled only. They do not show mock runtime resources.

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
make compute-smoke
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
localcloud compute images list
localcloud instance launch --name web-1 --image nginx:alpine --type lc.micro --vpc vpc-xxxx --subnet subnet-xxxx --sg sg-xxxx --public --port 80
localcloud instance logs --id i-xxxx --tail 100
localcloud instance terminate --id i-xxxx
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
| lc.nano instance | 0.05 |
| lc.micro instance | 0.10 |
| lc.small instance | 0.20 |
| lc.medium instance | 0.50 |
| lc.large instance | 1.00 |
| lc.xlarge instance | 2.00 |
| lc.2xlarge instance | 3.50 |
| Local public endpoint | 0.10 |

Deleted resources do not count toward current estimated monthly cost.

## OpenAPI

The API contract is documented in `docs/openapi.yaml`. You can view it with any OpenAPI viewer or import it into an API client.

## Known Limitations

- V1 networking is a logical control plane and data model. It does not create real AWS networking or host network isolation.
- Phase 3A Compute uses Docker containers, not VMs or real EC2.
- Docker socket access gives the API container powerful host-level control and is only intended for local development.
- Docker Desktop on macOS may need 16GB to 24GB memory for heavy DevOps workloads. Do not allocate all host RAM to Docker.
- First image launch may need internet access to pull the image. `:latest` tags are allowed for learning but are not used in required smoke tests.
- Local public endpoints bind to `127.0.0.1` by default. They are not internet endpoints.
- LocalCloud private IPs are logical control-plane IPs, not Docker bridge interface IPs.
- Runtime readiness is separate from Docker running state and is not claimed ready unless verified.
- Jenkins can run as a Compute workload with `jenkins/jenkins:lts-jdk21`, but data is not persistent in Phase 3A. Its initial admin password appears in real Docker logs or inside the container at `/var/jenkins_home/secrets/initialAdminPassword`; LocalCloud does not show a fake password button.
- Persistent volumes, Kubernetes, MinIO, Prometheus, Loki, Argo CD, Jenkins service integration, and local registry service behavior remain planned/disabled unless implemented later.
- Sessions and access-key auth are local-development mechanisms.
- Phase 3-5 service APIs return `501 NOT_IMPLEMENTED` unless implemented later.
