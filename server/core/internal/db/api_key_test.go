package db

import (
	"context"
	"database/sql"
	"strconv"
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/apikey"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// prepAPIKeys stores count keys for one new member of one new
// organization, created a second apart, and returns them with their
// secrets.
func prepAPIKeys(t *testing.T, db *DB, count int) ([]apikey.APIKey, []string) {
	t.Helper()

	organizationID := prepOrganizations(t, db, 1)[0]
	userID := prepUsers(t, db, 1)[0]

	keys := make([]apikey.APIKey, count)
	secrets := make([]string, count)

	for i := range count {
		k, secret, err := apikey.NewAPIKey(apikey.CreateInput{
			UserID:  userID,
			KeyName: "key " + strconv.Itoa(i),
			Scopes:  apikey.Scopes{apikey.ScopeDocumentsRead},
		}, organizationID, userID)
		require.NoError(t, err)

		k.CreatedAt = timeutil.Now().Truncate(time.Second).Add(time.Duration(i) * time.Second)

		require.NoError(t, db.InsertAPIKey(context.Background(), k))

		keys[i] = k
		secrets[i] = secret
	}

	return keys, secrets
}

func Test_agent_InsertAPIKey(t *testing.T) {
	type tcase struct {
		Key apikey.APIKey
		Err error
	}

	newKey := func(t *testing.T, name, organizationID, userID string) apikey.APIKey {
		t.Helper()

		k, _, err := apikey.NewAPIKey(apikey.CreateInput{
			UserID:    userID,
			KeyName:   name,
			Scopes:    apikey.Scopes{apikey.ScopeDocumentsRead, apikey.ScopeDocumentsWrite},
			ExpiresAt: null.TimeFrom(timeutil.Now().Add(time.Hour).Truncate(time.Microsecond).UTC()),
		}, organizationID, userID)
		require.NoError(t, err)

		k.CreatedAt = k.CreatedAt.Truncate(time.Microsecond).UTC()

		return k
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Duplicate name in the organization": func(t *testing.T, db *DB) tcase {
			keys, _ := prepAPIKeys(t, db, 1)

			return tcase{
				Key: newKey(t, keys[0].KeyName, keys[0].OrganizationID, keys[0].UserID),
				Err: apikey.ErrDuplicateKeyName,
			}
		},
		"Unknown user": func(t *testing.T, db *DB) tcase {
			return tcase{
				Key: newKey(t, "architect", prepOrganizations(t, db, 1)[0], "missing"),
				Err: assert.AnError,
			}
		},
		"Successful insert": func(t *testing.T, db *DB) tcase {
			return tcase{
				Key: newKey(t, "architect", prepOrganizations(t, db, 1)[0], prepUsers(t, db, 1)[0]),
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			err := db.InsertAPIKey(context.Background(), c.Key)
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			res, err := db.FetchAPIKeys(context.Background(), c.Key.OrganizationID)
			require.NoError(t, err)
			require.Len(t, res, 1)
			assert.Equal(t, c.Key, res[0])
		})
	}
}

func Test_agent_FetchAPIKeys(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		OrganizationID   string
		Result           []xid.ID
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			keys, _ := prepAPIKeys(t, db, 1)

			return tcase{
				CancelledContext: true,
				OrganizationID:   keys[0].OrganizationID,
				Err:              assert.AnError,
			}
		},
		"Organization without keys": func(t *testing.T, db *DB) tcase {
			prepAPIKeys(t, db, 1)

			return tcase{
				OrganizationID: prepOrganizations(t, db, 1)[0],
				Result:         []xid.ID{},
			}
		},
		"Keys oldest first": func(t *testing.T, db *DB) tcase {
			keys, _ := prepAPIKeys(t, db, 3)
			prepAPIKeys(t, db, 1)

			return tcase{
				OrganizationID: keys[0].OrganizationID,
				Result:         []xid.ID{keys[0].ID, keys[1].ID, keys[2].ID},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			res, err := db.FetchAPIKeys(ctx, c.OrganizationID)
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			ids := make([]xid.ID, len(res))
			for i, k := range res {
				ids[i] = k.ID
			}

			assert.Equal(t, c.Result, ids)
		})
	}
}

func Test_agent_FetchAPIKeyBySecretHashUnsafe(t *testing.T) {
	type tcase struct {
		Hash   []byte
		Result xid.ID
		Err    error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Unknown secret": func(t *testing.T, db *DB) tcase {
			prepAPIKeys(t, db, 1)

			return tcase{
				Hash: apikey.HashSecret("unknown"),
				Err:  sql.ErrNoRows,
			}
		},
		"Known secret": func(t *testing.T, db *DB) tcase {
			keys, secrets := prepAPIKeys(t, db, 2)

			return tcase{
				Hash:   apikey.HashSecret(secrets[1]),
				Result: keys[1].ID,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			res, err := db.FetchAPIKeyBySecretHashUnsafe(context.Background(), c.Hash)
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res.ID)
		})
	}
}

func Test_agent_MarkAPIKeyUsed(t *testing.T) {
	db := prepTempDB(t)
	keys, secrets := prepAPIKeys(t, db, 2)
	at := timeutil.Now().Truncate(time.Microsecond).UTC()

	// error
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	require.Error(t, db.MarkAPIKeyUsed(ctx, keys[0].ID, at))

	// success
	require.NoError(t, db.MarkAPIKeyUsed(context.Background(), keys[0].ID, at))

	used, err := db.FetchAPIKeyBySecretHashUnsafe(context.Background(), apikey.HashSecret(secrets[0]))
	require.NoError(t, err)
	assert.Equal(t, null.TimeFrom(at), used.LastUsedAt)

	other, err := db.FetchAPIKeyBySecretHashUnsafe(context.Background(), apikey.HashSecret(secrets[1]))
	require.NoError(t, err)
	assert.False(t, other.LastUsedAt.Valid)
}

func Test_agent_DeleteAPIKey(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		OrganizationID   string
		Key              apikey.APIKey
		Remaining        int
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			keys, _ := prepAPIKeys(t, db, 1)

			return tcase{
				CancelledContext: true,
				OrganizationID:   keys[0].OrganizationID,
				Key:              keys[0],
				Remaining:        1,
				Err:              assert.AnError,
			}
		},
		"Key of another organization": func(t *testing.T, db *DB) tcase {
			keys, _ := prepAPIKeys(t, db, 1)

			return tcase{
				OrganizationID: prepOrganizations(t, db, 1)[0],
				Key:            keys[0],
				Remaining:      1,
				Err:            errutil.ErrNotFound,
			}
		},
		"Successful delete": func(t *testing.T, db *DB) tcase {
			keys, _ := prepAPIKeys(t, db, 2)

			return tcase{
				OrganizationID: keys[0].OrganizationID,
				Key:            keys[0],
				Remaining:      1,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			err := db.DeleteAPIKey(ctx, c.Key.ID, c.OrganizationID)
			testutil.RequireEqualError(t, c.Err, err)

			res, err := db.FetchAPIKeys(context.Background(), c.Key.OrganizationID)
			require.NoError(t, err)
			assert.Len(t, res, c.Remaining)
		})
	}
}

func Test_agent_selectAPIKey(t *testing.T) {
	t.Parallel()

	db := prepTempDB(t)

	q, _ := db.selectAPIKey(db.builder.Select()).MustSql()
	assert.Contains(t, q, "FROM fork.api_keys AS api_keys")
}
