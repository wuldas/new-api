package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// codexTokenServer stands in for the OpenAI token endpoint and records the
// forms it was called with.
type codexTokenServer struct {
	server *httptest.Server
	mu     sync.Mutex
	forms  []url.Values
}

func newCodexTokenServer(t *testing.T, reply map[string]any) *codexTokenServer {
	t.Helper()
	fake := &codexTokenServer{}
	fake.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		fake.mu.Lock()
		fake.forms = append(fake.forms, r.PostForm)
		fake.mu.Unlock()
		body, err := common.Marshal(reply)
		require.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		_, err = w.Write(body)
		require.NoError(t, err)
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

func (f *codexTokenServer) requests() []url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.forms)
}

func codexTestToken(t *testing.T, claims map[string]any) string {
	t.Helper()
	payload, err := common.Marshal(claims)
	require.NoError(t, err)
	return "header." + base64.RawURLEncoding.EncodeToString(payload) + ".signature"
}

func codexLoginPayload(t *testing.T, flow string) codexOAuthLoginPayload {
	t.Helper()
	stored, err := model.GetAuthFlow(flow, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeCodexLogin})
	require.NoError(t, err)
	var payload codexOAuthLoginPayload
	require.NoError(t, common.UnmarshalJsonStr(stored.Payload, &payload))
	return payload
}

func codexCallback(state string) string {
	return codexOAuthRedirectURI + "?code=code-1&state=" + url.QueryEscape(state)
}

func TestCodexOAuthLoginAuthorizeURL(t *testing.T) {
	useProviderPluginDatabase(t)

	start, err := StartCodexOAuthLogin(loginAdmin, "")
	require.NoError(t, err)
	payload := codexLoginPayload(t, start.Flow)

	authorize, err := url.Parse(start.URL)
	require.NoError(t, err)
	assert.Equal(t, "https", authorize.Scheme)
	assert.Equal(t, "auth.openai.com", authorize.Host)
	assert.Equal(t, "/oauth/authorize", authorize.Path)

	query := authorize.Query()
	assert.Equal(t, "code", query.Get("response_type"))
	assert.Equal(t, codexOAuthClientID, query.Get("client_id"))
	assert.Equal(t, codexOAuthRedirectURI, query.Get("redirect_uri"))
	assert.Equal(t, codexOAuthScopes, query.Get("scope"))
	assert.Equal(t, "S256", query.Get("code_challenge_method"))
	assert.Equal(t, "true", query.Get("id_token_add_organizations"))
	assert.Equal(t, "true", query.Get("codex_cli_simplified_flow"))
	assert.Equal(t, codexOAuthOriginator, query.Get("originator"))
	assert.Equal(t, payload.State, query.Get("state"))
	assert.Empty(t, query.Get("code_verifier"))

	challenge := sha256.Sum256([]byte(payload.CodeVerifier))
	assert.Equal(t, base64.RawURLEncoding.EncodeToString(challenge[:]), query.Get("code_challenge"))
}

func TestCodexOAuthLoginExchangeReturnsCredentialOnce(t *testing.T) {
	useProviderPluginDatabase(t)
	idToken := codexTestToken(t, map[string]any{
		"email":                       "user@example.com",
		"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": "acct-1"},
	})
	fake := newCodexTokenServer(t, map[string]any{
		"access_token":  "access-1",
		"refresh_token": "refresh-1",
		"id_token":      idToken,
		"expires_in":    3600,
	})

	start, err := StartCodexOAuthLogin(loginAdmin, "")
	require.NoError(t, err)
	payload := codexLoginPayload(t, start.Flow)

	result, err := completeCodexOAuthLogin(context.Background(), loginAdmin, start.Flow, codexCallback(payload.State), fake.server.URL)
	require.NoError(t, err)
	assert.Equal(t, "user@example.com", result.Email)
	assert.Equal(t, "acct-1", result.AccountID)

	var key CodexOAuthKey
	require.NoError(t, common.UnmarshalJsonStr(result.Key, &key))
	assert.Equal(t, "access-1", key.AccessToken)
	assert.Equal(t, "refresh-1", key.RefreshToken)
	assert.Equal(t, idToken, key.IDToken)
	assert.Equal(t, "acct-1", key.AccountID)
	assert.Equal(t, "user@example.com", key.Email)
	assert.Equal(t, "codex", key.Type)
	expired, err := time.Parse(time.RFC3339, key.Expired)
	require.NoError(t, err)
	assert.True(t, expired.After(time.Now()))

	requests := fake.requests()
	require.Len(t, requests, 1)
	assert.Equal(t, "authorization_code", requests[0].Get("grant_type"))
	assert.Equal(t, codexOAuthClientID, requests[0].Get("client_id"))
	assert.Equal(t, "code-1", requests[0].Get("code"))
	assert.Equal(t, codexOAuthRedirectURI, requests[0].Get("redirect_uri"))
	assert.Equal(t, payload.CodeVerifier, requests[0].Get("code_verifier"))

	// The flow is used up, so replaying the callback cannot sign in again.
	_, err = completeCodexOAuthLogin(context.Background(), loginAdmin, start.Flow, codexCallback(payload.State), fake.server.URL)
	require.Error(t, err)
	assert.Equal(t, "Login flow is invalid or has expired", err.Error())
	assert.Len(t, fake.requests(), 1)
}

