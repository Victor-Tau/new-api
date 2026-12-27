package openai

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/tokenkit"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHasOpenAIStreamOutput(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		data string
		want bool
	}{
		{
			name: "role and empty content keepalive chunk",
			data: `{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1700000005,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`,
			want: false,
		},
		{
			name: "role only chunk",
			data: `{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant"}}]}`,
			want: false,
		},
		{
			name: "null content and empty tool calls",
			data: `{"choices":[{"index":0,"delta":{"role":"assistant","content":null,"reasoning_content":null,"tool_calls":[]},"finish_reason":null}]}`,
			want: false,
		},
		{
			name: "usage only chunk with empty choices",
			data: `{"id":"chatcmpl-1","choices":[],"usage":{"prompt_tokens":100,"completion_tokens":0,"total_tokens":100}}`,
			want: false,
		},
		{
			name: "zero output content filter terminal chunk",
			data: `{"choices":[{"index":0,"delta":{"content":""},"finish_reason":"content_filter"}],"usage":{"prompt_tokens":100,"completion_tokens":0,"total_tokens":100}}`,
			want: false,
		},
		{
			name: "legacy completions empty text",
			data: `{"choices":[{"index":0,"text":"","finish_reason":null}]}`,
			want: false,
		},
		{
			name: "inline error object",
			data: `{"error":{"message":"upstream failed","type":"server_error"}}`,
			want: false,
		},
		{
			name: "non-json payload",
			data: `not-json`,
			want: false,
		},
		{
			name: "text content token",
			data: `{"choices":[{"index":0,"delta":{"content":"Hello"}}]}`,
			want: true,
		},
		{
			name: "whitespace content token",
			data: `{"choices":[{"index":0,"delta":{"content":" "}}]}`,
			want: true,
		},
		{
			name: "reasoning_content token",
			data: `{"choices":[{"index":0,"delta":{"reasoning_content":"The"}}]}`,
			want: true,
		},
		{
			name: "reasoning alias token",
			data: `{"choices":[{"index":0,"delta":{"reasoning":"Step 1"}}]}`,
			want: true,
		},
		{
			name: "reasoning_details array",
			data: `{"choices":[{"index":0,"delta":{"reasoning_details":[{"type":"reasoning.text","text":"step"}]}}]}`,
			want: true,
		},
		{
			name: "refusal token",
			data: `{"choices":[{"index":0,"delta":{"refusal":"I cannot help with that."}}]}`,
			want: true,
		},
		{
			name: "tool_calls chunk",
			data: `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":""}}]}}]}`,
			want: true,
		},
		{
			name: "legacy function_call chunk",
			data: `{"choices":[{"index":0,"delta":{"function_call":{"name":"get_weather","arguments":""}}}]}`,
			want: true,
		},
		{
			name: "audio chunk",
			data: `{"choices":[{"index":0,"delta":{"audio":{"id":"audio_1","data":"//uQ"}}}]}`,
			want: true,
		},
		{
			name: "annotations chunk",
			data: `{"choices":[{"index":0,"delta":{"annotations":[{"type":"url_citation"}]}}]}`,
			want: true,
		},
		{
			name: "multimodal content array",
			data: `{"choices":[{"index":0,"delta":{"content":[{"type":"text","text":"Hi"}]}}]}`,
			want: true,
		},
		{
			name: "legacy completions non-empty text",
			data: `{"choices":[{"index":0,"text":"Hello"}]}`,
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, hasOpenAIStreamOutput(tt.data))
		})
	}
}

func TestOaiStreamHandler_FirstResponseTimeSkipsEmptyChunks(t *testing.T) {
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	pr, pw := io.Pipe()
	go func() {
		defer pw.Close()
		_, _ = fmt.Fprint(pw, "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1700000005,\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"\"},\"finish_reason\":null}]}\n\n")
		time.Sleep(80 * time.Millisecond)
		_, _ = fmt.Fprint(pw, "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"Think\"},\"finish_reason\":null}]}\n\n")
		_, _ = fmt.Fprint(pw, "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hello\"},\"finish_reason\":null}]}\n\n")
		_, _ = fmt.Fprint(pw, "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":10,\"total_tokens\":110}}\n\n")
		_, _ = fmt.Fprint(pw, "data: [DONE]\n\n")
	}()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	stream := true
	info, err := relaycommon.GenRelayInfo(c, types.RelayFormatOpenAI, &dto.GeneralOpenAIRequest{Model: "gpt-4o", Stream: &stream}, nil)
	require.NoError(t, err)
	info.ChannelMeta = &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"}
	info.DisablePing = true

	usage, apiErr := OaiStreamHandler(c, info, &http.Response{Body: pr})
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Equal(t, 100, usage.PromptTokens)
	assert.Equal(t, 10, usage.CompletionTokens)
	assert.True(t, info.HasSendResponse())
	assert.GreaterOrEqual(t, info.FirstResponseTime.Sub(info.StartTime), 70*time.Millisecond)
	assert.Contains(t, recorder.Body.String(), `"reasoning_content":"Think"`)
	assert.Contains(t, recorder.Body.String(), `"content":"Hello"`)
}

