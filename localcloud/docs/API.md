# API

All APIs live under `/v1` except `/healthz` and `/readyz`.

## Standard Error

```json
{
  "error": {
    "code": "ACCESS_DENIED",
    "message": "User is not authorized to perform this action",
    "requestId": "req_xxxx",
    "details": {}
  }
}
```

## Standard Success

Single resource:

```json
{ "data": {}, "requestId": "req_xxxx" }
```

List:

```json
{ "items": [], "pagination": { "limit": 50, "offset": 0, "total": 0 }, "requestId": "req_xxxx" }
```

## Current Context

`GET /v1/me` returns user, account, project, environment, and region. The frontend top bar reads this endpoint and does not hardcode context.

## Idempotency

Mutating `POST` and `DELETE` APIs support `Idempotency-Key`. Reusing the same key with the same authenticated actor, route, and request body replays the stored JSON response and sets `X-Idempotent-Replay: true`. Reusing the same key with a different body returns `409 IDEMPOTENCY_CONFLICT`.

## Fake Cost Model

The deterministic monthly pricing table is the same one in `README.md`. `GET /v1/costs` computes current active non-deleted resources only.

Phase 3A adds instance type costs and local public endpoint cost. Running and stopped instances count. Terminated/deleted instances and failed non-recoverable launches do not count.

## Compute APIs

Phase 3A adds:

- `GET /v1/compute/images`
- `GET /v1/compute/instance-types`
- `GET /v1/compute/workload-profiles`
- `GET /v1/instances`
- `POST /v1/instances`
- `GET /v1/instances/:id`
- `POST /v1/instances/:id/start`
- `POST /v1/instances/:id/stop`
- `POST /v1/instances/:id/restart`
- `POST /v1/instances/:id/sync`
- `DELETE /v1/instances/:id`
- `GET /v1/instances/:id/logs`
- `GET /v1/instances/:id/stats`
- `GET /v1/instances/:id/events`

`POST /v1/instances` supports `Idempotency-Key`. Responses include warnings for `:latest`, persistent-volume-required images, and large instance types. Detail responses redact sensitive environment values.

Provider errors use standard error shape with codes such as `PROVIDER_UNAVAILABLE`, `PROVIDER_TIMEOUT`, `PROVIDER_OPERATION_FAILED`, `IMAGE_PULL_FAILED`, `IP_POOL_EXHAUSTED`, `PUBLIC_PORT_POOL_EXHAUSTED`, and `RESOURCE_DRIFT_DETECTED`.

Logs are capped by tail and response size and return `truncated=true` when clipped. Stats are real one-shot Docker stats or a provider error.

## IaC Stack Guardrails

`validate`, `plan`, `apply`, and `destroy` use the V1 LocalCloud resource model. Stack templates are checked for schema errors, name references, CIDR containment and overlap, route targets, route table associations, and security group rule validity.

Stack `apply` performs a preflight check for every underlying resource action it needs, including VPC, subnet, route table, route, route table association, internet gateway, security group, and security group rule actions. It also checks aggregate quota impact before writing resources. Stack `destroy` requires the matching underlying delete, detach, disassociate, and revoke permissions before it mutates stack resources.
