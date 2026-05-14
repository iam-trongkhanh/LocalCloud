-- name: ReadyBaseTables :many
select table_name::text
from information_schema.tables
where table_schema = 'public'
  and table_name = any(sqlc.arg(table_names)::text[])
order by table_name;

-- name: CountOrganizations :one
select count(*)::int
from organizations;

-- name: ListProviderCapabilities :many
select
  name,
  enabled,
  healthy,
  coalesce(version, '')::text as version,
  reason,
  required_for_services
from provider_capabilities
order by name;
