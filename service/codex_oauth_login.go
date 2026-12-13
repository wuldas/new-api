package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const (
	codexOAuthAuthorizeEndpoint = "https://auth.openai.com/oauth/authorize"
	// OpenAI registers only the Codex CLI callback for this client, so the
	// browser cannot be redirected back to this server and the administrator
	// pastes the address the sign-in lands on.
	codexOAuthRedirectURI   = "http://localhost:1455/auth/callback"
	codexOAuthScopes        = "openid profile email offline_access"
	codexOAuthOriginator    = "codex_cli_rs"
	codexOAuthLoginProvider = "codex"
	codexOAuthLoginFlowTTL  = 15 * time.Minute
)

// CodexOAuthLoginStart is what the browser needs to sign in: the address of the
// sign-in page and the flow its pasted callback belongs to.
type CodexOAuthLoginStart struct {
	Flow      string
	URL       string
	ExpiresAt time.Time
}

// CodexOAuthLoginResult holds the credential of a finished sign-in. Key is the
// channel key JSON; the rest is its non-secret summary.
type CodexOAuthLoginResult struct {
	Key       string
	Email     string
	AccountID string
	ExpiresAt time.Time
}

// codexOAuthLoginPayload is the server-side state of a sign-in.
type codexOAuthLoginPayload struct {
	State        string `json:"state"`
	CodeVerifier string `json:"code_verifier"`
	Proxy        string `json:"proxy,omitempty"`
}

type codexOAuthTokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	ExpiresIn    int    `json:"expires_in"`
}

// StartCodexOAuthLogin opens a sign-in flow bound to the administrator's
// session. proxy is used for the code exchange only.
func StartCodexOAuthLogin(identity PluginLoginIdentity, proxy string) (CodexOAuthLoginStart, error) {
	if identity.UserID <= 0 || identity.SessionID == "" {
		logCodexOAuthLoginFailure(identity.UserID, "invalid_identity")
		return CodexOAuthLoginStart{}, common.NewMessage("Login flow is invalid or has expired")
	}
	proxy = strings.TrimSpace(proxy)
	if _, err := getCodexOAuthHTTPClient(proxy); err != nil {
		logCodexOAuthLoginFailure(identity.UserID, "invalid_proxy")
		return CodexOAuthLoginStart{}, err
	}
	state, err := codexOAuthRandomHex(32)
	if err != nil {
		return CodexOAuthLoginStart{}, err
	}
	codeVerifier, err := codexOAuthRandomHex(64)
	if err != nil {
		return CodexOAuthLoginStart{}, err
	}
	payload, err := common.Marshal(codexOAuthLoginPayload{State: state, CodeVerifier: codeVerifier, Proxy: proxy})
	if err != nil {
		return CodexOAuthLoginStart{}, err
	}
	expiresAt := time.Now().Add(codexOAuthLoginFlowTTL)
	flow, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose:   model.AuthFlowPurposeCodexLogin,
		Provider:  codexOAuthLoginProvider,
		UserId:    identity.UserID,
		SessionId: identity.SessionID,
		Payload:   string(payload),
		ExpiresAt: expiresAt,
	})
	if err != nil {
		return CodexOAuthLoginStart{}, err
	}
	return CodexOAuthLoginStart{Flow: flow, URL: codexOAuthAuthorizeURL(state, codeVerifier), ExpiresAt: expiresAt}, nil
}

// CompleteCodexOAuthLogin exchanges the code of a pasted callback for a
// credential. The flow is consumed before the exchange, because the upstream
// may already have used the code: a failed exchange needs a new sign-in.
func CompleteCodexOAuthLogin(ctx context.Context, identity PluginLoginIdentity, flow, callbackURL string) (*CodexOAuthLoginResult, error) {
	return completeCodexOAuthLogin(ctx, identity, flow, callbackURL, codexOAuthTokenURL)
}

