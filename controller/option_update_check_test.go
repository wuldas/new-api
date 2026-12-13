package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpdateOptionRejectsInvalidUpdateCheckRepo(t *testing.T) {
	tests := []struct {
		name  string
		value string
	}{
		{name: "missing repository", value: "wuldas"},
		{name: "full URL", value: "https://github.com/wuldas/new-api"},
		{name: "extra path segment", value: "wuldas/new-api/releases"},
		{name: "path traversal", value: "../wuldas/new-api"},
		{name: "surrounding whitespace", value: " wuldas/new-api "},
		{name: "query string", value: "wuldas/new-api?per_page=1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, err := common.Marshal(map[string]any{
				"key":   "UpdateCheckRepo",
				"value": tt.value,
			})
			require.NoError(t, err)
			response := httptest.NewRecorder()
			context, _ := gin.CreateTestContext(response)
			context.Request = httptest.NewRequest(
				http.MethodPut,
				"/api/option/",
				strings.NewReader(string(body)),
			)

			UpdateOption(context)

			assert.Equal(t, http.StatusOK, response.Code)
			var payload struct {
				Success bool   `json:"success"`
				Message string `json:"message"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
			assert.False(t, payload.Success)
			assert.Equal(t, "Enter a GitHub repository in owner/repo form", payload.Message)
		})
	}
}

func TestIsValidUpdateCheckRepoAcceptsOwnerRepoForms(t *testing.T) {
	for _, value := range []string{"", "wuldas/new-api", "owner.name/repo_name-1"} {
		assert.True(t, system_setting.IsValidUpdateCheckRepo(value), value)
	}
}

func TestGetStatusReturnsConfiguredUpdateCheckRepo(t *testing.T) {
	original := system_setting.UpdateCheckRepo
	t.Cleanup(func() { system_setting.UpdateCheckRepo = original })

	for _, repo := range []string{"wuldas/new-api", ""} {
		system_setting.UpdateCheckRepo = repo
		response := httptest.NewRecorder()
		context, _ := gin.CreateTestContext(response)
		context.Request = httptest.NewRequest(http.MethodGet, "/api/status", nil)

		GetStatus(context)

		var payload struct {
			Success bool           `json:"success"`
			Data    map[string]any `json:"data"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
		require.True(t, payload.Success)
		assert.Equal(t, repo, payload.Data["update_check_repo"])
	}
}
