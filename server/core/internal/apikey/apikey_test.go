package apikey

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func Test_NewAPIKey(t *testing.T) {
	t.Parallel()

	future := time.Now().Add(time.Hour).UTC().Round(time.Microsecond)

	cc := map[string]struct {
		Input  CreateInput
		Result APIKey
		Err    error
	}{
		"Invalid input": {
			Input: CreateInput{UserID: "u2", Scopes: Scopes{ScopeDocumentsRead}},
			Err:   ErrInvalidKeyName,
		},
		"Successful creation": {
			Input: CreateInput{
				UserID:    "u2",
				KeyName:   " architect ",
				Scopes:    Scopes{ScopeDocumentsWrite, ScopeDocumentsRead, ScopeDocumentsWrite},
				ExpiresAt: null.TimeFrom(future),
			},
			Result: APIKey{
				OrganizationID: "org1",
				UserID:         "u2",
				KeyName:        "architect",
				Scopes:         Scopes{ScopeDocumentsRead, ScopeDocumentsWrite},
				ExpiresAt:      null.TimeFrom(future),
				CreatedBy:      null.StringFrom("u1"),
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, secret, err := NewAPIKey(c.Input, "org1", "u1")

			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			raw, err := base64.RawURLEncoding.DecodeString(secret)
			require.NoError(t, err)
			assert.Len(t, raw, _secretBytes)

			sum := sha256.Sum256([]byte(secret))
			assert.Equal(t, sum[:], res.SecretHash)
			assert.False(t, res.ID.IsNil())
			assert.False(t, res.CreatedAt.IsZero())

			res.SecretHash = nil
			testutil.AssertFilterEqual(t, c.Result, res, xid.ID{}, time.Time{})
		})
	}
}

func Test_HashSecret(t *testing.T) {
	t.Parallel()

	// the SHA-256 of "abc", from FIPS 180-2 appendix B.1.
	exp := []byte{
		0xba, 0x78, 0x16, 0xbf, 0x8f, 0x01, 0xcf, 0xea, 0x41, 0x41, 0x40, 0xde, 0x5d, 0xae, 0x22, 0x23,
		0xb0, 0x03, 0x61, 0xa3, 0x96, 0x17, 0x7a, 0x9c, 0xb4, 0x10, 0xff, 0x61, 0xf2, 0x00, 0x15, 0xad,
	}

	assert.Equal(t, exp, HashSecret("abc"))
}

func Test_APIKey_AllowsUse(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)

	cc := map[string]struct {
		Key APIKey
		Err error
	}{
		"Expired key": {
			Key: APIKey{ExpiresAt: null.TimeFrom(now)},
			Err: ErrExpiredKey,
		},
		"Key without expiry": {
			Key: APIKey{},
		},
		"Key before its expiry": {
			Key: APIKey{ExpiresAt: null.TimeFrom(now.Add(time.Second))},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Key.AllowsUse(now))
		})
	}
}

func Test_APIKey_AllowsScope(t *testing.T) {
	t.Parallel()

	k := APIKey{Scopes: Scopes{ScopeDocumentsRead}}

	cc := map[string]struct {
		Scope Scope
		Err   error
	}{
		"Missing scope": {
			Scope: ScopeDocumentsWrite,
			Err:   ErrMissingScope,
		},
		"Held scope": {
			Scope: ScopeDocumentsRead,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, k.AllowsScope(c.Scope))
		})
	}
}

