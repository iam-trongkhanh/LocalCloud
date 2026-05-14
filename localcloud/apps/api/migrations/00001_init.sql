-- +goose Up
CREATE TABLE organizations (
  id text PRIMARY KEY,
  name text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE accounts (
  id text PRIMARY KEY,
  organization_id text NOT NULL REFERENCES organizations(id),
  name text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE projects (
  id text PRIMARY KEY,
  account_id text NOT NULL REFERENCES accounts(id),
  name text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE environments (
  id text PRIMARY KEY,
  project_id text NOT NULL REFERENCES projects(id),
  name text NOT NULL,
  region text NOT NULL DEFAULT 'local-1',
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE users (
  id text PRIMARY KEY,
  account_id text NOT NULL REFERENCES accounts(id),
  username text NOT NULL,
  password_hash text,
  status text NOT NULL DEFAULT 'ACTIVE',
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  last_activity_at timestamptz,
  deleted_at timestamptz,
  UNIQUE (account_id, username)
);

CREATE TABLE groups (
  id text PRIMARY KEY,
  account_id text NOT NULL REFERENCES accounts(id),
  name text NOT NULL,
  description text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT 'ACTIVE',
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  deleted_at timestamptz,
  UNIQUE (account_id, name)
);

CREATE TABLE policies (
  id text PRIMARY KEY,
  account_id text NOT NULL REFERENCES accounts(id),
  name text NOT NULL,
  document jsonb NOT NULL,
  status text NOT NULL DEFAULT 'ACTIVE',
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  deleted_at timestamptz,
  UNIQUE (account_id, name)
);

CREATE TABLE user_groups (
  user_id text NOT NULL REFERENCES users(id),
  group_id text NOT NULL REFERENCES groups(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, group_id)
);

CREATE TABLE group_policies (
  group_id text NOT NULL REFERENCES groups(id),
  policy_id text NOT NULL REFERENCES policies(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (group_id, policy_id)
);

CREATE TABLE user_policies (
  user_id text NOT NULL REFERENCES users(id),
  policy_id text NOT NULL REFERENCES policies(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, policy_id)
);

CREATE TABLE access_keys (
  id text PRIMARY KEY,
  user_id text NOT NULL REFERENCES users(id),
  account_id text NOT NULL REFERENCES accounts(id),
  secret_hash text NOT NULL,
  status text NOT NULL DEFAULT 'ACTIVE',
  created_at timestamptz NOT NULL DEFAULT now(),
  last_used_at timestamptz,
  deleted_at timestamptz
);

CREATE TABLE sessions (
  id text PRIMARY KEY,
  user_id text NOT NULL REFERENCES users(id),
  account_id text NOT NULL REFERENCES accounts(id),
  project_id text NOT NULL REFERENCES projects(id),
  environment_id text NOT NULL REFERENCES environments(id),
  token_hash text NOT NULL,
  expires_at timestamptz NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  revoked_at timestamptz
);

CREATE TABLE vpcs (
  id text PRIMARY KEY,
  name text NOT NULL,
  account_id text NOT NULL REFERENCES accounts(id),
  project_id text NOT NULL REFERENCES projects(id),
  environment_id text NOT NULL REFERENCES environments(id),
  region text NOT NULL DEFAULT 'local-1',
  cidr text NOT NULL,
  status text NOT NULL,
  desired_spec jsonb NOT NULL DEFAULT '{}'::jsonb,
  actual_state jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_by text REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  deleted_at timestamptz,
  tags jsonb NOT NULL DEFAULT '{}'::jsonb,
  UNIQUE (project_id, environment_id, region, name)
);

CREATE TABLE subnets (
  id text PRIMARY KEY,
  name text NOT NULL,
  vpc_id text NOT NULL REFERENCES vpcs(id),
  account_id text NOT NULL REFERENCES accounts(id),
  project_id text NOT NULL REFERENCES projects(id),
  environment_id text NOT NULL REFERENCES environments(id),
  region text NOT NULL DEFAULT 'local-1',
  cidr text NOT NULL,
  availability_zone text NOT NULL,
  public boolean NOT NULL,
  public_ready boolean NOT NULL DEFAULT false,
  route_table_id text,
  status text NOT NULL,
  desired_spec jsonb NOT NULL DEFAULT '{}'::jsonb,
  actual_state jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_by text REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  deleted_at timestamptz,
  tags jsonb NOT NULL DEFAULT '{}'::jsonb,
  UNIQUE (vpc_id, name)
);

CREATE TABLE route_tables (
  id text PRIMARY KEY,
  name text NOT NULL,
  vpc_id text NOT NULL REFERENCES vpcs(id),
  account_id text NOT NULL REFERENCES accounts(id),
  project_id text NOT NULL REFERENCES projects(id),
  environment_id text NOT NULL REFERENCES environments(id),
  region text NOT NULL DEFAULT 'local-1',
  status text NOT NULL,
  desired_spec jsonb NOT NULL DEFAULT '{}'::jsonb,
  actual_state jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_by text REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  deleted_at timestamptz,
  tags jsonb NOT NULL DEFAULT '{}'::jsonb,
  UNIQUE (vpc_id, name)
);

CREATE TABLE routes (
  id text PRIMARY KEY,
  name text NOT NULL DEFAULT '',
  route_table_id text NOT NULL REFERENCES route_tables(id),
  account_id text NOT NULL REFERENCES accounts(id),
  project_id text NOT NULL REFERENCES projects(id),
  environment_id text NOT NULL REFERENCES environments(id),
  region text NOT NULL DEFAULT 'local-1',
  destination_cidr text NOT NULL,
  target_type text NOT NULL,
  target_id text NOT NULL,
  status text NOT NULL,
  desired_spec jsonb NOT NULL DEFAULT '{}'::jsonb,
  actual_state jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_by text REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  deleted_at timestamptz,
  tags jsonb NOT NULL DEFAULT '{}'::jsonb,
  UNIQUE (route_table_id, destination_cidr)
);

CREATE TABLE route_table_associations (
  id text PRIMARY KEY,
  route_table_id text NOT NULL REFERENCES route_tables(id),
  subnet_id text NOT NULL REFERENCES subnets(id),
  account_id text NOT NULL REFERENCES accounts(id),
  project_id text NOT NULL REFERENCES projects(id),
  environment_id text NOT NULL REFERENCES environments(id),
  region text NOT NULL DEFAULT 'local-1',
  status text NOT NULL,
  desired_spec jsonb NOT NULL DEFAULT '{}'::jsonb,
  actual_state jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_by text REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  deleted_at timestamptz,
  tags jsonb NOT NULL DEFAULT '{}'::jsonb
);

CREATE UNIQUE INDEX route_table_assoc_one_active_subnet
  ON route_table_associations (subnet_id)
  WHERE deleted_at IS NULL AND status <> 'DELETED';

CREATE TABLE internet_gateways (
  id text PRIMARY KEY,
  name text NOT NULL,
  vpc_id text REFERENCES vpcs(id),
  account_id text NOT NULL REFERENCES accounts(id),
  project_id text NOT NULL REFERENCES projects(id),
  environment_id text NOT NULL REFERENCES environments(id),
  region text NOT NULL DEFAULT 'local-1',
  status text NOT NULL,
  desired_spec jsonb NOT NULL DEFAULT '{}'::jsonb,
  actual_state jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_by text REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  deleted_at timestamptz,
  tags jsonb NOT NULL DEFAULT '{}'::jsonb,
  UNIQUE (project_id, environment_id, region, name)
);

CREATE UNIQUE INDEX internet_gateways_one_vpc
  ON internet_gateways (vpc_id)
  WHERE vpc_id IS NOT NULL AND deleted_at IS NULL AND status <> 'DELETED';

CREATE TABLE security_groups (
  id text PRIMARY KEY,
  name text NOT NULL,
  description text NOT NULL DEFAULT '',
  vpc_id text NOT NULL REFERENCES vpcs(id),
  account_id text NOT NULL REFERENCES accounts(id),
  project_id text NOT NULL REFERENCES projects(id),
  environment_id text NOT NULL REFERENCES environments(id),
  region text NOT NULL DEFAULT 'local-1',
  status text NOT NULL,
  desired_spec jsonb NOT NULL DEFAULT '{}'::jsonb,
  actual_state jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_by text REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  deleted_at timestamptz,
  tags jsonb NOT NULL DEFAULT '{}'::jsonb,
  UNIQUE (vpc_id, name)
);

CREATE TABLE security_group_rules (
  id text PRIMARY KEY,
  security_group_id text NOT NULL REFERENCES security_groups(id),
  account_id text NOT NULL REFERENCES accounts(id),
  project_id text NOT NULL REFERENCES projects(id),
  environment_id text NOT NULL REFERENCES environments(id),
  region text NOT NULL DEFAULT 'local-1',
  direction text NOT NULL,
  protocol text NOT NULL,
  from_port integer,
  to_port integer,
  source_cidr text,
  destination_cidr text,
  source_security_group_id text REFERENCES security_groups(id),
  destination_security_group_id text REFERENCES security_groups(id),
  description text NOT NULL DEFAULT '',
  status text NOT NULL,
  desired_spec jsonb NOT NULL DEFAULT '{}'::jsonb,
  actual_state jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_by text REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  deleted_at timestamptz,
  tags jsonb NOT NULL DEFAULT '{}'::jsonb
);

CREATE TABLE audit_events (
  id text PRIMARY KEY,
  account_id text REFERENCES accounts(id),
  project_id text REFERENCES projects(id),
  environment_id text REFERENCES environments(id),
  actor_id text REFERENCES users(id),
  action text NOT NULL,
  service text NOT NULL,
  resource_type text NOT NULL DEFAULT '',
  resource_id text NOT NULL DEFAULT '',
  result text NOT NULL,
  reason text NOT NULL DEFAULT '',
  source_ip text NOT NULL DEFAULT '',
  request_id text NOT NULL,
  metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE quotas (
  id text PRIMARY KEY,
  account_id text NOT NULL REFERENCES accounts(id),
  project_id text NOT NULL REFERENCES projects(id),
  environment_id text NOT NULL REFERENCES environments(id),
  region text NOT NULL DEFAULT 'local-1',
  resource_type text NOT NULL,
  quota_limit integer NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (project_id, environment_id, region, resource_type)
);

CREATE TABLE usage_records (
  id text PRIMARY KEY,
  account_id text NOT NULL REFERENCES accounts(id),
  project_id text NOT NULL REFERENCES projects(id),
  environment_id text NOT NULL REFERENCES environments(id),
  region text NOT NULL DEFAULT 'local-1',
  resource_type text NOT NULL,
  resource_id text NOT NULL,
  delta integer NOT NULL,
  reason text NOT NULL,
  request_id text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE cost_records (
  id text PRIMARY KEY,
  account_id text NOT NULL REFERENCES accounts(id),
  project_id text NOT NULL REFERENCES projects(id),
  environment_id text NOT NULL REFERENCES environments(id),
  region text NOT NULL DEFAULT 'local-1',
  resource_type text NOT NULL,
  resource_id text NOT NULL,
  monthly_cost numeric(12,4) NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE iac_stacks (
  id text PRIMARY KEY,
  name text NOT NULL,
  account_id text NOT NULL REFERENCES accounts(id),
  project_id text NOT NULL REFERENCES projects(id),
  environment_id text NOT NULL REFERENCES environments(id),
  region text NOT NULL DEFAULT 'local-1',
  status text NOT NULL,
  template text NOT NULL,
  desired_spec jsonb NOT NULL DEFAULT '{}'::jsonb,
  actual_state jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_by text REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  deleted_at timestamptz,
  tags jsonb NOT NULL DEFAULT '{}'::jsonb,
  UNIQUE (project_id, environment_id, region, name)
);

CREATE TABLE iac_stack_resources (
  id text PRIMARY KEY,
  stack_id text NOT NULL REFERENCES iac_stacks(id),
  logical_name text NOT NULL,
  resource_type text NOT NULL,
  resource_id text NOT NULL,
  status text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (stack_id, logical_name)
);

CREATE TABLE iac_stack_events (
  id text PRIMARY KEY,
  stack_id text NOT NULL REFERENCES iac_stacks(id),
  resource_type text NOT NULL DEFAULT '',
  resource_id text NOT NULL DEFAULT '',
  action text NOT NULL,
  status text NOT NULL,
  message text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE resource_tags (
  id text PRIMARY KEY,
  resource_type text NOT NULL,
  resource_id text NOT NULL,
  key text NOT NULL,
  value text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (resource_type, resource_id, key)
);

CREATE TABLE reconcile_jobs (
  id text PRIMARY KEY,
  account_id text NOT NULL REFERENCES accounts(id),
  project_id text NOT NULL REFERENCES projects(id),
  environment_id text NOT NULL REFERENCES environments(id),
  region text NOT NULL DEFAULT 'local-1',
  resource_type text NOT NULL,
  resource_id text NOT NULL,
  operation text NOT NULL,
  status text NOT NULL,
  attempts integer NOT NULL DEFAULT 0,
  last_error text NOT NULL DEFAULT '',
  request_id text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE idempotency_keys (
  id text PRIMARY KEY,
  actor_id text NOT NULL REFERENCES users(id),
  route text NOT NULL,
  key_hash text NOT NULL,
  request_hash text NOT NULL,
  response jsonb NOT NULL,
  status_code integer NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (actor_id, route, key_hash)
);

CREATE TABLE provider_capabilities (
  name text PRIMARY KEY,
  enabled boolean NOT NULL,
  healthy boolean NOT NULL,
  version text,
  reason text NOT NULL DEFAULT '',
  required_for_services text[] NOT NULL DEFAULT '{}',
  updated_at timestamptz NOT NULL DEFAULT now()
);

-- Phase 3-5 scaffold tables: no fake runtime behavior in V1.
CREATE TABLE instances (id text PRIMARY KEY, account_id text, project_id text, environment_id text, region text, status text, desired_spec jsonb DEFAULT '{}'::jsonb, actual_state jsonb DEFAULT '{}'::jsonb, created_at timestamptz DEFAULT now(), deleted_at timestamptz);
CREATE TABLE clusters (id text PRIMARY KEY, account_id text, project_id text, environment_id text, region text, status text, desired_spec jsonb DEFAULT '{}'::jsonb, actual_state jsonb DEFAULT '{}'::jsonb, created_at timestamptz DEFAULT now(), deleted_at timestamptz);
CREATE TABLE workloads (id text PRIMARY KEY, account_id text, project_id text, environment_id text, region text, status text, desired_spec jsonb DEFAULT '{}'::jsonb, actual_state jsonb DEFAULT '{}'::jsonb, created_at timestamptz DEFAULT now(), deleted_at timestamptz);
CREATE TABLE load_balancers (id text PRIMARY KEY, account_id text, project_id text, environment_id text, region text, status text, desired_spec jsonb DEFAULT '{}'::jsonb, actual_state jsonb DEFAULT '{}'::jsonb, created_at timestamptz DEFAULT now(), deleted_at timestamptz);
CREATE TABLE target_groups (id text PRIMARY KEY, account_id text, project_id text, environment_id text, region text, status text, desired_spec jsonb DEFAULT '{}'::jsonb, actual_state jsonb DEFAULT '{}'::jsonb, created_at timestamptz DEFAULT now(), deleted_at timestamptz);
CREATE TABLE dns_zones (id text PRIMARY KEY, account_id text, project_id text, environment_id text, region text, status text, desired_spec jsonb DEFAULT '{}'::jsonb, actual_state jsonb DEFAULT '{}'::jsonb, created_at timestamptz DEFAULT now(), deleted_at timestamptz);
CREATE TABLE dns_records (id text PRIMARY KEY, account_id text, project_id text, environment_id text, region text, status text, desired_spec jsonb DEFAULT '{}'::jsonb, actual_state jsonb DEFAULT '{}'::jsonb, created_at timestamptz DEFAULT now(), deleted_at timestamptz);
CREATE TABLE buckets (id text PRIMARY KEY, account_id text, project_id text, environment_id text, region text, status text, desired_spec jsonb DEFAULT '{}'::jsonb, actual_state jsonb DEFAULT '{}'::jsonb, created_at timestamptz DEFAULT now(), deleted_at timestamptz);
CREATE TABLE objects_metadata (id text PRIMARY KEY, bucket_id text, status text, desired_spec jsonb DEFAULT '{}'::jsonb, actual_state jsonb DEFAULT '{}'::jsonb, created_at timestamptz DEFAULT now(), deleted_at timestamptz);
CREATE TABLE database_instances (id text PRIMARY KEY, account_id text, project_id text, environment_id text, region text, status text, desired_spec jsonb DEFAULT '{}'::jsonb, actual_state jsonb DEFAULT '{}'::jsonb, created_at timestamptz DEFAULT now(), deleted_at timestamptz);
CREATE TABLE secrets (id text PRIMARY KEY, account_id text, project_id text, environment_id text, region text, status text, desired_spec jsonb DEFAULT '{}'::jsonb, actual_state jsonb DEFAULT '{}'::jsonb, created_at timestamptz DEFAULT now(), deleted_at timestamptz);
CREATE TABLE secret_versions (id text PRIMARY KEY, secret_id text, status text, created_at timestamptz DEFAULT now(), deleted_at timestamptz);
CREATE TABLE metrics_metadata (id text PRIMARY KEY, account_id text, project_id text, environment_id text, region text, status text, desired_spec jsonb DEFAULT '{}'::jsonb, actual_state jsonb DEFAULT '{}'::jsonb, created_at timestamptz DEFAULT now(), deleted_at timestamptz);
CREATE TABLE log_groups (id text PRIMARY KEY, account_id text, project_id text, environment_id text, region text, status text, desired_spec jsonb DEFAULT '{}'::jsonb, actual_state jsonb DEFAULT '{}'::jsonb, created_at timestamptz DEFAULT now(), deleted_at timestamptz);
CREATE TABLE alarms (id text PRIMARY KEY, account_id text, project_id text, environment_id text, region text, status text, desired_spec jsonb DEFAULT '{}'::jsonb, actual_state jsonb DEFAULT '{}'::jsonb, created_at timestamptz DEFAULT now(), deleted_at timestamptz);
CREATE TABLE repositories (id text PRIMARY KEY, account_id text, project_id text, environment_id text, region text, status text, desired_spec jsonb DEFAULT '{}'::jsonb, actual_state jsonb DEFAULT '{}'::jsonb, created_at timestamptz DEFAULT now(), deleted_at timestamptz);
CREATE TABLE pipelines (id text PRIMARY KEY, account_id text, project_id text, environment_id text, region text, status text, desired_spec jsonb DEFAULT '{}'::jsonb, actual_state jsonb DEFAULT '{}'::jsonb, created_at timestamptz DEFAULT now(), deleted_at timestamptz);
CREATE TABLE builds (id text PRIMARY KEY, pipeline_id text, status text, desired_spec jsonb DEFAULT '{}'::jsonb, actual_state jsonb DEFAULT '{}'::jsonb, created_at timestamptz DEFAULT now(), deleted_at timestamptz);
CREATE TABLE deployments (id text PRIMARY KEY, account_id text, project_id text, environment_id text, region text, status text, desired_spec jsonb DEFAULT '{}'::jsonb, actual_state jsonb DEFAULT '{}'::jsonb, created_at timestamptz DEFAULT now(), deleted_at timestamptz);
CREATE TABLE gitops_apps (id text PRIMARY KEY, account_id text, project_id text, environment_id text, region text, status text, desired_spec jsonb DEFAULT '{}'::jsonb, actual_state jsonb DEFAULT '{}'::jsonb, created_at timestamptz DEFAULT now(), deleted_at timestamptz);
CREATE TABLE releases (id text PRIMARY KEY, account_id text, project_id text, environment_id text, region text, status text, desired_spec jsonb DEFAULT '{}'::jsonb, actual_state jsonb DEFAULT '{}'::jsonb, created_at timestamptz DEFAULT now(), deleted_at timestamptz);

CREATE INDEX idx_users_account ON users(account_id);
CREATE INDEX idx_groups_account ON groups(account_id);
CREATE INDEX idx_policies_account ON policies(account_id);
CREATE INDEX idx_access_keys_user ON access_keys(user_id);
CREATE INDEX idx_audit_request ON audit_events(request_id);
CREATE INDEX idx_audit_actor ON audit_events(actor_id);
CREATE INDEX idx_audit_created ON audit_events(created_at);
CREATE INDEX idx_reconcile_resource ON reconcile_jobs(resource_type, resource_id);
CREATE INDEX idx_reconcile_status ON reconcile_jobs(status);
CREATE INDEX idx_vpcs_scope ON vpcs(account_id, project_id, environment_id, region, status, created_at);
CREATE INDEX idx_subnets_scope ON subnets(account_id, project_id, environment_id, region, status, created_at);
CREATE INDEX idx_route_tables_scope ON route_tables(account_id, project_id, environment_id, region, status, created_at);
CREATE INDEX idx_routes_scope ON routes(account_id, project_id, environment_id, region, status, created_at);
CREATE INDEX idx_igw_scope ON internet_gateways(account_id, project_id, environment_id, region, status, created_at);
CREATE INDEX idx_sg_scope ON security_groups(account_id, project_id, environment_id, region, status, created_at);
CREATE INDEX idx_sgr_scope ON security_group_rules(account_id, project_id, environment_id, region, status, created_at);
CREATE INDEX idx_stacks_scope ON iac_stacks(account_id, project_id, environment_id, region, status, created_at);

-- +goose Down
DROP TABLE IF EXISTS releases, gitops_apps, deployments, builds, pipelines, repositories, alarms, log_groups, metrics_metadata, secret_versions, secrets, database_instances, objects_metadata, buckets, dns_records, dns_zones, target_groups, load_balancers, workloads, clusters, instances;
DROP TABLE IF EXISTS provider_capabilities, idempotency_keys, reconcile_jobs, resource_tags, iac_stack_events, iac_stack_resources, iac_stacks, cost_records, usage_records, quotas, audit_events;
DROP TABLE IF EXISTS security_group_rules, security_groups, internet_gateways, route_table_associations, routes, route_tables, subnets, vpcs;
DROP TABLE IF EXISTS sessions, access_keys, user_policies, group_policies, user_groups, policies, groups, users, environments, projects, accounts, organizations;
