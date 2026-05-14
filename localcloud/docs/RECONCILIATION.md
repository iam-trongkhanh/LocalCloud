# Reconciliation

Every mutating resource operation writes desired state and creates a reconcile job.

Resource statuses include `CREATING`, `ACTIVE`, `DELETING`, `DELETED`, `FAILED`, `RECONCILE_PENDING`, `RECONCILE_FAILED`, and `DISABLED`.

Reconcile job statuses include `PENDING`, `RUNNING`, `SUCCEEDED`, `FAILED`, `RETRYING`, and `CANCELLED`.

V1 uses a simple local logical reconciler. It validates desired state and marks resources active or deleted. Future provider integrations can replace this with real provider sync loops and backoff retries.

Create, update, attach, detach, associate, disassociate, delete, apply, and destroy operations return or record reconcile jobs where they mutate logical resource state. Internet gateway attach/detach is modeled as an `update` reconcile operation because the gateway resource remains active while its desired attachment changes.

Mutating `POST` and `DELETE` requests may include `Idempotency-Key`. Successful responses are stored per actor, route, key, and request hash. Reusing the same key and body replays the stored JSON response; reusing the same key with a different body returns `IDEMPOTENCY_CONFLICT`.

Read jobs with:

```http
GET /v1/reconcile-jobs/{id}
```