func TestOaiStreamHandler_ZeroOutputDoesNotSetFirstResponseTime(t *testing.T) {
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	body := strings.Join([]string{
		`data: {"id":"chatcmpl-2","object":"chat.completion.chunk","created":1700000005,"model":"gpt-4o-mini","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-2","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o-mini","choices":[{"index":0,"delta":{"content":""},"finish_reason":"content_filter"}],"usage":{"prompt_tokens":100,"completion_tokens":0,"total_tokens":100}}`,
		`data: [DONE]`,
		``,
	}, "\n\n")

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	stream := true
	info, err := relaycommon.GenRelayInfo(c, types.RelayFormatOpenAI, &dto.GeneralOpenAIRequest{Model: "gpt-4o-mini", Stream: &stream}, nil)
	require.NoError(t, err)
	info.ChannelMeta = &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o-mini"}
	info.DisablePing = true

	usage, apiErr := OaiStreamHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(body))})
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Equal(t, 0, usage.CompletionTokens)
	assert.False(t, info.HasSendResponse())
}

func BenchmarkOaiStreamHandler(b *testing.B) {
	oldTimeout, writer := constant.StreamingTimeout, gin.DefaultWriter
	constant.StreamingTimeout, gin.DefaultWriter = 30, io.Discard
	b.Cleanup(func() { constant.StreamingTimeout, gin.DefaultWriter = oldTimeout, writer })
	const frame = `data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o","choices":[{"index":0,"delta":{"content":"hello"},"finish_reason":null}]}` + "\n\n"
	const tail = `data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":64,"total_tokens":1064}}` + "\n\ndata: [DONE]\n\n"
	body := strings.Repeat(frame, 64) + tail
	for _, force := range []bool{false, true} {
		b.Run(fmt.Sprintf("force=%t", force), func(b *testing.B) {
			stream := true
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for b.Loop() {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
				info, err := relaycommon.GenRelayInfo(c, types.RelayFormatOpenAI, &dto.GeneralOpenAIRequest{Model: "gpt-4o", Stream: &stream}, nil)
				if err != nil {
					b.Fatal(err)
				}
				info.ChannelMeta = &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"}
				info.ChannelSetting.ForceFormat = force
				info.DisablePing = true
				usage, apiErr := OaiStreamHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(body))})
				if apiErr != nil || usage.TotalTokens != 1064 || info.ReceivedResponseCount != 65 {
					b.Fatal("incorrect chat stream", apiErr)
				}
			}
		})
	}
}

// The test upstream will not send its next event until the first flush is
// observable. A one-frame delay would deadlock the exchange.
type firstChatFlush struct {
	*httptest.ResponseRecorder
	first chan string
}

func (w *firstChatFlush) Flush() {
	w.ResponseRecorder.Flush()
	select {
	case w.first <- w.Body.String():
	default:
	}
}

