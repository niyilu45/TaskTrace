// SPDX-License-Identifier: AGPL-3.0-or-later
package oauth2server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"code.vikunja.io/api/pkg/config"
	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/files"
	"code.vikunja.io/api/pkg/log"
	"code.vikunja.io/api/pkg/models"
	"code.vikunja.io/api/pkg/user"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"xorm.io/xorm"
	"xorm.io/xorm/contexts"
)

// Commit an unrelated write immediately before the OAuth write, after its
// SELECT has established a WAL snapshot. This deterministically reproduces
// the desktop/background-sync race without timing-dependent sleeps.
type oauthConcurrentWrite struct {
	engine   *xorm.Engine
	armed    atomic.Bool
	verb     string
	sequence int
	err      error
}

func (h *oauthConcurrentWrite) BeforeProcess(c *contexts.ContextHook) (context.Context, error) {
	query := strings.ToLower(strings.TrimSpace(c.SQL))
	if strings.HasPrefix(query, h.verb) && strings.Contains(query, "oauth_codes") && h.armed.CompareAndSwap(true, false) {
		h.sequence++
		s := h.engine.NewSession()
		_, h.err = s.ID(2).Cols("name").Update(&user.User{Name: fmt.Sprintf("concurrent-writer-%d", h.sequence)})
		_ = s.Close()
	}
	return c.Ctx, h.err
}
func (*oauthConcurrentWrite) AfterProcess(*contexts.ContextHook) error { return nil }

func TestOAuthSessionConcurrentWrites(t *testing.T) {
	config.InitDefaultConfig()
	config.DatabaseType.Set("sqlite")
	config.DatabasePath.Set(filepath.Join(t.TempDir(), "oauth-concurrency.db"))
	log.InitLogger()
	engine, err := db.CreateDBEngine()
	require.NoError(t, err)
	engine.SetMaxOpenConns(8)
	t.Cleanup(func() { _ = engine.Close() })
	files.InitTests()
	user.InitTests()
	models.SetupTests()
	require.NoError(t, db.LoadFixtures())
	hook := &oauthConcurrentWrite{engine: engine}
	engine.AddHook(hook)
	verifier := strings.Repeat("v", 43)
	digest := sha256.Sum256([]byte(verifier))
	request := &AuthorizeRequest{
		ResponseType:        "code",
		ClientID:            "tasktrace-desktop",
		RedirectURI:         "http://127.0.0.1:3456/",
		CodeChallenge:       base64.RawURLEncoding.EncodeToString(digest[:]),
		CodeChallengeMethod: "S256",
		State:               "test-state",
	}
	grant := func(code string) *TokenRequest {
		return &TokenRequest{
			GrantType:    "authorization_code",
			ClientID:     request.ClientID,
			RedirectURI:  request.RedirectURI,
			Code:         code,
			CodeVerifier: verifier,
		}
	}
	create := func(t *testing.T) string {
		t.Helper()
		response, createErr := Authorize(request, 1)
		require.NoError(t, createErr)
		return response.Code
	}

	t.Run("authorize after unrelated commit", func(t *testing.T) {
		hook.verb = "insert"
		hook.armed.Store(true)
		response, authorizeErr := Authorize(request, 1)
		require.NoError(t, hook.err)
		require.False(t, hook.armed.Load(), "race hook must run")
		require.NoError(t, authorizeErr, "background writes must not invalidate OAuth authorization")
		assert.NotEmpty(t, response.Code)
	})
	t.Run("consume after unrelated commit", func(t *testing.T) {
		code := create(t)
		hook.verb = "delete"
		hook.armed.Store(true)
		response, exchangeErr := ExchangeToken(context.Background(), grant(code), "desktop test", "127.0.0.1")
		require.NoError(t, hook.err)
		require.False(t, hook.armed.Load(), "race hook must run")
		require.NoError(t, exchangeErr, "background writes must not invalidate OAuth code consumption")
		assert.NotEmpty(t, response.AccessToken)
		_, replayErr := ExchangeToken(context.Background(), grant(code), "desktop test", "127.0.0.1")
		var invalid *models.ErrOAuthCodeInvalid
		assert.ErrorAs(t, replayErr, &invalid, "committed code consumption must remain single-use")
	})
	t.Run("concurrent code claims have one winner", func(t *testing.T) {
		code := create(t)
		var wg sync.WaitGroup
		var winners atomic.Int32
		failures := make(chan error, 8)
		for range 8 {
			wg.Go(func() {
				_, exchangeErr := ExchangeToken(context.Background(), grant(code), "desktop test", "127.0.0.1")
				if exchangeErr == nil {
					winners.Add(1)
				} else {
					failures <- exchangeErr
				}
			})
		}
		wg.Wait()
		close(failures)
		assert.Equal(t, int32(1), winners.Load())
		for claimErr := range failures {
			var invalid *models.ErrOAuthCodeInvalid
			assert.ErrorAs(t, claimErr, &invalid)
		}
	})
	t.Run("invalid verifier remains consumed", func(t *testing.T) {
		code := create(t)
		bad := grant(code)
		bad.CodeVerifier = "wrong-verifier"
		_, exchangeErr := ExchangeToken(context.Background(), bad, "desktop test", "127.0.0.1")
		var invalid *models.ErrOAuthPKCEVerifyFailed
		require.ErrorAs(t, exchangeErr, &invalid)
		_, exchangeErr = ExchangeToken(context.Background(), grant(code), "desktop test", "127.0.0.1")
		var used *models.ErrOAuthCodeInvalid
		assert.ErrorAs(t, exchangeErr, &used)
	})
	t.Run("expired code is removed", func(t *testing.T) {
		code := create(t)
		_, updateErr := engine.Where("code = ?", models.HashSessionToken(code)).Cols("expires_at").Update(&models.OAuthCode{ExpiresAt: time.Now().Add(-time.Minute)})
		require.NoError(t, updateErr)
		_, exchangeErr := ExchangeToken(context.Background(), grant(code), "desktop test", "127.0.0.1")
		var expired *models.ErrOAuthCodeExpired
		require.ErrorAs(t, exchangeErr, &expired)
		exists, queryErr := engine.Where("code = ?", models.HashSessionToken(code)).Exist(&models.OAuthCode{})
		require.NoError(t, queryErr)
		assert.False(t, exists)
	})
}
