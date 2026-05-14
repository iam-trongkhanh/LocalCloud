# IAM

Policies use this format:

```json
{
  "Version": "2026-05-13",
  "Statement": [
    { "Effect": "Allow", "Action": ["vpc:CreateVpc"], "Resource": "*" }
  ]
}
```

Evaluation order is explicit deny, then allow, then default deny. Actions and resources support exact matches and `*` wildcards. User and group policies are both evaluated.

Seed policies:

- `AdministratorAccess`: `Action: "*", Resource: "*"`
- `ReadOnlyAccess`: read-only IAM, VPC, IaC, resource, audit, quota, billing, provider, and reconcile actions.
- `DevNetworkAccess`: networking create/list/read actions, IaC stack actions, and governance read actions.
- `ComputeDeveloperAccess`: list image/type/profile metadata, launch/get/start/stop/restart/sync/terminate instances, read logs/stats/events, read required VPC resources, and read governance endpoints.

Compute route actions include `compute:ListImages`, `compute:ListInstanceTypes`, `compute:ListWorkloadProfiles`, `compute:ListInstances`, `compute:LaunchInstance`, `compute:GetInstance`, `compute:StartInstance`, `compute:StopInstance`, `compute:RestartInstance`, `compute:SyncInstance`, `compute:TerminateInstance`, `compute:GetInstanceLogs`, `compute:GetInstanceStats`, and `compute:ListInstanceEvents`.

`compute:SyncInstance` mutates actual provider state and is intentionally not part of `ReadOnlyAccess`.

The permission simulator calls `POST /v1/iam/simulate` and returns `ALLOW`, `DENY_EXPLICIT`, or `DENY_DEFAULT` plus matched statements.