func TestChatFlushBeforeNextFrame(t *testing.T) {
	old := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = old })
	reader, writer := io.Pipe()
	out := &firstChatFlush{httptest.NewRecorder(), make(chan string, 1)}
	c, _ := gin.CreateTestContext(out)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	stream := true
	info, err := relaycommon.GenRelayInfo(c, types.RelayFormatOpenAI, &dto.GeneralOpenAIRequest{Model: "gpt-4o", Stream: &stream}, nil)
	require.NoError(t, err)
	info.ChannelMeta = &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"}
	info.DisablePing = true
	done := make(chan struct{})
	var usage *dto.Usage
	var apiErr *types.NewAPIError
	go func() {
		defer close(done)
		usage, apiErr = OaiStreamHandler(c, info, &http.Response{Body: reader})
	}()
	defer func() { _ = writer.Close(); <-done }()
	const first = `{"model":"upstream-name","custom":true,"choices":[{"delta":{"content":"one"}}]}`
	_, err = io.WriteString(writer, "data: "+first+"\n\n")
	require.NoError(t, err)
	select {
	case body := <-out.first:
		assert.Contains(t, body, "data: "+first)
	case <-time.After(3 * time.Second):
		t.Fatal("first content was held waiting for a subsequent event")
	}
	_, err = io.WriteString(writer, "data: "+`{"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":9,"completion_tokens":1,"total_tokens":10}}`+"\n\ndata: [DONE]\n\n")
	require.NoError(t, err)
	<-done
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Equal(t, 10, usage.TotalTokens)
	assert.Equal(t, 1, strings.Count(out.Body.String(), first))
	assert.NotContains(t, out.Body.String(), `"usage"`)
	assert.Equal(t, 1, strings.Count(out.Body.String(), "[DONE]"))
	require.NotNil(t, info.ResponseModel)
	assert.Equal(t, "upstream-name", info.ResponseModel.ReturnedModel)
	assert.Equal(t, "completed", info.StreamStatus.ResponseOutcome())
}

func TestChatStreamUsageAndForwarding(t *testing.T) {
	old := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = old })
	const text = `{"choices":[{"delta":{"content":"hello"}}]}`
	const usageOnly = `{"choices":[],"usage":{"prompt_tokens":15,"completion_tokens":6,"total_tokens":21}}`
	const opaqueUsage = `{"choices":"provider-specific","usage":{"prompt_tokens":15,"completion_tokens":9,"total_tokens":24}}`
	const finish = `{"choices":[{"delta":{},"finish_reason":"stop"}]}`
	const last = `{"choices":[{"delta":{"content":"end"},"finish_reason":"stop"}],"usage":{"prompt_tokens":15,"completion_tokens":7,"total_tokens":22}}`
	for _, tc := range []struct {
		name                    string
		events                  []string
		include, force          bool
		completion, usageFrames int
	}{
		{"hidden final usage", []string{text, finish, usageOnly}, false, false, 6, 0},
		{"requested final usage", []string{text, finish, usageOnly}, true, false, 6, 1},
		{"penultimate snapshot", []string{text, usageOnly, finish}, false, false, 6, 1},
		{"usage survives undecodable penultimate choices", []string{text, opaqueUsage, finish}, false, false, 9, 1},
		{"final content and usage take priority", []string{text, usageOnly, last}, false, false, 7, 2},
		{"forced format preserves final usage", []string{text, finish, usageOnly}, true, true, 6, 1},
		{"local estimate and synthesized usage", []string{text, finish}, true, false, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(out)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			stream := true
			info, err := relaycommon.GenRelayInfo(c, types.RelayFormatOpenAI, &dto.GeneralOpenAIRequest{Model: "gpt-4o", Stream: &stream}, nil)
			require.NoError(t, err)
			info.ChannelMeta = &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"}
			info.ShouldIncludeUsage, info.DisablePing, info.ChannelSetting.ForceFormat = tc.include, true, tc.force
			info.SetEstimatePromptTokens(15)
			body := "data: " + strings.Join(tc.events, "\n\ndata: ") + "\n\ndata: [DONE]\n\n"
			usage, apiErr := OaiStreamHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(body))})
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, 15, usage.PromptTokens)
			if tc.completion == 0 {
				assert.Positive(t, usage.CompletionTokens)
				assert.Equal(t, 15+usage.CompletionTokens, usage.TotalTokens)
			} else {
				assert.Equal(t, tc.completion, usage.CompletionTokens)
			}
			s := out.Body.String()
			assert.Equal(t, 1, strings.Count(s, `"hello"`))
			assert.Equal(t, tc.usageFrames, strings.Count(s, `"prompt_tokens"`))
			assert.Equal(t, 1, strings.Count(s, "[DONE]"))
			assert.True(t, strings.HasSuffix(strings.TrimSpace(s), "[DONE]"))
			if tc.events[1] == usageOnly {
				assert.Less(t, strings.Index(s, usageOnly), strings.Index(s, tc.events[2]))
			}
		})
	}
}

