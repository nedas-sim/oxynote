-- +goose Up

-- an API key acts as one member of one organization. Only the SHA-256 of
-- its secret is kept. Deleting the row revokes the key.
CREATE TABLE fork.api_keys (
	id TEXT PRIMARY KEY,
	fk_organization_id TEXT NOT NULL REFERENCES public.organizations ON DELETE CASCADE,
	fk_user_id TEXT NOT NULL REFERENCES public.users ON DELETE CASCADE,
	key_name TEXT NOT NULL,
	secret_hash BYTEA NOT NULL UNIQUE,
	scopes JSONB NOT NULL,
	expires_at TIMESTAMP NULL,
	last_used_at TIMESTAMP NULL,
	created_at TIMESTAMP NOT NULL,
	fk_created_by TEXT REFERENCES public.users ON DELETE SET NULL,
	UNIQUE (fk_organization_id, key_name)
);
CREATE INDEX api_keys_fk_user_id_idx ON fork.api_keys (fk_user_id);
CREATE INDEX api_keys_fk_created_by_idx ON fork.api_keys (fk_created_by);

-- +goose Down

DROP TABLE fork.api_keys;
