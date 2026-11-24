package db

import (
	"context"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/apikey"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/rs/xid"
)

// InsertAPIKey inserts a new API key.
func (a *agent) InsertAPIKey(ctx context.Context, k apikey.APIKey) error {
	q, args := a.builder.Insert("fork.api_keys").
		SetMap(map[string]any{
			"id":                 k.ID,
			"fk_organization_id": k.OrganizationID,
			"fk_user_id":         k.UserID,
			"key_name":           k.KeyName,
			"secret_hash":        k.SecretHash,
			"scopes":             k.Scopes,
			"expires_at":         k.ExpiresAt,
			"created_at":         k.CreatedAt,
			"fk_created_by":      k.CreatedBy,
		}).
		MustSql()

	_, err := a.sql.ExecContext(ctx, q, args...)

	return err
}

// FetchAPIKeys retrieves the API keys of an organization, oldest first.
func (a *agent) FetchAPIKeys(ctx context.Context, organizationID string) ([]apikey.APIKey, error) {
	q, args := a.selectAPIKey(a.builder.Select()).
		Where(sq.Eq{"api_keys.fk_organization_id": organizationID}).
		OrderBy("api_keys.created_at", "api_keys.id").
		MustSql()

	res := []apikey.APIKey{}

	if err := sqlx.SelectContext(ctx, a.sql, &res, q, args...); err != nil {
		return nil, err
	}

	return res, nil
}

// FetchAPIKeyBySecretHashUnsafe retrieves the API key with the given
// secret hash, in any organization. It is the lookup that decides which
// organization a request acts in, so it cannot be scoped to one.
func (a *agent) FetchAPIKeyBySecretHashUnsafe(ctx context.Context, secretHash []byte) (*apikey.APIKey, error) {
	q, args := a.selectAPIKey(a.builder.Select()).
		Where(sq.Eq{"api_keys.secret_hash": secretHash}).
		MustSql()

	var k apikey.APIKey

	if err := sqlx.GetContext(ctx, a.sql, &k, q, args...); err != nil {
		return nil, err
	}

	return &k, nil
}

// MarkAPIKeyUsed records the moment an API key was last used.
func (a *agent) MarkAPIKeyUsed(ctx context.Context, id xid.ID, at time.Time) error {
	q, args := a.builder.Update("fork.api_keys").
		Set("last_used_at", at).
		Where(sq.Eq{"id": id}).
		MustSql()

	_, err := a.sql.ExecContext(ctx, q, args...)

	return err
}

// DeleteAPIKey removes an API key of the organization, which revokes it.
func (a *agent) DeleteAPIKey(ctx context.Context, id xid.ID, organizationID string) error {
	q, args := a.builder.Delete("fork.api_keys").
		Where(sq.Eq{
			"id":                 id,
			"fk_organization_id": organizationID,
		}).
		MustSql()

	res, err := a.sql.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}

	n, err := res.RowsAffected()
	if err != nil {
		return err
	}

	if n == 0 {
		return errutil.ErrNotFound
	}

	return nil
}

// selectAPIKey prepares a select statement for API keys. The caller adds
// the organization scope, except for the lookup by secret hash.
func (a *agent) selectAPIKey(b sq.SelectBuilder) sq.SelectBuilder {
	return b.Columns(
		`api_keys.id AS "id"`,
		`api_keys.fk_organization_id AS "fk_organization_id"`,
		`api_keys.fk_user_id AS "fk_user_id"`,
		`api_keys.key_name AS "key_name"`,
		`api_keys.secret_hash AS "secret_hash"`,
		`api_keys.scopes AS "scopes"`,
		`api_keys.expires_at AS "expires_at"`,
		`api_keys.last_used_at AS "last_used_at"`,
		`api_keys.created_at AS "created_at"`,
		`api_keys.fk_created_by AS "fk_created_by"`,
	).From("fork.api_keys AS api_keys")
}
