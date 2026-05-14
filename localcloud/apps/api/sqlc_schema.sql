create table organizations (
  id text primary key
);

create table provider_capabilities (
  name text primary key,
  enabled boolean not null,
  healthy boolean not null,
  version text,
  reason text not null,
  required_for_services text[] not null,
  updated_at timestamptz not null
);
