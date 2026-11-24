package auth

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/oxynote/oxynote/server/core/internal/apikey"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
)

// HeaderAPIKey is the request header that carries an API key's secret.
// Header names ignore case, so clients may send it as X-API-Key.
const HeaderAPIKey = "X-Api-Key" //nolint:gosec // a header name, not a credential

// _errAPIKeyNotAllowed is returned when an API key reaches a route that
// does not accept keys.
var _errAPIKeyNotAllowed = errutil.New(http.StatusForbidden, "api_key.not_allowed", "api key cannot be used here")

// apiKeyGrant is the API key a request authenticated with. A route has
// to allow keys before the request's session can be read.
type apiKeyGrant struct {
	// key is the API key the request carried.
	key apikey.APIKey

	// allowed indicates that the route accepts the key.
	allowed bool
}

// MiddlewareWithAPIKeys authenticates a request by its API key when it
// carries one, and by its session cookie otherwise. A key session can
// only be read on a route that AllowAPIKey wraps. Every other route
// refuses it, so a key reaches nothing it was not meant for.
func MiddlewareWithAPIKeys(log *slog.Logger, opt Options, client *http.Client, db KeyDB) func(http.Handler) http.Handler {
	cookies := Middleware(log, opt, client)

	return func(next http.Handler) http.Handler {
		withCookies := cookies(next)

		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			secrets := r.Header.Values(HeaderAPIKey)
			if len(secrets) == 0 {
				withCookies.ServeHTTP(w, r)
				return
			}

			ctx := r.Context()

			session, key, err := authenticateAPIKey(ctx, log, db, secrets[0])
			if err != nil {
				httpserver.RespondError(log, w, err)
				return
			}

			ctx = addAPIKeyToContext(AddSessionToContext(ctx, session), key)

			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// AllowAPIKey is a middleware that lets an API key through to the route,
// as long as the key holds the given scope. A request with a session
// cookie passes unchanged.
func AllowAPIKey(log *slog.Logger, scope apikey.Scope) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()

			grant, ok := ctx.Value(_contextKeyAPIKey).(apiKeyGrant)
			if !ok {
				next.ServeHTTP(w, r)
				return
			}

			if err := grant.key.AllowsScope(scope); err != nil {
				httpserver.RespondError(log, w, err)
				return
			}

			grant.allowed = true

			next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, _contextKeyAPIKey, grant)))
		})
	}
}

// addAPIKeyToContext stores the API key a request authenticated with. The
// route has not allowed it yet.
func addAPIKeyToContext(ctx context.Context, k apikey.APIKey) context.Context {
	return context.WithValue(ctx, _contextKeyAPIKey, apiKeyGrant{key: k})
}

// authenticateAPIKey finds the key with the given secret and returns the
// session it acts in. The key's user must still be a member of the key's
// organization, because removing a member does not remove their keys.
func authenticateAPIKey(ctx context.Context, log *slog.Logger, db KeyDB, secret string) (Session, apikey.APIKey, error) {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return Session{}, apikey.APIKey{}, httpserver.ErrNotAuthenticated
	}

	key, err := db.FetchAPIKeyBySecretHashUnsafe(ctx, apikey.HashSecret(secret))
	if err != nil {
		if errutil.IsNotFound(err) {
			return Session{}, apikey.APIKey{}, httpserver.ErrNotAuthenticated
		}

		return Session{}, apikey.APIKey{}, err
	}

	now := timeutil.Now()

	if err = key.AllowsUse(now); err != nil {
		return Session{}, apikey.APIKey{}, err
	}

	session := Session{
		UserID:               key.UserID,
		ActiveOrganizationID: key.OrganizationID,
	}

	if _, err = FetchRole(ctx, db, session); err != nil {
		return Session{}, apikey.APIKey{}, err
	}

	// the last-used time only informs the admin, so a failure to record
	// it does not refuse the request.
	if err = db.MarkAPIKeyUsed(ctx, key.ID, now); err != nil {
		log.Error("cannot record api key use",
			slog.String("api_key_id", key.ID.String()),
			slog.String("error", err.Error()),
		)
	}

	return session, *key, nil
}

// KeyDB is the database API key authentication reads.
//
//go:generate ../../../../scripts/codegen/mock -t internal KeyDB key_db
type KeyDB interface {
	DB

	// FetchAPIKeyBySecretHashUnsafe should retrieve the API key with the
	// given secret hash, in any organization.
	FetchAPIKeyBySecretHashUnsafe(ctx context.Context, secretHash []byte) (*apikey.APIKey, error)

	// MarkAPIKeyUsed should record the moment an API key was last used.
	MarkAPIKeyUsed(ctx context.Context, id xid.ID, at time.Time) error
}
