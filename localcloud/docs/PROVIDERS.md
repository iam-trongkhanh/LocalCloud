# Providers

Provider capabilities are exposed at:

```http
GET /v1/provider-capabilities
```

V1 returns disabled/unhealthy provider records for Docker, Kubernetes, MinIO, Prometheus, Loki, Alertmanager, Argo CD, Jenkins, and local registry. These records guide UI planned/disabled states and prevent fake runtime actions.

Future phases can enable providers only when health checks and real resource behavior are implemented.