func completeCodexOAuthLogin(ctx context.Context, identity PluginLoginIdentity, flow, callbackURL, tokenURL string) (*CodexOAuthLoginResult, error) {
	invalid := common.NewMessage("Login flow is invalid or has expired")
	if identity.UserID <= 0 || identity.SessionID == "" || strings.TrimSpace(flow) == "" {
		logCodexOAuthLoginFailure(identity.UserID, "invalid_flow")
		return nil, invalid
	}
	params, err := pastedCallbackParams(callbackURL)
	if err != nil {
		logCodexOAuthLoginFailure(identity.UserID, "invalid_callback")
		return nil, err
	}
	if vendorError, refused := params["error"]; refused {
		// The vendor refused; only its error code is shown.
		if !vendorErrorCodePattern.MatchString(vendorError) {
			vendorError = "unknown_error"
		}
		logCodexOAuthLoginFailure(identity.UserID, "vendor_refused")
		return nil, common.NewMessage("The login was refused: {{error}}", map[string]any{"error": vendorError})
	}

	match := model.AuthFlowMatch{
		Purpose:   model.AuthFlowPurposeCodexLogin,
		Provider:  codexOAuthLoginProvider,
		UserId:    identity.UserID,
		SessionId: identity.SessionID,
	}
	stored, err := model.GetAuthFlow(flow, match)
	if err != nil {
		logCodexOAuthLoginFailure(identity.UserID, "invalid_flow")
		return nil, invalid
	}
	var payload codexOAuthLoginPayload
	if err := common.UnmarshalJsonStr(stored.Payload, &payload); err != nil {
		logCodexOAuthLoginFailure(identity.UserID, "invalid_flow")
		return nil, invalid
	}
	// The state ties the pasted address to this flow, so a code issued to
	// another sign-in cannot be exchanged here.
	if subtle.ConstantTimeCompare([]byte(params["state"]), []byte(payload.State)) != 1 {
		logCodexOAuthLoginFailure(identity.UserID, "state_mismatch")
		return nil, common.NewMessage("The callback does not belong to this login")
	}
	code := strings.TrimSpace(params["code"])
	if code == "" {
		logCodexOAuthLoginFailure(identity.UserID, "invalid_callback")
		return nil, common.NewMessage("The pasted address is not a valid callback address")
	}
	if _, err := model.ConsumeAuthFlow(flow, match); err != nil {
		logCodexOAuthLoginFailure(identity.UserID, "invalid_flow")
		return nil, invalid
	}

	client, err := getCodexOAuthHTTPClient(payload.Proxy)
	if err != nil {
		logCodexOAuthLoginFailure(identity.UserID, "invalid_proxy")
		return nil, err
	}
	exchangeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tokens, err := exchangeCodexOAuthCode(exchangeCtx, client, tokenURL, code, payload.CodeVerifier)
	if err != nil {
		common.SysError(common.LogText("codex oauth login: code exchange failed: %s", err.Error()))
		return nil, common.NewMessage("Codex sign-in failed. Please try again")
	}
	key, expiresAt, err := codexOAuthKeyFromTokens(tokens)
	if err != nil {
		logCodexOAuthLoginFailure(identity.UserID, "incomplete_token_response")
		return nil, err
	}
	encoded, err := common.Marshal(key)
	if err != nil {
		return nil, err
	}
	return &CodexOAuthLoginResult{Key: string(encoded), Email: key.Email, AccountID: key.AccountID, ExpiresAt: expiresAt}, nil
}

func exchangeCodexOAuthCode(ctx context.Context, client *http.Client, tokenURL, code, codeVerifier string) (*codexOAuthTokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("client_id", codexOAuthClientID)
	form.Set("code", code)
	form.Set("redirect_uri", codexOAuthRedirectURI)
	form.Set("code_verifier", codeVerifier)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var payload codexOAuthTokenResponse
	if err := common.DecodeJson(resp.Body, &payload); err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("codex oauth code exchange failed: status=%d", resp.StatusCode)
	}
	if strings.TrimSpace(payload.AccessToken) == "" {
		return nil, errors.New("codex oauth code exchange response missing access_token")
	}
	return &payload, nil
}

func codexOAuthKeyFromTokens(tokens *codexOAuthTokenResponse) (CodexOAuthKey, time.Time, error) {
	key := CodexOAuthKey{
		IDToken:      strings.TrimSpace(tokens.IDToken),
		AccessToken:  strings.TrimSpace(tokens.AccessToken),
		RefreshToken: strings.TrimSpace(tokens.RefreshToken),
		Type:         "codex",
		LastRefresh:  time.Now().Format(time.RFC3339),
	}
	if key.RefreshToken == "" {
		return CodexOAuthKey{}, time.Time{}, common.NewMessage("The sign-in did not return a refresh token. Please try again.")
	}
	expiresIn := tokens.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 3600
	}
	expiresAt := time.Now().Add(time.Duration(expiresIn) * time.Second)
	key.Expired = expiresAt.Format(time.RFC3339)

	// The id token carries the account and the email; the access token is the
	// fallback for a response without one.
	for _, token := range []string{key.IDToken, key.AccessToken} {
		if token == "" {
			continue
		}
		if key.AccountID == "" {
			if accountID, ok := ExtractCodexAccountIDFromJWT(token); ok {
				key.AccountID = accountID
			}
		}
		if key.Email == "" {
			if email, ok := ExtractEmailFromJWT(token); ok {
				key.Email = email
			}
		}
	}
	if key.AccountID == "" {
		return CodexOAuthKey{}, time.Time{}, common.NewMessage("The sign-in response did not include an account ID. Please try again.")
	}
	return key, expiresAt, nil
}

func codexOAuthAuthorizeURL(state, codeVerifier string) string {
	params := url.Values{}
	params.Set("response_type", "code")
	params.Set("client_id", codexOAuthClientID)
	params.Set("redirect_uri", codexOAuthRedirectURI)
	params.Set("scope", codexOAuthScopes)
	params.Set("state", state)
	params.Set("code_challenge", codexOAuthCodeChallenge(codeVerifier))
	params.Set("code_challenge_method", "S256")
	params.Set("id_token_add_organizations", "true")
	params.Set("codex_cli_simplified_flow", "true")
	params.Set("originator", codexOAuthOriginator)
	return codexOAuthAuthorizeEndpoint + "?" + params.Encode()
}

func codexOAuthCodeChallenge(codeVerifier string) string {
	sum := sha256.Sum256([]byte(codeVerifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func codexOAuthRandomHex(size int) (string, error) {
	random := make([]byte, size)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	return hex.EncodeToString(random), nil
}

// The category keeps a state mismatch, an expired flow and a vendor refusal
// apart in the log; the flow token, the state and the code stay out of it.
func logCodexOAuthLoginFailure(userID int, category string) {
	common.SysLog(common.LogText("codex oauth login failed: user_id=%d category=%s", userID, category))
}
