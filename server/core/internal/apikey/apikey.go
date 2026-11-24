// Package apikey provides the keys that scripts use to call the API as
// one member of one organization, without a browser session.
package apikey

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/strutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
)

const (
	// ScopeDocumentsRead lets a key read documents.
	ScopeDocumentsRead Scope = "documents:read"

	// ScopeDocumentsWrite lets a key create and change documents.
	ScopeDocumentsWrite Scope = "documents:write"
)

// _scopes lists every known scope, in the order a key stores them.
var _scopes = []Scope{ScopeDocumentsRead, ScopeDocumentsWrite}

// _maxKeyNameLength is the most characters a key name holds.
const _maxKeyNameLength = 64

// _secretBytes is how many random bytes a secret holds.
const _secretBytes = 32

var (
	// ErrInvalidUser is returned when a key is created for no user.
	ErrInvalidUser = errutil.New(http.StatusBadRequest, "api_key.invalid_user", "api key needs a user")

	// ErrInvalidKeyName is returned when a key is given a name that is
	// empty or only white space.
	ErrInvalidKeyName = errutil.New(http.StatusBadRequest, "api_key.invalid_name", "api key name cannot be empty")

	// ErrKeyNameTooLong is returned when a key name holds more than
	// _maxKeyNameLength characters.
	ErrKeyNameTooLong = errutil.New(http.StatusBadRequest, "api_key.name_too_long", "api key name cannot be longer than 64 characters")

	// ErrDuplicateKeyName is returned when a key is created under a name
	// the organization already uses.
	ErrDuplicateKeyName = errutil.New(http.StatusConflict, "api_key.duplicate_name", "api key name is already in use")

	// ErrNoScopes is returned when a key is created without any scope.
	ErrNoScopes = errutil.New(http.StatusBadRequest, "api_key.no_scopes", "api key needs at least one scope")

	// ErrInvalidScope is returned when a scope is not known.
	ErrInvalidScope = errutil.New(http.StatusBadRequest, "api_key.invalid_scope", "api key scope is not known")

	// ErrInvalidExpiry is returned when a key is created with an expiry
	// that has already passed.
	ErrInvalidExpiry = errutil.New(http.StatusBadRequest, "api_key.invalid_expiry", "api key expiry must be in the future")

	// ErrExpiredKey is returned when an expired key is used.
	ErrExpiredKey = errutil.New(http.StatusUnauthorized, "api_key.expired", "api key has expired")

	// ErrMissingScope is returned when a key is used for something its
	// scopes do not cover.
	ErrMissingScope = errutil.New(http.StatusForbidden, "api_key.missing_scope", "api key does not have the needed scope")
)

// APIKey represents a key that acts as one member of one organization.
// The secret itself is never stored, only its hash.
type APIKey struct {
	// ID is the unique identifier of the key.
	ID xid.ID `json:"id" db:"id"`

	// OrganizationID is the organization the key acts in.
	OrganizationID string `json:"organizationId" db:"fk_organization_id"`

	// UserID is the member the key acts as.
	UserID string `json:"userId" db:"fk_user_id"`

	// KeyName is the display name of the key, unique in its
	// organization.
	KeyName string `json:"keyName" db:"key_name"`

	// SecretHash is the SHA-256 of the key's secret.
	SecretHash []byte `json:"-" db:"secret_hash"`

	// Scopes specifies what the key may be used for.
	Scopes Scopes `json:"scopes" db:"scopes"`

	// ExpiresAt is the moment the key stops working. Null means never.
	ExpiresAt null.Time `json:"expiresAt" db:"expires_at"`

	// LastUsedAt is the moment the key was last used. Null means never.
	LastUsedAt null.Time `json:"lastUsedAt" db:"last_used_at"`

	// CreatedAt is the moment the key was created.
	CreatedAt time.Time `json:"createdAt" db:"created_at"`

	// CreatedBy is the admin who created the key.
	CreatedBy null.String `json:"createdBy" db:"fk_created_by"`
}

// NewAPIKey creates a key from the given input and returns it with its
// secret. The secret is shown once and cannot be read again. It fails on
// an input Validate refuses.
func NewAPIKey(inp CreateInput, organizationID, createdBy string) (APIKey, string, error) {
	inp = inp.sanitize()

	if err := inp.Validate(); err != nil {
		return APIKey{}, "", err
	}

	raw := make([]byte, _secretBytes)

	// NOTE: crypto/rand.Read never returns an error, it crashes the
	// program instead.
	_, _ = rand.Read(raw)

	secret := base64.RawURLEncoding.EncodeToString(raw)

	return APIKey{
		ID:             xid.New(),
		OrganizationID: organizationID,
		UserID:         inp.UserID,
		KeyName:        inp.KeyName,
		SecretHash:     HashSecret(secret),
		Scopes:         inp.Scopes,
		ExpiresAt:      inp.ExpiresAt,
		CreatedAt:      timeutil.Now(),
		CreatedBy:      null.StringFrom(createdBy),
	}, secret, nil
}

