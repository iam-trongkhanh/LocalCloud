-- +goose Up
ALTER TABLE idempotency_keys ADD COLUMN IF NOT EXISTS key_hash text;
UPDATE idempotency_keys SET key_hash = request_hash WHERE key_hash IS NULL OR key_hash = '';
ALTER TABLE idempotency_keys ALTER COLUMN key_hash SET NOT NULL;
ALTER TABLE idempotency_keys DROP CONSTRAINT IF EXISTS idempotency_keys_actor_id_route_request_hash_key;
ALTER TABLE idempotency_keys ADD CONSTRAINT idempotency_keys_actor_id_route_key_hash_key UNIQUE (actor_id, route, key_hash);

-- +goose Down
ALTER TABLE idempotency_keys DROP CONSTRAINT IF EXISTS idempotency_keys_actor_id_route_key_hash_key;
ALTER TABLE idempotency_keys ADD CONSTRAINT idempotency_keys_actor_id_route_request_hash_key UNIQUE (actor_id, route, request_hash);
ALTER TABLE idempotency_keys DROP COLUMN IF EXISTS key_hash;
