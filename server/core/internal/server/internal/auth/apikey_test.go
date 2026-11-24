package auth

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/jarcoal/httpmock"
	"github.com/oxynote/oxynote/server/core/internal/apikey"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_MiddlewareWithAPIKeys(t *testing.T) {
	t.Parallel()

	key := apikey.APIKey{
		ID:             xid.New(),
		OrganizationID: "org1",
		UserID:         "u1",
		Scopes:         apikey.Scopes{apikey.ScopeDocumentsRead},
	}

	stubKey := func(k apikey.APIKey, err error) func(context.Context, []byte) (*apikey.APIKey, error) {
		return func(context.Context, []byte) (*apikey.APIKey, error) {
			if err != nil {
				return nil, err
			}

			return &k, nil
		}
	}

	stubRole := func(role org.Role, err error) func(context.Context, string, string) (org.Role, error) {
		return func(context.Context, string, string) (org.Role, error) {
			return role, err
		}
	}

	type check func(t *testing.T, db *KeyDBMock)

	wasFetchKeyCalled := func(count int) check {
		return func(t *testing.T, db *KeyDBMock) {
			t.Helper()

			calls := db.FetchAPIKeyBySecretHashUnsafeCalls()
			require.Len(t, calls, count)

			for _, call := range calls {
				assert.Equal(t, apikey.HashSecret("s3cret"), call.SecretHash)
			}
		}
	}

	wasMarkUsedCalled := func(count int) check {
		return func(t *testing.T, db *KeyDBMock) {
			t.Helper()

			calls := db.MarkAPIKeyUsedCalls()
			require.Len(t, calls, count)

			for _, call := range calls {
				assert.Equal(t, key.ID, call.ID)
				assert.False(t, call.At.IsZero())
			}
		}
	}

	cc := map[string]struct {
		DB        *KeyDBMock
		Header    string
		SessionOK bool
		NextCode  int
		AuthCalls int
		RespCode  int
		RespJSON  string
		Session   Session
		Checks    []check
	}{
		"No key falls back to the session cookie": {
			DB:        &KeyDBMock{},
			SessionOK: true,
			NextCode:  http.StatusNoContent,
			AuthCalls: 1,
			RespCode:  http.StatusNoContent,
			Session:   Session{UserID: "u9", ActiveOrganizationID: "org9"},
			Checks:    []check{wasFetchKeyCalled(0), wasMarkUsedCalled(0)},
		},
		"Blank key": {
			DB:       &KeyDBMock{},
			Header:   "   ",
			RespCode: http.StatusUnauthorized,
			RespJSON: `{"code":"account.not_authenticated","message":"not authenticated"}`,
			Checks:   []check{wasFetchKeyCalled(0), wasMarkUsedCalled(0)},
		},
		"Unknown key": {
			DB: &KeyDBMock{
				FetchAPIKeyBySecretHashUnsafeFunc: stubKey(apikey.APIKey{}, sql.ErrNoRows),
			},
			Header:   "s3cret",
			RespCode: http.StatusUnauthorized,
			RespJSON: `{"code":"account.not_authenticated","message":"not authenticated"}`,
			Checks:   []check{wasFetchKeyCalled(1), wasMarkUsedCalled(0)},
		},
		"Error returned by DB.FetchAPIKeyBySecretHashUnsafe": {
			DB: &KeyDBMock{
				FetchAPIKeyBySecretHashUnsafeFunc: stubKey(apikey.APIKey{}, assert.AnError),
			},
			Header:   "s3cret",
			RespCode: http.StatusInternalServerError,
			RespJSON: `{"code":"general","message":"internal server error"}`,
			Checks:   []check{wasFetchKeyCalled(1), wasMarkUsedCalled(0)},
		},
		"Expired key": {
			DB: &KeyDBMock{
				FetchAPIKeyBySecretHashUnsafeFunc: stubKey(func() apikey.APIKey {
					k := key
					k.ExpiresAt = null.TimeFrom(time.Now().Add(-time.Minute))

					return k
				}(), nil),
			},
			Header:   "s3cret",
			RespCode: http.StatusUnauthorized,
			RespJSON: `{"code":"api_key.expired","message":"api key has expired"}`,
			Checks:   []check{wasFetchKeyCalled(1), wasMarkUsedCalled(0)},
		},
		"Key of a user who left the organization": {
			DB: &KeyDBMock{
				FetchAPIKeyBySecretHashUnsafeFunc: stubKey(key, nil),
				FetchOrganizationMemberRoleFunc:   stubRole("", sql.ErrNoRows),
			},
			Header:   "s3cret",
			RespCode: http.StatusForbidden,
			RespJSON: `{"code":"member.forbidden","message":"forbidden"}`,
			Checks:   []check{wasFetchKeyCalled(1), wasMarkUsedCalled(0)},
		},
		"Error returned by DB.MarkAPIKeyUsed": {
			DB: &KeyDBMock{
				FetchAPIKeyBySecretHashUnsafeFunc: stubKey(key, nil),
				FetchOrganizationMemberRoleFunc:   stubRole(org.RoleViewer, nil),
				MarkAPIKeyUsedFunc: func(context.Context, xid.ID, time.Time) error {
					return assert.AnError
				},
			},
			Header:   "s3cret",
			NextCode: http.StatusNoContent,
			RespCode: http.StatusNoContent,
			Session:  Session{UserID: "u1", ActiveOrganizationID: "org1"},
			Checks:   []check{wasFetchKeyCalled(1), wasMarkUsedCalled(1)},
		},
		"Successful key authentication": {
			DB: &KeyDBMock{
				FetchAPIKeyBySecretHashUnsafeFunc: stubKey(key, nil),
				FetchOrganizationMemberRoleFunc:   stubRole(org.RoleViewer, nil),
			},
			Header:   " s3cret ",
			NextCode: http.StatusNoContent,
			RespCode: http.StatusNoContent,
			Session:  Session{UserID: "u1", ActiveOrganizationID: "org1"},
			Checks:   []check{wasFetchKeyCalled(1), wasMarkUsedCalled(1)},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			client, mt := testutil.MockHTTP()
			mt.RegisterNoResponder(httpmock.ConnectionFailure)

			if c.SessionOK {
				mt.RegisterResponder(
					http.MethodGet,
					"http://test.com/get-session",
					httpmock.NewStringResponder(http.StatusOK, `{"session":{"userId":"u9","activeOrganizationId":"org9"}}`),
				)
			}

			var (
				nextCalls  int
				gotSession Session
			)

			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				nextCalls++

				var ok bool

				gotSession, ok = sessionFromContext(r.Context())
				assert.True(t, ok)

				w.WriteHeader(c.NextCode)
			})

			hdl := MiddlewareWithAPIKeys(
				slog.New(slog.DiscardHandler),
				Options{BetterAuthURL: "http://test.com/get-session"},
				client,
				c.DB,
			)(next)

			req := httptest.NewRequest(http.MethodGet, "http://test.com/", http.NoBody)

			if c.Header != "" {
				req.Header.Set(HeaderAPIKey, c.Header)
			}

			rec := httptest.NewRecorder()

			hdl.ServeHTTP(rec, req)

			testutil.AssertResponse(t, rec, c.RespCode, c.RespJSON)
			assert.Equal(t, c.AuthCalls, mt.GetTotalCallCount())

			for _, ch := range c.Checks {
				ch(t, c.DB)
			}

			if c.NextCode == 0 {
				assert.Zero(t, nextCalls)
				return
			}

			assert.Equal(t, 1, nextCalls)
			assert.Equal(t, c.Session, gotSession)
		})
	}
}