// HashSecret returns the hash a key's secret is stored and looked up by.
// A plain SHA-256 is enough, because the secret is random and not a
// password a person picked.
func HashSecret(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))

	return sum[:]
}

// AllowsUse checks that the key has not expired at the given moment.
func (k APIKey) AllowsUse(now time.Time) error {
	if k.ExpiresAt.Valid && !now.Before(k.ExpiresAt.Time) {
		return ErrExpiredKey
	}

	return nil
}

// AllowsScope checks that the key holds the given scope.
func (k APIKey) AllowsScope(s Scope) error {
	if !k.Scopes.Has(s) {
		return ErrMissingScope
	}

	return nil
}

// CreateInput is the input structure for creating a key.
type CreateInput struct {
	// UserID is the member the key acts as.
	UserID string `json:"userId"`

	// KeyName is the display name of the key.
	KeyName string `json:"keyName"`

	// Scopes specifies what the key may be used for.
	Scopes Scopes `json:"scopes"`

	// ExpiresAt is the moment the key stops working. Null means never.
	ExpiresAt null.Time `json:"expiresAt"`
}

// Validate reports whether the input, once sanitized, can become a key.
func (ci CreateInput) Validate() error {
	sanitized := ci.sanitize()

	if sanitized.UserID == "" {
		return ErrInvalidUser
	}

	if err := strutil.ValidateName(sanitized.KeyName, _maxKeyNameLength, ErrInvalidKeyName, ErrKeyNameTooLong); err != nil {
		return err
	}

	if len(sanitized.Scopes) == 0 {
		return ErrNoScopes
	}

	for _, s := range sanitized.Scopes {
		if err := s.Validate(); err != nil {
			return err
		}
	}

	if sanitized.ExpiresAt.Valid && !sanitized.ExpiresAt.Time.After(timeutil.Now()) {
		return ErrInvalidExpiry
	}

	return nil
}

// sanitize returns the input with the white space around its user and
// name removed, and its scopes without repeats in a fixed order.
func (ci CreateInput) sanitize() CreateInput {
	ci.UserID = strings.TrimSpace(ci.UserID)
	ci.KeyName = strings.TrimSpace(ci.KeyName)

	scopes := slices.Clone(ci.Scopes)
	slices.SortFunc(scopes, func(a, b Scope) int {
		return scopeRank(a) - scopeRank(b)
	})

	ci.Scopes = slices.Compact(scopes)

	return ci
}

// scopeRank returns the place of a scope in _scopes. An unknown scope
// sorts last.
func scopeRank(s Scope) int {
	if i := slices.Index(_scopes, s); i >= 0 {
		return i
	}

	return len(_scopes)
}

// Scope represents one thing a key may be used for. The names match
// the MCP server's OAuth scopes.
type Scope string

// Validate checks that the scope is known.
func (s Scope) Validate() error {
	if !slices.Contains(_scopes, s) {
		return ErrInvalidScope
	}

	return nil
}

// MarshalText returns the scope as text.
func (s Scope) MarshalText() ([]byte, error) {
	return []byte(s), nil
}

// UnmarshalText parses a scope, trimmed and lowercased.
func (s *Scope) UnmarshalText(text []byte) error {
	*s = Scope(strings.ToLower(strings.TrimSpace(string(text))))

	return nil
}

// Scopes is the list of scopes a key holds, stored as JSON.
type Scopes []Scope

// Has reports whether the list holds the given scope.
func (ss Scopes) Has(s Scope) bool {
	return slices.Contains(ss, s)
}

// Value transforms the scopes into a database value.
func (ss Scopes) Value() (driver.Value, error) {
	// NOCOV: error case cannot happen since a scope is a string.
	return json.Marshal(ss)
}

// Scan transforms a database entry into scopes.
func (ss *Scopes) Scan(src any) error {
	var pv []byte

	switch v := src.(type) {
	case []byte:
		pv = v
	case string:
		pv = []byte(v)
	default:
		return errors.New("invalid scopes type")
	}

	var data Scopes
	if err := json.Unmarshal(pv, &data); err != nil {
		return err
	}

	*ss = data

	return nil
}