func TestCodexOAuthLoginRejectsUnusableCallbacks(t *testing.T) {
	tests := []struct {
		name      string
		identity  PluginLoginIdentity
		callback  func(state string) string
		wantError string
	}{
		{
			name:      "another session",
			identity:  PluginLoginIdentity{UserID: loginAdmin.UserID, SessionID: "session-b"},
			callback:  codexCallback,
			wantError: "Login flow is invalid or has expired",
		},
		{
			name:      "another administrator",
			identity:  PluginLoginIdentity{UserID: loginAdmin.UserID + 1, SessionID: loginAdmin.SessionID},
			callback:  codexCallback,
			wantError: "Login flow is invalid or has expired",
		},
		{
			name:      "state of another sign-in",
			identity:  loginAdmin,
			callback:  func(string) string { return codexCallback("other-state") },
			wantError: "The callback does not belong to this login",
		},
		{
			name:      "no code",
			identity:  loginAdmin,
			callback:  func(state string) string { return codexOAuthRedirectURI + "?state=" + url.QueryEscape(state) },
			wantError: "The pasted address is not a valid callback address",
		},
		{
			name:      "not an address",
			identity:  loginAdmin,
			callback:  func(string) string { return "code-1" },
			wantError: "The pasted address is not a valid callback address",
		},
		{
			name:     "vendor refused",
			identity: loginAdmin,
			callback: func(state string) string {
				return codexOAuthRedirectURI + "?error=access_denied&state=" + url.QueryEscape(state)
			},
			wantError: "The login was refused: access_denied",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useProviderPluginDatabase(t)
			fake := newCodexTokenServer(t, map[string]any{
				"access_token":  "access-1",
				"refresh_token": "refresh-1",
				"expires_in":    3600,
			})
			start, err := StartCodexOAuthLogin(loginAdmin, "")
			require.NoError(t, err)
			state := codexLoginPayload(t, start.Flow).State

			_, err = completeCodexOAuthLogin(context.Background(), tt.identity, start.Flow, tt.callback(state), fake.server.URL)
			require.Error(t, err)
			assert.Equal(t, tt.wantError, err.Error())
			assert.Empty(t, fake.requests())
		})
	}
}

func TestCodexOAuthLoginRejectsIncompleteTokenResponses(t *testing.T) {
	tests := []struct {
		name      string
		reply     map[string]any
		wantError string
	}{
		{
			name: "no refresh token",
			reply: map[string]any{
				"access_token": "access-1",
				"id_token": codexTestToken(t, map[string]any{
					"email":                       "user@example.com",
					"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": "acct-1"},
				}),
				"expires_in": 3600,
			},
			wantError: "The sign-in did not return a refresh token. Please try again.",
		},
		{
			name: "no account id",
			reply: map[string]any{
				"access_token":  "access-1",
				"refresh_token": "refresh-1",
				"id_token":      codexTestToken(t, map[string]any{"email": "user@example.com"}),
				"expires_in":    3600,
			},
			wantError: "The sign-in response did not include an account ID. Please try again.",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useProviderPluginDatabase(t)
			fake := newCodexTokenServer(t, tt.reply)

			start, err := StartCodexOAuthLogin(loginAdmin, "")
			require.NoError(t, err)
			state := codexLoginPayload(t, start.Flow).State

			_, err = completeCodexOAuthLogin(context.Background(), loginAdmin, start.Flow, codexCallback(state), fake.server.URL)
			require.Error(t, err)
			assert.Equal(t, tt.wantError, err.Error())
		})
	}
}

func TestCodexOAuthLoginStartRejectsUnusableProxy(t *testing.T) {
	useProviderPluginDatabase(t)

	start, err := StartCodexOAuthLogin(loginAdmin, "ftp://proxy")
	require.Error(t, err)
	assert.Empty(t, start.Flow)
	assert.Empty(t, start.URL)
}
