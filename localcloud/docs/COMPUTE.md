# Compute

Phase 3A implements EC2-like LocalCloud instances backed by real Docker containers. Each LocalCloud instance maps to one Docker container labelled with `localcloud.managed=true` and `localcloud.instance_id=i-xxxx`.

## Provider

Docker is enabled by `DOCKER_PROVIDER_ENABLED=true` and `DOCKER_HOST=unix:///var/run/docker.sock`. When the API runs in Docker Compose, `/var/run/docker.sock` is mounted into the API container. This is powerful host-level access and is intended only for local development.

If Docker is unavailable, Compute mutating APIs return `PROVIDER_UNAVAILABLE` and the UI disables provider actions.

## Lifecycle

Launch writes desired state, reserves a logical private IP, reserves a local public port if requested, writes audit and a reconcile job, commits, then reconciles through Docker. The reconciler pulls the image if needed, creates the container, starts it, syncs actual state, and marks allocations `ACTIVE`.

Stop, start, restart, sync, and terminate all create reconcile jobs. Start uses the same existing Docker container. Sync detects provider drift and sets `actual_state.providerMissing=true` when the container is missing. Terminate removes only containers with matching LocalCloud labels, then releases IP and port allocations.

Allocation statuses are `RESERVED`, `ACTIVE`, `RELEASED`, and `FAILED`.

## Runtime And Readiness

`runtime_status` reflects Docker container state. `readiness_status` is separate: `unknown`, `starting`, `ready`, `not_ready`, or `unsupported`. A running container does not imply the application is ready. HTTP local public endpoints may be probed briefly, but launch does not fail only because readiness is not ready.

## Images And Instance Types

Allowed images include `nginx:alpine`, `traefik/whoami`, `redis:alpine`, `busybox:latest`, `alpine:latest`, `jenkins/jenkins:lts-jdk21`, `sonarqube:community`, `registry:2`, `postgres:16-alpine`, `mysql:8`, and `gitea/gitea:latest`.

`:latest` tags are for learning only and may change over time. Required automated smoke tests use lightweight non-latest images.

Instance types range from `lc.nano` to `lc.2xlarge`. `lc.large` is 2 CPU / 4096MB, `lc.xlarge` is 4 CPU / 8192MB, and `lc.2xlarge` is 6 CPU / 12288MB. Large types may require increasing Docker Desktop memory allocation.

Jenkins requires at least `lc.large`; `lc.xlarge` is recommended if installing plugins or running builds. Jenkins, registry, SonarQube, PostgreSQL, MySQL, and Gitea normally need persistent storage. Phase 3A does not implement persistent volumes, so data may be lost when containers are removed.

## Networking

Compute uses VPC, subnet, and security group as LocalCloud logical control-plane resources. A LocalCloud private IP is allocated from the selected subnet CIDR, skipping the network address, broadcast address, simulated gateway, and simulated DNS/future IP. This private IP is not assigned to the Docker container interface.

Local public endpoints publish a Docker container port to `127.0.0.1:<host_port>` by default. They require:

- subnet `public=true`
- subnet `public_ready=true`
- a security group inbound rule allowing the selected TCP port from `0.0.0.0/0`
- public endpoint quota availability

Private subnets can still run instances, but cannot create local public endpoints.

## Security Restrictions

Phase 3A does not allow privileged containers, host network, host PID, host IPC, arbitrary bind mounts, Docker socket mounts, extra capabilities, or device mounts for managed instances. Command override is disabled unless `LOCALCLOUD_ALLOW_COMMAND_OVERRIDE=true`.

Sensitive environment variables with keys containing `PASSWORD`, `SECRET`, `TOKEN`, `KEY`, `CREDENTIAL`, or `AUTH` are redacted as `********` in API responses, UI review, and audit metadata.

## Logs, Stats, And Pulls

Logs are real Docker logs, default tail 100, max tail 1000, max response size 1MB. Stats use a one-shot Docker stats snapshot; LocalCloud does not fake metrics.

The reconciler pulls images that are not present locally. Pull failures from no internet, DNS, registry auth, timeout, unsupported platform, or rate limiting are reported as `IMAGE_PULL_FAILED`.

## Manual Cleanup

List LocalCloud containers:

```bash
docker ps -a --filter "label=localcloud.managed=true"
```

Find one instance:

```bash
docker ps -a --filter "label=localcloud.instance_id=i-xxxx"
```

Remove a leaked LocalCloud container manually:

```bash
docker rm -f <container_id>
```

Only remove containers with `localcloud.managed=true`.
