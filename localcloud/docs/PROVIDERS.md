# Providers

Provider capabilities are exposed at:

```http
GET /v1/provider-capabilities
```

Phase 3A reports Docker dynamically. Docker is enabled when configured and healthy only when the daemon is reachable through `DOCKER_HOST`. If the API runs in Compose, the Docker socket is mounted into the API container.

Docker socket access gives the API container powerful host-level control. This is local-development only.

Kubernetes remains planned/disabled for Phase 3A. MinIO, Prometheus, Loki, Alertmanager, Argo CD, Jenkins service integration, and local registry service integration also remain planned/disabled. Jenkins can be launched only as a Docker-backed Compute workload, not as a LocalCloud DevOps service.

Future phases can enable providers only when health checks and real resource behavior are implemented.
