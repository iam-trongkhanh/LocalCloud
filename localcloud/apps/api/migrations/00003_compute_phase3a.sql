-- +goose Up
CREATE TABLE IF NOT EXISTS instance_types (
  id text PRIMARY KEY,
  name text NOT NULL,
  family text NOT NULL,
  vcpu numeric(6,2) NOT NULL,
  memory_mb integer NOT NULL,
  fake_monthly_cost numeric(12,4) NOT NULL,
  recommended_for text NOT NULL DEFAULT '',
  warning text,
  description text NOT NULL DEFAULT '',
  enabled boolean NOT NULL DEFAULT true,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS compute_images (
  id text PRIMARY KEY,
  name text NOT NULL,
  tag text NOT NULL,
  full_ref text NOT NULL UNIQUE,
  category text NOT NULL,
  description text NOT NULL DEFAULT '',
  default_port integer,
  minimum_instance_type text NOT NULL REFERENCES instance_types(id),
  recommended_instance_type text NOT NULL REFERENCES instance_types(id),
  requires_persistent_volume boolean NOT NULL DEFAULT false,
  required_env jsonb,
  warning text,
  enabled boolean NOT NULL DEFAULT true,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS workload_profiles (
  id text PRIMARY KEY,
  name text NOT NULL,
  description text NOT NULL DEFAULT '',
  recommended_instance_types jsonb NOT NULL DEFAULT '[]'::jsonb,
  examples jsonb NOT NULL DEFAULT '[]'::jsonb,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS instances (
  id text PRIMARY KEY,
  name text NOT NULL,
  image_id text NOT NULL REFERENCES compute_images(id),
  image_ref text NOT NULL,
  instance_type text NOT NULL REFERENCES instance_types(id),
  vcpu numeric(6,2) NOT NULL,
  memory_mb integer NOT NULL,
  account_id text NOT NULL REFERENCES accounts(id),
  project_id text NOT NULL REFERENCES projects(id),
  environment_id text NOT NULL REFERENCES environments(id),
  region text NOT NULL DEFAULT 'local-1',
  vpc_id text NOT NULL REFERENCES vpcs(id),
  subnet_id text NOT NULL REFERENCES subnets(id),
  private_ip text NOT NULL,
  status text NOT NULL,
  runtime_status text NOT NULL DEFAULT 'unknown',
  readiness_status text NOT NULL DEFAULT 'unknown',
  desired_spec jsonb NOT NULL DEFAULT '{}'::jsonb,
  actual_state jsonb NOT NULL DEFAULT '{}'::jsonb,
  warnings jsonb NOT NULL DEFAULT '[]'::jsonb,
  created_by text REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  deleted_at timestamptz,
  tags jsonb NOT NULL DEFAULT '{}'::jsonb,
  UNIQUE (project_id, environment_id, region, name)
);

ALTER TABLE instances ADD COLUMN IF NOT EXISTS name text;
ALTER TABLE instances ADD COLUMN IF NOT EXISTS image_id text;
ALTER TABLE instances ADD COLUMN IF NOT EXISTS image_ref text;
ALTER TABLE instances ADD COLUMN IF NOT EXISTS instance_type text;
ALTER TABLE instances ADD COLUMN IF NOT EXISTS vcpu numeric(6,2);
ALTER TABLE instances ADD COLUMN IF NOT EXISTS memory_mb integer;
ALTER TABLE instances ADD COLUMN IF NOT EXISTS vpc_id text;
ALTER TABLE instances ADD COLUMN IF NOT EXISTS subnet_id text;
ALTER TABLE instances ADD COLUMN IF NOT EXISTS private_ip text;
ALTER TABLE instances ADD COLUMN IF NOT EXISTS runtime_status text NOT NULL DEFAULT 'unknown';
ALTER TABLE instances ADD COLUMN IF NOT EXISTS readiness_status text NOT NULL DEFAULT 'unknown';
ALTER TABLE instances ADD COLUMN IF NOT EXISTS warnings jsonb NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE instances ADD COLUMN IF NOT EXISTS created_by text;
ALTER TABLE instances ADD COLUMN IF NOT EXISTS updated_at timestamptz NOT NULL DEFAULT now();
ALTER TABLE instances ADD COLUMN IF NOT EXISTS tags jsonb NOT NULL DEFAULT '{}'::jsonb;

CREATE UNIQUE INDEX IF NOT EXISTS instances_unique_name_scope
  ON instances(project_id, environment_id, region, name)
  WHERE deleted_at IS NULL AND name IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_instances_scope ON instances(account_id, project_id, environment_id, region);
CREATE INDEX IF NOT EXISTS idx_instances_status ON instances(status);
CREATE INDEX IF NOT EXISTS idx_instances_runtime ON instances(runtime_status);
CREATE INDEX IF NOT EXISTS idx_instances_readiness ON instances(readiness_status);
CREATE INDEX IF NOT EXISTS idx_instances_network ON instances(vpc_id, subnet_id);

CREATE TABLE IF NOT EXISTS instance_security_groups (
  instance_id text NOT NULL REFERENCES instances(id),
  security_group_id text NOT NULL REFERENCES security_groups(id),
  PRIMARY KEY (instance_id, security_group_id)
);

CREATE TABLE IF NOT EXISTS instance_public_endpoints (
  id text PRIMARY KEY,
  instance_id text NOT NULL REFERENCES instances(id),
  account_id text NOT NULL REFERENCES accounts(id),
  project_id text NOT NULL REFERENCES projects(id),
  environment_id text NOT NULL REFERENCES environments(id),
  region text NOT NULL DEFAULT 'local-1',
  container_port integer NOT NULL,
  host_port integer NOT NULL,
  bind_address text NOT NULL,
  protocol text NOT NULL,
  url text NOT NULL,
  status text NOT NULL,
  readiness_status text NOT NULL DEFAULT 'unknown',
  created_at timestamptz NOT NULL DEFAULT now(),
  deleted_at timestamptz
);

CREATE INDEX IF NOT EXISTS idx_instance_public_endpoints_instance ON instance_public_endpoints(instance_id);

CREATE TABLE IF NOT EXISTS instance_events (
  id text PRIMARY KEY,
  instance_id text NOT NULL REFERENCES instances(id),
  event_type text NOT NULL,
  message text NOT NULL,
  details jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_instance_events_instance ON instance_events(instance_id, created_at);

CREATE TABLE IF NOT EXISTS compute_provider_bindings (
  id text PRIMARY KEY,
  instance_id text NOT NULL REFERENCES instances(id),
  provider text NOT NULL,
  provider_resource_id text NOT NULL,
  provider_resource_name text NOT NULL,
  status text NOT NULL,
  last_sync_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (provider, provider_resource_id)
);

CREATE INDEX IF NOT EXISTS idx_compute_provider_bindings_instance ON compute_provider_bindings(instance_id);

CREATE TABLE IF NOT EXISTS ip_allocations (
  id text PRIMARY KEY,
  subnet_id text NOT NULL REFERENCES subnets(id),
  resource_type text NOT NULL,
  resource_id text NOT NULL,
  private_ip text NOT NULL,
  status text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  released_at timestamptz
);

CREATE UNIQUE INDEX IF NOT EXISTS ip_allocations_one_active_ip
  ON ip_allocations(subnet_id, private_ip)
  WHERE released_at IS NULL AND status IN ('RESERVED','ACTIVE');

CREATE UNIQUE INDEX IF NOT EXISTS ip_allocations_one_active_resource
  ON ip_allocations(resource_type, resource_id)
  WHERE released_at IS NULL AND status IN ('RESERVED','ACTIVE');

CREATE TABLE IF NOT EXISTS public_port_allocations (
  id text PRIMARY KEY,
  resource_type text NOT NULL,
  resource_id text NOT NULL,
  host_port integer NOT NULL,
  bind_address text NOT NULL,
  status text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  released_at timestamptz
);

CREATE UNIQUE INDEX IF NOT EXISTS public_port_allocations_one_active_port
  ON public_port_allocations(bind_address, host_port)
  WHERE released_at IS NULL AND status IN ('RESERVED','ACTIVE');

CREATE UNIQUE INDEX IF NOT EXISTS public_port_allocations_one_active_resource
  ON public_port_allocations(resource_type, resource_id)
  WHERE released_at IS NULL AND status IN ('RESERVED','ACTIVE');

-- +goose Down
DROP TABLE IF EXISTS public_port_allocations;
DROP TABLE IF EXISTS ip_allocations;
DROP TABLE IF EXISTS compute_provider_bindings;
DROP TABLE IF EXISTS instance_events;
DROP TABLE IF EXISTS instance_public_endpoints;
DROP TABLE IF EXISTS instance_security_groups;
DROP TABLE IF EXISTS instances;
DROP TABLE IF EXISTS workload_profiles;
DROP TABLE IF EXISTS compute_images;
DROP TABLE IF EXISTS instance_types;
