# Architecture

LocalCloud Console is a local cloud control plane:

- Web console calls only the backend REST API.
- API owns authentication, IAM authorization, validation, quota checks, desired-state writes, audit events, idempotency storage, and reconcile job creation.
- PostgreSQL stores desired state, actual state, audit events, quotas, cost records, sessions, and access-key metadata.
- Reconciliation updates logical actual state for V1 resources. Handlers do not create provider runtime resources directly.

## Request Flow

1. Generate or propagate `request_id`.
2. Authenticate session or access key.
3. Resolve account, project, environment, and region.
4. Validate body.
5. Evaluate IAM action.
6. Check quota and idempotency where applicable.
7. Write desired state, audit event, usage record, and reconcile job transactionally where possible.
8. Reconciler updates `actual_state` and lifecycle status.
9. Return a standard response with `requestId`.

## Desired State vs Actual State

`desired_spec` is written by API/UI/CLI/IaC. `actual_state` is written by the reconciler. In V1, actual state is logical and usually mirrors desired state after validation.

## IaC Execution

IaC stacks are not a bypass around governance. The API parses the YAML template, validates semantic relationships, checks the caller against the underlying VPC/IAM actions implied by the template, checks aggregate quota impact, writes stack resources, records audit and usage, and enqueues reconcile jobs for logical resources. Destroy follows the reverse dependency order and requires the underlying delete/detach/revoke permissions before changing state.
