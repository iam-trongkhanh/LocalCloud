# Reconciliation

Every mutating resource operation writes desired state and creates a reconcile job.

Resource statuses include `CREATING`, `ACTIVE`, `DELETING`, `DELETED`, `FAILED`, `RECONCILE_PENDING`, `RECONCILE_FAILED`, and `DISABLED`.

Reconcile job statuses include `PENDING`, `RUNNING`, `SUCCEEDED`, `FAILED`, `RETRYING`, and `CANCELLED`.

V1 networking uses a simple local logical reconciler. It validates desired state and marks resources active or deleted.

Phase 3A Compute uses the same reconcile job model for real Docker provider actions. Launch pulls images if needed, creates and starts containers, then syncs actual state. Stop/start/restart/sync/terminate all create jobs. Failed launch cleanup releases reserved IP and public port allocations where safe.

Create, update, attach, detach, associate, disassociate, delete, apply, and destroy operations return or record reconcile jobs where they mutate logical resource state. Internet gateway attach/detach is modeled as an `update` reconcile operation because the gateway resource remains active while its desired attachment changes.

Mutating `POST` and `DELETE` requests may include `Idempotency-Key`. Successful responses are stored per actor, route, key, and request hash. Reusing the same key and body replays the stored JSON response; reusing the same key with a different body returns `IDEMPOTENCY_CONFLICT`.

Read jobs with:

```http
GET /v1/reconcile-jobs/{id}
```
