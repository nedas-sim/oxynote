// Package apikey provides HTTP handlers for managing an organization's
// API keys.
package apikey

import (
	"context"
	"log/slog"
	"net/http"

	apikeyCore "github.com/oxynote/oxynote/server/core/internal/apikey"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/rs/xid"
)

// Handler holds dependencies required for API key operations.
type Handler struct {
	log *slog.Logger
	db  DB
}

// NewHandler creates a new API key handling instance.
func NewHandler(log *slog.Logger, db DB) *Handler {
	return &Handler{
		log: log.With("component", "api-key-handler"),
		db:  db,
	}
}

// FetchAPIKeys handles the retrieval of the organization's API keys.
func (h *Handler) FetchAPIKeys(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	keys, err := h.db.FetchAPIKeys(r.Context(), session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(h.log, w, keys, http.StatusOK)
}

// CreateAPIKey handles the creation of an API key for a member of the
// organization. The answer carries the secret, which cannot be read
// again later.
func (h *Handler) CreateAPIKey(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	var inp apikeyCore.CreateInput

	if err := httpserver.DecodeJSON(r, &inp); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	k, secret, err := apikeyCore.NewAPIKey(inp, session.ActiveOrganizationID, session.UserID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if _, err = h.db.FetchOrganizationMemberRole(r.Context(), k.OrganizationID, k.UserID); err != nil {
		if errutil.IsNotFound(err) {
			err = apikeyCore.ErrInvalidUser
		}

		httpserver.RespondError(h.log, w, err)

		return
	}

	if err = h.db.InsertAPIKey(r.Context(), k); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(h.log, w, struct {
		apikeyCore.APIKey

		Secret string `json:"secret"`
	}{APIKey: k, Secret: secret}, http.StatusCreated)
}

// DeleteAPIKey handles the revocation of one of the organization's API
// keys.
func (h *Handler) DeleteAPIKey(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	id, err := httpserver.ExtractNamedID(r, "apiKeyId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = h.db.DeleteAPIKey(r.Context(), id, session.ActiveOrganizationID); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(h.log, w, nil, http.StatusNoContent)
}

// DB is an interface that handles communication with the API key
// database.
//
//go:generate ../../../../scripts/codegen/mock -t internal DB db
type DB interface {
	// FetchAPIKeys should fetch the API keys of an organization.
	FetchAPIKeys(ctx context.Context, organizationID string) ([]apikeyCore.APIKey, error)

	// InsertAPIKey should store a new API key.
	InsertAPIKey(ctx context.Context, k apikeyCore.APIKey) error

	// DeleteAPIKey should remove an API key of an organization.
	DeleteAPIKey(ctx context.Context, id xid.ID, organizationID string) error

	// FetchOrganizationMemberRole should retrieve the role a user holds
	// in an organization.
	FetchOrganizationMemberRole(ctx context.Context, organizationID, userID string) (org.Role, error)
}