func TestChatStreamThinkingConversionDoesNotBillMarkup(t *testing.T) {
	old := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = old })
	body := strings.Join([]string{
		`data: {"choices":[{"delta":{"reasoning_content":"once "}}]}`,
		`data: {"choices":[{"delta":{"reasoning_content":"more "}}]}`,
		`data: {"choices":[{"delta":{"content":"hello"}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		"data: [DONE]", "",
	}, "\n\n")
	c, out, resp, info := newResponsesChatTestContext(t, body, true)
	info.RelayMode = relayconstant.RelayModeChatCompletions
	info.ChannelSetting.ThinkingToContent = true
	info.ThinkingContentInfo.IsFirstThinkingContent = true
	info.SetEstimatePromptTokens(15)
	usage, err := OaiStreamHandler(c, info, resp)
	require.Nil(t, err)
	require.NotNil(t, usage)
	assert.Equal(t, tokenkit.Estimate(info.UpstreamModelName, "once more hello"), usage.CompletionTokens)
	var parts []string
	for line := range strings.SplitSeq(out.Body.String(), "\n") {
		raw, ok := strings.CutPrefix(line, "data: ")
		if !ok || raw == "[DONE]" {
			continue
		}
		var event dto.ChatCompletionsStreamResponse
		require.NoError(t, common.UnmarshalJsonStr(raw, &event))
		for _, choice := range event.Choices {
			assert.Empty(t, choice.Delta.GetReasoningContent())
			if content := choice.Delta.GetContentString(); content != "" {
				parts = append(parts, content)
			}
		}
	}
	assert.Equal(t, []string{"<think>\nonce ", "more ", "\n</think>\n", "hello"}, parts)
}

func TestChatStreamConvertersKeepFinalUsage(t *testing.T) {
	old := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = old })
	body := strings.Join([]string{
		`data: {"id":"chat-1","model":"gpt-test","choices":[{"index":0,"delta":{"role":"assistant"}}]}`,
		`data: {"id":"chat-1","model":"gpt-test","choices":[{"index":0,"delta":{"content":"hello"}}]}`,
		`data: {"id":"chat-1","model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		`data: {"id":"chat-1","model":"gpt-test","choices":[],"usage":{"prompt_tokens":15,"completion_tokens":6,"total_tokens":21}}`,
		"data: [DONE]", "",
	}, "\n\n")
	for _, format := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatGemini} {
		t.Run(string(format), func(t *testing.T) {
			c, out, resp, info := newResponsesChatTestContext(t, body, true)
			info.RelayMode = relayconstant.RelayModeChatCompletions
			info.RelayFormat, info.FinalRequestRelayFormat = format, types.RelayFormatOpenAI
			info.ShouldIncludeUsage = false
			if format == types.RelayFormatClaude {
				info.EnsureClaudeConvertInfo()
			}
			usage, err := OaiStreamHandler(c, info, resp)
			require.Nil(t, err)
			require.NotNil(t, usage)
			assert.Equal(t, 15, usage.PromptTokens)
			assert.Equal(t, 6, usage.CompletionTokens)
			result := out.Body.String()
			assert.Equal(t, 1, strings.Count(result, `"hello"`))
			assert.NotContains(t, result, "[DONE]")
			if format == types.RelayFormatClaude {
				assert.Equal(t, 1, strings.Count(result, "event: message_start\n"))
				assert.Equal(t, 1, strings.Count(result, "event: message_stop\n"))
				assert.Contains(t, result, `"output_tokens":6`)
				return
			}
			assert.Equal(t, 1, strings.Count(result, `"finishReason":"STOP"`))
			assert.Contains(t, result, `"totalTokenCount":21`)
		})
	}
}