func Test_AllowAPIKey(t *testing.T) {
	t.Parallel()

	session := Session{UserID: "u1", ActiveOrganizationID: "org1"}
	key := apikey.APIKey{Scopes: apikey.Scopes{apikey.ScopeDocumentsRead}}

	cc := map[string]struct {
		Ctx      context.Context
		Scope    apikey.Scope
		NextCode int
		RespCode int
		RespJSON string
	}{
		"Cookie session passes": {
			Ctx:      AddSessionToContext(context.Background(), session),
			Scope:    apikey.ScopeDocumentsWrite,
			NextCode: http.StatusNoContent,
			RespCode: http.StatusNoContent,
		},
		"Key without the scope": {
			Ctx:      addAPIKeyToContext(AddSessionToContext(context.Background(), session), key),
			Scope:    apikey.ScopeDocumentsWrite,
			RespCode: http.StatusForbidden,
			RespJSON: `{"code":"api_key.missing_scope","message":"api key does not have the needed scope"}`,
		},
		"Key with the scope": {
			Ctx:      addAPIKeyToContext(AddSessionToContext(context.Background(), session), key),
			Scope:    apikey.ScopeDocumentsRead,
			NextCode: http.StatusNoContent,
			RespCode: http.StatusNoContent,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var (
				nextCalls  int
				gotSession Session
				gotErr     error
			)

			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				nextCalls++
				gotSession, gotErr = ExtractSessionFromContext(r.Context())

				w.WriteHeader(c.NextCode)
			})

			hdl := AllowAPIKey(slog.New(slog.DiscardHandler), c.Scope)(next)

			req := httptest.NewRequest(http.MethodGet, "http://test.com/", http.NoBody).WithContext(c.Ctx)
			rec := httptest.NewRecorder()

			hdl.ServeHTTP(rec, req)

			testutil.AssertResponse(t, rec, c.RespCode, c.RespJSON)

			if c.NextCode == 0 {
				assert.Zero(t, nextCalls)
				return
			}

			assert.Equal(t, 1, nextCalls)
			require.NoError(t, gotErr)
			assert.Equal(t, session, gotSession)
		})
	}
}

func Test_addAPIKeyToContext(t *testing.T) {
	t.Parallel()

	k := apikey.APIKey{ID: xid.New()}

	ctx := addAPIKeyToContext(context.Background(), k)

	got, ok := ctx.Value(_contextKeyAPIKey).(apiKeyGrant)
	require.True(t, ok)
	assert.Equal(t, k, got.key)
	assert.False(t, got.allowed)
}

func Test_authenticateAPIKey(t *testing.T) {
	t.Parallel()

	// error
	_, _, err := authenticateAPIKey(context.Background(), slog.New(slog.DiscardHandler), &KeyDBMock{}, "")
	assert.Equal(t, httpserver.ErrNotAuthenticated, err)

	// success
	key := apikey.APIKey{ID: xid.New(), OrganizationID: "org1", UserID: "u1"}
	db := &KeyDBMock{
		FetchAPIKeyBySecretHashUnsafeFunc: func(context.Context, []byte) (*apikey.APIKey, error) {
			return &key, nil
		},
		FetchOrganizationMemberRoleFunc: func(context.Context, string, string) (org.Role, error) {
			return org.RoleEditor, nil
		},
	}

	session, got, err := authenticateAPIKey(context.Background(), slog.New(slog.DiscardHandler), db, "s3cret")
	require.NoError(t, err)
	assert.Equal(t, Session{UserID: "u1", ActiveOrganizationID: "org1"}, session)
	assert.Equal(t, key, got)
}
