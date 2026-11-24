package apikey

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/guregu/null/v5"
	apikeyCore "github.com/oxynote/oxynote/server/core/internal/apikey"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

// withSession returns the request carrying an admin's session.
func withSession(req *http.Request) *http.Request {
	return req.WithContext(auth.AddSessionToContext(req.Context(), auth.Session{
		UserID:               "u1",
		ActiveOrganizationID: "org1",
	}))
}

func Test_NewHandler(t *testing.T) {
	t.Parallel()

	db := &DBMock{}

	hdl := NewHandler(slog.New(slog.DiscardHandler), db)
	require.NotNil(t, hdl)
	assert.NotNil(t, hdl.log)
	assert.Equal(t, db, hdl.db)
}

func Test_Handler_FetchAPIKeys(t *testing.T) {
	t.Parallel()

	id := xid.New()
	createdAt := time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)

	cc := map[string]struct {
		DB        *DBMock
		NoSession bool
		Code      int
		Body      string
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			Code:      http.StatusUnauthorized,
			Body:      `{"code":"account.not_authenticated","message":"not authenticated"}`,
		},
		"Error returned by DB.FetchAPIKeys": {
			DB: &DBMock{
				FetchAPIKeysFunc: func(context.Context, string) ([]apikeyCore.APIKey, error) {
					return nil, assert.AnError
				},
			},
			Code: http.StatusInternalServerError,
			Body: `{"code":"general","message":"internal server error"}`,
		},
		"Successful fetch": {
			DB: &DBMock{
				FetchAPIKeysFunc: func(_ context.Context, organizationID string) ([]apikeyCore.APIKey, error) {
					assert.Equal(t, "org1", organizationID)

					return []apikeyCore.APIKey{{
						ID:             id,
						OrganizationID: "org1",
						UserID:         "u2",
						KeyName:        "architect",
						SecretHash:     []byte("hidden"),
						Scopes:         apikeyCore.Scopes{apikeyCore.ScopeDocumentsRead},
						CreatedAt:      createdAt,
						CreatedBy:      null.StringFrom("u1"),
					}}, nil
				},
			},
			Code: http.StatusOK,
			Body: `[{
				"id":"` + id.String() + `",
				"organizationId":"org1",
				"userId":"u2",
				"keyName":"architect",
				"scopes":["documents:read"],
				"expiresAt":null,
				"lastUsedAt":null,
				"createdAt":"2026-11-24T10:00:00Z",
				"createdBy":"u1"
			}]`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl := Handler{log: slog.New(slog.DiscardHandler), db: c.DB}

			req := httptest.NewRequest(http.MethodGet, "http://test.com/", http.NoBody)
			if !c.NoSession {
				req = withSession(req)
			}

			rec := httptest.NewRecorder()
			hdl.FetchAPIKeys(rec, req)

			testutil.AssertResponse(t, rec, c.Code, c.Body)
		})
	}
}

