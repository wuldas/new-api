package codex

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetRequestURLAlphaSearch(t *testing.T) {
	adaptor := &Adaptor{}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:    constant.ChannelTypeCodex,
			ChannelBaseUrl: "https://chatgpt.com",
		},
		RelayMode: relayconstant.RelayModeAlphaSearch,
	}

	url, err := adaptor.GetRequestURL(info)
	require.NoError(t, err)
	assert.Equal(t, "https://chatgpt.com/backend-api/codex/alpha/search", url)
}

// The Codex backend rejects these fields, so the adaptor clears them rather
// than forwarding what the client sent.
func TestConvertOpenAIResponsesRequestDropsPenalties(t *testing.T) {
	adaptor := &Adaptor{}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeCodex},
		RelayMode:   relayconstant.RelayModeResponses,
	}

	converted, err := adaptor.ConvertOpenAIResponsesRequest(nil, info, dto.OpenAIResponsesRequest{
		Model:            "gpt-5-codex",
		Input:            json.RawMessage(`"hello"`),
		MaxOutputTokens:  lo.ToPtr(uint(128)),
		Temperature:      lo.ToPtr(1.0),
		FrequencyPenalty: json.RawMessage(`1.5`),
		PresencePenalty:  json.RawMessage(`1.5`),
	})
	require.NoError(t, err)

	request, ok := converted.(dto.OpenAIResponsesRequest)
	require.True(t, ok)
	assert.Nil(t, request.MaxOutputTokens)
	assert.Nil(t, request.Temperature)
	assert.Nil(t, request.FrequencyPenalty)
	assert.Nil(t, request.PresencePenalty)
}

// The Codex backend answers 400 to a request that does not stream, so the
// adaptor always asks for a stream upstream. The compact endpoint is a plain
// JSON endpoint and keeps what the client sent.
func TestConvertOpenAIResponsesRequestStream(t *testing.T) {
	tests := []struct {
		name       string
		relayMode  int
		wantStream *bool
	}{
		{
			name:       "responses always streams upstream",
			relayMode:  relayconstant.RelayModeResponses,
			wantStream: lo.ToPtr(true),
		},
		{
			name:       "compact keeps the client value",
			relayMode:  relayconstant.RelayModeResponsesCompact,
			wantStream: lo.ToPtr(false),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			adaptor := &Adaptor{}
			info := &relaycommon.RelayInfo{
				ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeCodex},
				RelayMode:   tt.relayMode,
			}

			converted, err := adaptor.ConvertOpenAIResponsesRequest(nil, info, dto.OpenAIResponsesRequest{
				Model:  "gpt-5-codex",
				Input:  json.RawMessage(`"hello"`),
				Stream: lo.ToPtr(false),
			})
			require.NoError(t, err)

			request, ok := converted.(dto.OpenAIResponsesRequest)
			require.True(t, ok)
			assert.Equal(t, tt.wantStream, request.Stream)
		})
	}
}

// A client that asked for a single JSON object gets the response object of the
// terminal stream event, with the usage the non-stream handler bills.
func TestDoResponseAggregatesStreamForNonStreamingClient(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeCodex},
		RelayMode:   relayconstant.RelayModeResponses,
	}
	terminalResponse := `{"id":"resp_1","object":"response","status":"completed","model":"gpt-5-codex",` +
		`"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hi"}]}],` +
		`"usage":{"input_tokens":11,"output_tokens":7,"total_tokens":18}}`
	stream := "event: response.created\n" +
		`data: {"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}` + "\n\n" +
		"event: response.output_text.delta\n" +
		`data: {"type":"response.output_text.delta","delta":"hi"}` + "\n\n" +
		"event: response.completed\n" +
		`data: {"type":"response.completed","response":` + terminalResponse + "}\n\n" +
		"data: [DONE]\n"
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}

	usage, apiErr := (&Adaptor{}).DoResponse(c, resp, info)
	require.Nil(t, apiErr)

	usageDto, ok := usage.(*dto.Usage)
	require.True(t, ok)
	assert.Equal(t, 11, usageDto.PromptTokens)
	assert.Equal(t, 7, usageDto.CompletionTokens)
	assert.Equal(t, "application/json", recorder.Header().Get("Content-Type"))
	assert.JSONEq(t, terminalResponse, recorder.Body.String())
}

// A stream that never completes must reach the client as an error instead of
// being settled as an empty response.
func TestDoResponseReportsUnusableStream(t *testing.T) {
	tests := []struct {
		name        string
		stream      string
		wantMessage string
	}{
		{
			name: "failed response",
			stream: `data: {"type":"response.failed","response":{"id":"resp_1","status":"failed",` +
				`"error":{"type":"server_error","code":"server_error","message":"upstream exploded"}}}` + "\n\n",
			wantMessage: "upstream exploded",
		},
		{
			name:        "error event",
			stream:      `data: {"type":"error","code":"rate_limit_exceeded","message":"slow down"}` + "\n\n",
			wantMessage: "codex channel: upstream stream error: slow down",
		},
		{
			name:        "no terminal event",
			stream:      `data: {"type":"response.created","response":{"id":"resp_1"}}` + "\n\n",
			wantMessage: "codex channel: stream ended before a terminal event",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			info := &relaycommon.RelayInfo{
				ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeCodex},
				RelayMode:   relayconstant.RelayModeResponses,
			}
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(tt.stream)),
			}

			usage, apiErr := (&Adaptor{}).DoResponse(c, resp, info)
			require.NotNil(t, apiErr)
			assert.Equal(t, http.StatusInternalServerError, apiErr.StatusCode)
			assert.Equal(t, tt.wantMessage, apiErr.Error())
			assert.Nil(t, usage)
			assert.Empty(t, recorder.Body.String())
		})
	}
}