func Test_CreateInput_Validate(t *testing.T) {
	t.Parallel()

	valid := CreateInput{UserID: "u2", KeyName: "architect", Scopes: Scopes{ScopeDocumentsRead}}

	cc := map[string]struct {
		Input CreateInput
		Err   error
	}{
		"Missing user": {
			Input: CreateInput{KeyName: "architect", Scopes: Scopes{ScopeDocumentsRead}},
			Err:   ErrInvalidUser,
		},
		"Blank name": {
			Input: CreateInput{UserID: "u2", KeyName: "  ", Scopes: Scopes{ScopeDocumentsRead}},
			Err:   ErrInvalidKeyName,
		},
		"Name too long": {
			Input: CreateInput{UserID: "u2", KeyName: strings.Repeat("a", _maxKeyNameLength+1), Scopes: Scopes{ScopeDocumentsRead}},
			Err:   ErrKeyNameTooLong,
		},
		"No scopes": {
			Input: CreateInput{UserID: "u2", KeyName: "architect"},
			Err:   ErrNoScopes,
		},
		"Unknown scope": {
			Input: CreateInput{UserID: "u2", KeyName: "architect", Scopes: Scopes{"data-sources:read"}},
			Err:   ErrInvalidScope,
		},
		"Expiry in the past": {
			Input: CreateInput{
				UserID:    "u2",
				KeyName:   "architect",
				Scopes:    Scopes{ScopeDocumentsRead},
				ExpiresAt: null.TimeFrom(time.Now().Add(-time.Minute)),
			},
			Err: ErrInvalidExpiry,
		},
		"Valid input": {
			Input: valid,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Input.Validate())
		})
	}
}

func Test_CreateInput_sanitize(t *testing.T) {
	t.Parallel()

	inp := CreateInput{
		UserID:  " u2 ",
		KeyName: " architect ",
		Scopes:  Scopes{"unknown", ScopeDocumentsWrite, ScopeDocumentsRead, ScopeDocumentsWrite},
	}

	assert.Equal(t, CreateInput{
		UserID:  "u2",
		KeyName: "architect",
		Scopes:  Scopes{ScopeDocumentsRead, ScopeDocumentsWrite, "unknown"},
	}, inp.sanitize())
	assert.Equal(t, Scopes{"unknown", ScopeDocumentsWrite, ScopeDocumentsRead, ScopeDocumentsWrite}, inp.Scopes)
}

func Test_scopeRank(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 0, scopeRank(ScopeDocumentsRead))
	assert.Equal(t, 1, scopeRank(ScopeDocumentsWrite))
	assert.Equal(t, 2, scopeRank("unknown"))
}

func Test_Scope_Validate(t *testing.T) {
	t.Parallel()

	assert.NoError(t, ScopeDocumentsRead.Validate())
	assert.NoError(t, ScopeDocumentsWrite.Validate())
	assert.Equal(t, ErrInvalidScope, Scope("documents:delete").Validate())
}

func Test_Scope_MarshalText(t *testing.T) {
	t.Parallel()

	text, err := ScopeDocumentsRead.MarshalText()
	require.NoError(t, err)
	assert.Equal(t, "documents:read", string(text))
}

func Test_Scope_UnmarshalText(t *testing.T) {
	t.Parallel()

	var s Scope

	require.NoError(t, s.UnmarshalText([]byte(" Documents:Write ")))
	assert.Equal(t, ScopeDocumentsWrite, s)
}

func Test_Scopes_Has(t *testing.T) {
	t.Parallel()

	ss := Scopes{ScopeDocumentsRead}

	assert.True(t, ss.Has(ScopeDocumentsRead))
	assert.False(t, ss.Has(ScopeDocumentsWrite))
}

func Test_Scopes_Value(t *testing.T) {
	t.Parallel()

	v, err := Scopes{ScopeDocumentsRead, ScopeDocumentsWrite}.Value()
	require.NoError(t, err)

	b, ok := v.([]byte)
	require.True(t, ok)
	assert.JSONEq(t, `["documents:read","documents:write"]`, string(b))
}

func Test_Scopes_Scan(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Src    any
		Result Scopes
		Err    error
	}{
		"Invalid source type": {
			Src: 1,
			Err: assert.AnError,
		},
		"Invalid JSON": {
			Src: []byte("{"),
			Err: assert.AnError,
		},
		"Bytes source": {
			Src:    []byte(`["documents:read"]`),
			Result: Scopes{ScopeDocumentsRead},
		},
		"String source": {
			Src:    `["documents:write"]`,
			Result: Scopes{ScopeDocumentsWrite},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var ss Scopes

			err := ss.Scan(c.Src)

			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, ss)
		})
	}
}
