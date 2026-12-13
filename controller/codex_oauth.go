package controller

import (
	"errors"
	"io"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

type codexOAuthStartRequest struct {
	Proxy string `json:"proxy"`
}

type codexOAuthExchangeRequest struct {
	Flow        string `json:"flow"`
	CallbackURL string `json:"callback_url"`
}

// StartCodexOAuthLogin opens a Codex sign-in flow for the administrator.
func StartCodexOAuthLogin(c *gin.Context) {
	identity, ok := pluginLoginIdentity(c)
	if !ok {
		return
	}
	var request codexOAuthStartRequest
	if err := common.DecodeJson(c.Request.Body, &request); err != nil && !errors.Is(err, io.EOF) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	result, err := service.StartCodexOAuthLogin(identity, request.Proxy)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"flow":       result.Flow,
		"auth_url":   result.URL,
		"expires_at": result.ExpiresAt.Unix(),
	})
}

// ExchangeCodexOAuthLogin exchanges the pasted callback of a sign-in flow for
// the channel credential.
func ExchangeCodexOAuthLogin(c *gin.Context) {
	identity, ok := pluginLoginIdentity(c)
	if !ok {
		return
	}
	var request codexOAuthExchangeRequest
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	result, err := service.CompleteCodexOAuthLogin(c.Request.Context(), identity, request.Flow, request.CallbackURL)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "channel.codex_oauth_login", map[string]any{
		"account_id": result.AccountID,
		"email":      result.Email,
	})
	common.ApiSuccess(c, gin.H{
		"key":        result.Key,
		"email":      result.Email,
		"account_id": result.AccountID,
		"expires_at": result.ExpiresAt.Unix(),
	})
}