func Test_Handler_CreateAPIKey(t *testing.T) {
	t.Parallel()

	stubRole := func(role org.Role, err error) func(context.Context, string, string) (org.Role, error) {
		return func(context.Context, string, string) (org.Role, error) {
			return role, err
		}
	}

	cc := map[string]struct {
		DB        *DBMock
		NoSession bool
		Payload   string
		Code      int
		Body      string
		Lookups   int
		Inserts   int
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			Payload:   `{}`,
			Code:      http.StatusUnauthorized,
			Body:      `{"code":"account.not_authenticated","message":"not authenticated"}`,
		},
		"Malformed payload": {
			DB:      &DBMock{},
			Payload: `{`,
			Code:    http.StatusBadRequest,
			Body:    `{"code":"request.invalid_json","message":"invalid JSON body"}`,
		},
		"Invalid input": {
			DB:      &DBMock{},
			Payload: `{"userId":"u2","keyName":"","scopes":["documents:read"]}`,
			Code:    http.StatusBadRequest,
			Body:    `{"code":"api_key.invalid_name","message":"api key name cannot be empty"}`,
		},
		"User outside the organization": {
			DB:      &DBMock{FetchOrganizationMemberRoleFunc: stubRole("", sql.ErrNoRows)},
			Payload: `{"userId":"u2","keyName":"architect","scopes":["documents:read"]}`,
			Code:    http.StatusBadRequest,
			Body:    `{"code":"api_key.invalid_user","message":"api key needs a user"}`,
			Lookups: 1,
		},
		"Error returned by DB.FetchOrganizationMemberRole": {
			DB:      &DBMock{FetchOrganizationMemberRoleFunc: stubRole("", assert.AnError)},
			Payload: `{"userId":"u2","keyName":"architect","scopes":["documents:read"]}`,
			Code:    http.StatusInternalServerError,
			Body:    `{"code":"general","message":"internal server error"}`,
			Lookups: 1,
		},
		"Error returned by DB.InsertAPIKey": {
			DB: &DBMock{
				FetchOrganizationMemberRoleFunc: stubRole(org.RoleViewer, nil),
				InsertAPIKeyFunc: func(context.Context, apikeyCore.APIKey) error {
					return assert.AnError
				},
			},
			Payload: `{"userId":"u2","keyName":"architect","scopes":["documents:read"]}`,
			Code:    http.StatusInternalServerError,
			Body:    `{"code":"general","message":"internal server error"}`,
			Lookups: 1,
			Inserts: 1,
		},
		"Successful creation": {
			DB:      &DBMock{FetchOrganizationMemberRoleFunc: stubRole(org.RoleViewer, nil)},
			Payload: `{"userId":"u2","keyName":" architect ","scopes":["documents:read"]}`,
			Code:    http.StatusCreated,
			Lookups: 1,
			Inserts: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl := Handler{log: slog.New(slog.DiscardHandler), db: c.DB}

			req := httptest.NewRequest(http.MethodPost, "http://test.com/", strings.NewReader(c.Payload))
			if !c.NoSession {
				req = withSession(req)
			}

			rec := httptest.NewRecorder()
			hdl.CreateAPIKey(rec, req)

			assert.Equal(t, c.Code, rec.Code)
			assert.Len(t, c.DB.FetchOrganizationMemberRoleCalls(), c.Lookups)
			assert.Len(t, c.DB.InsertAPIKeyCalls(), c.Inserts)

			if c.Body != "" {
				assert.JSONEq(t, c.Body, rec.Body.String())
				return
			}

			calls := c.DB.FetchOrganizationMemberRoleCalls()
			assert.Equal(t, "org1", calls[0].OrganizationID)
			assert.Equal(t, "u2", calls[0].UserID)

			stored := c.DB.InsertAPIKeyCalls()[0].K
			assert.Equal(t, "org1", stored.OrganizationID)
			assert.Equal(t, "architect", stored.KeyName)
			assert.Equal(t, null.StringFrom("u1"), stored.CreatedBy)

			var got struct {
				ID     xid.ID `json:"id"`
				Secret string `json:"secret"`
			}

			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.Equal(t, stored.ID, got.ID)
			assert.Equal(t, apikeyCore.HashSecret(got.Secret), stored.SecretHash)
			assert.NotContains(t, rec.Body.String(), "secretHash")
		})
	}
}

func Test_Handler_DeleteAPIKey(t *testing.T) {
	t.Parallel()

	id := xid.New()

	cc := map[string]struct {
		DB        *DBMock
		NoSession bool
		ID        string
		Code      int
		Body      string
		Deletes   int
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			ID:        id.String(),
			Code:      http.StatusUnauthorized,
			Body:      `{"code":"account.not_authenticated","message":"not authenticated"}`,
		},
		"Invalid key ID": {
			DB:   &DBMock{},
			ID:   "nope",
			Code: http.StatusNotFound,
		},
		"Error returned by DB.DeleteAPIKey": {
			DB: &DBMock{
				DeleteAPIKeyFunc: func(context.Context, xid.ID, string) error {
					return assert.AnError
				},
			},
			ID:      id.String(),
			Code:    http.StatusInternalServerError,
			Body:    `{"code":"general","message":"internal server error"}`,
			Deletes: 1,
		},
		"Successful delete": {
			DB:      &DBMock{},
			ID:      id.String(),
			Code:    http.StatusNoContent,
			Deletes: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl := Handler{log: slog.New(slog.DiscardHandler), db: c.DB}

			req := httptest.NewRequest(http.MethodDelete, "http://test.com/", http.NoBody)
			req = req.WithContext(testutil.AddChiCtx(req.Context(), "apiKeyId", c.ID))

			if !c.NoSession {
				req = withSession(req)
			}

			rec := httptest.NewRecorder()
			hdl.DeleteAPIKey(rec, req)

			assert.Equal(t, c.Code, rec.Code)

			calls := c.DB.DeleteAPIKeyCalls()
			require.Len(t, calls, c.Deletes)

			if c.Body != "" {
				assert.JSONEq(t, c.Body, rec.Body.String())
			}

			if c.Code != http.StatusNoContent {
				return
			}

			assert.Empty(t, rec.Body.String())
			assert.Equal(t, id, calls[0].ID)
			assert.Equal(t, "org1", calls[0].OrganizationID)
		})
	}
}