func TestCPRChatTerminalErrors(t *testing.T) {
	old := constant.StreamingTimeout
	constant.StreamingTimeout = 5
	t.Cleanup(func() { constant.StreamingTimeout = old })
	const failure = `{"error":{"type":"server_error","code":"capacity","message":"busy","headers":{"Retry-After":"15"},"extra":false}}`
	const partial = `{"choices":[{"delta":{"content":"answer"}}],"usage":{"prompt_tokens":15,"completion_tokens":6,"total_tokens":21}}`
	const finish = `{"choices":[{"delta":{},"finish_reason":"stop"}]}`
	for _, tc := range []struct {
		name, tail string
		force      bool
	}{
		{"failed", "data: " + failure + "\n\ndata: [DONE]\n\n", false},
		{"forced", "data: " + failure + "\n\ndata: [DONE]\n\n", true},
		{"bare EOF after finish", "data: " + finish + "\n\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(out)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			common.SetContextKey(c, constant.ContextKeyCPRAttempt, true)
			stream := true
			info, err := relaycommon.GenRelayInfo(c, types.RelayFormatOpenAI, &dto.GeneralOpenAIRequest{Model: "gpt-4o", Stream: &stream}, nil)
			require.NoError(t, err)
			info.ChannelMeta = &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"}
			info.DisablePing = true
			info.ChannelSetting.ForceFormat = tc.force
			body := ": keep-alive\n\ndata: " + partial + "\n\n" + tc.tail
			usage, apiErr := OaiStreamHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(body))})
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, 21, usage.TotalTokens)
			assert.True(t, info.StreamStatus.ResponseFailed())
			assert.Equal(t, 1, strings.Count(out.Body.String(), `"answer"`))
			if strings.Contains(tc.tail, failure) {
				assert.Equal(t, 1, strings.Count(out.Body.String(), failure))
				assert.Equal(t, "capacity", info.StreamStatus.OutcomeSnapshot().ErrorCode)
				assert.Equal(t, 1, strings.Count(out.Body.String(), "[DONE]"))
			} else {
				assert.NotContains(t, out.Body.String(), "[DONE]")
			}
		})
	}
}

func TestCPRResponsesRequiresTerminal(t *testing.T) {
	old := constant.StreamingTimeout
	constant.StreamingTimeout = 5
	t.Cleanup(func() { constant.StreamingTimeout = old })
	for _, tc := range []struct {
		name, tail, outcome string
	}{
		{"bare EOF", "", "failed"},
		{"empty completion", "data: " + `{"type":"response.completed"}` + "\n\n", "failed"},
		{"done without response", "data: [DONE]\n\n", "failed"},
		{"completed without done", "data: " + `{"type":"response.completed","response":{"status":"completed"}}` + "\n\n", "completed"},
		{"upstream failed", "data: " + `{"type":"response.failed","response":{"status":"failed","error":{"code":"busy","message":"busy"}}}` + "\n\n", "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(out)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			common.SetContextKey(c, constant.ContextKeyCPRAttempt, true)
			info := &relaycommon.RelayInfo{
				OriginModelName: "gpt-4o", IsStream: true, DisablePing: true, StartTime: time.Now(),
				RelayFormat: types.RelayFormatOpenAIResponses,
				ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"},
			}
			body := "data: " + `{"type":"response.output_text.delta","delta":"hello"}` + "\n\n" + tc.tail
			_, apiErr := OaiResponsesStreamHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(body))})
			require.Nil(t, apiErr)
			assert.Equal(t, tc.outcome, info.StreamStatus.ResponseOutcome())
			assert.Equal(t, 1, strings.Count(out.Body.String(), "hello"))
			if tc.outcome == "failed" {
				assert.NotContains(t, out.Body.String(), "response.completed")
				if tc.name == "upstream failed" {
					assert.Contains(t, out.Body.String(), "response.failed")
				} else {
					assert.Equal(t, "incomplete_stream", info.StreamStatus.OutcomeSnapshot().ErrorCode)
				}
			}
		})
	}
}

func TestCPRChatDetectsFailedDownstreamWrite(t *testing.T) {
	old := constant.StreamingTimeout
	constant.StreamingTimeout = 5
	t.Cleanup(func() { constant.StreamingTimeout = old })
	for _, write := range []int{1, 2} {
		t.Run(fmt.Sprintf("write-%d", write), func(t *testing.T) {
			out := &responsesLifecycleWriter{ResponseRecorder: httptest.NewRecorder(), failWrite: write, writeErr: io.ErrClosedPipe}
			c, _ := gin.CreateTestContext(out)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			common.SetContextKey(c, constant.ContextKeyCPRAttempt, true)
			info := &relaycommon.RelayInfo{
				OriginModelName: "gpt-4o", IsStream: true, DisablePing: true, StartTime: time.Now(),
				RelayFormat: types.RelayFormatOpenAI, RelayMode: relayconstant.RelayModeChatCompletions,
				ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"},
			}
			body := "data: " + `{"choices":[{"delta":{"content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":15,"completion_tokens":6,"total_tokens":21}}` + "\n\ndata: [DONE]\n\n"
			usage, apiErr := OaiStreamHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(body))})
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, 21, usage.TotalTokens)
			assert.True(t, info.StreamStatus.HasErrors())
			assert.NotContains(t, out.Body.String(), "[DONE]")
		})
	}
}
