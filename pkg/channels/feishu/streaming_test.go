//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	lark "github.com/larksuite/oapi-sdk-go/v3"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/config"
)

type feishuTestRequest struct {
	method string
	path   string
	body   map[string]any
}

type feishuTestServer struct {
	server *httptest.Server

	mu            sync.Mutex
	requests      []feishuTestRequest
	failCreate    bool
	failCotCreate bool
	failCotWrite  bool
}

func newFeishuTestServer(t *testing.T) *feishuTestServer {
	t.Helper()

	s := &feishuTestServer{}
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := map[string]any{}
		if r.Body != nil {
			data, _ := io.ReadAll(r.Body)
			if len(data) > 0 {
				_ = json.Unmarshal(data, &body)
			}
		}

		s.mu.Lock()
		s.requests = append(s.requests, feishuTestRequest{method: r.Method, path: r.URL.Path, body: body})
		failCreate := s.failCreate
		failCotCreate := s.failCotCreate
		failCotWrite := s.failCotWrite
		s.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
			_, _ = io.WriteString(w, `{"code":0,"msg":"ok","tenant_access_token":"t-test","expire":7200}`)
		case r.Method == http.MethodPost && r.URL.Path == "/open-apis/cardkit/v1/cards":
			_, _ = io.WriteString(w, `{"code":0,"data":{"card_id":"card_1"}}`)
		case strings.HasPrefix(r.URL.Path, "/open-apis/cardkit/v1/cards/card_1"):
			_, _ = io.WriteString(w, `{"code":0,"data":{}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/open-apis/im/v1/message_cot":
			if failCotCreate {
				_, _ = io.WriteString(w, `{"code":999,"msg":"cot create failed"}`)
				return
			}
			_, _ = io.WriteString(w, `{"code":0,"msg":"ok","data":{"cot_id":"cot_1","message_id":"om_cot"}}`)
		case r.Method == http.MethodPut && r.URL.Path == "/open-apis/im/v1/message_cot":
			if failCotWrite {
				_, _ = io.WriteString(w, `{"code":999,"msg":"cot write failed"}`)
				return
			}
			_, _ = io.WriteString(w, `{"code":0,"msg":"ok"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/open-apis/im/v1/messages":
			if failCreate {
				_, _ = io.WriteString(w, `{"code":999,"msg":"create failed"}`)
				return
			}
			_, _ = io.WriteString(w, `{"code":0,"msg":"ok","data":{"message_id":"om_created"}}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/reply"):
			_, _ = io.WriteString(w, `{"code":0,"msg":"ok","data":{"message_id":"om_replied"}}`)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages/"):
			_, _ = io.WriteString(w, `{"code":0,"msg":"ok"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.server.Close)
	return s
}

func (s *feishuTestServer) snapshot() []feishuTestRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]feishuTestRequest, len(s.requests))
	copy(out, s.requests)
	return out
}

func (s *feishuTestServer) requestsMatching(method string, match func(path string) bool) []feishuTestRequest {
	var out []feishuTestRequest
	for _, req := range s.snapshot() {
		if req.method == method && match(req.path) {
			out = append(out, req)
		}
	}
	return out
}

func (s *feishuTestServer) creates() []feishuTestRequest {
	return s.requestsMatching(http.MethodPost, func(path string) bool {
		return path == "/open-apis/im/v1/messages"
	})
}

func (s *feishuTestServer) replies() []feishuTestRequest {
	return s.requestsMatching(http.MethodPost, func(path string) bool {
		return strings.HasSuffix(path, "/reply")
	})
}

func (s *feishuTestServer) deletes() []feishuTestRequest {
	return s.requestsMatching(http.MethodDelete, func(path string) bool {
		return strings.HasPrefix(path, "/open-apis/im/v1/messages/")
	})
}

func newTestFeishuChannel(t *testing.T, baseURL string, cfg *config.FeishuSettings) *FeishuChannel {
	t.Helper()

	if cfg == nil {
		cfg = &config.FeishuSettings{}
	}
	tc := newTokenCache()
	ch := &FeishuChannel{
		BaseChannel: channels.NewBaseChannel("feishu", cfg, nil, nil),
		config:      cfg,
		tokenCache:  tc,
		client:      lark.NewClient("cli_test", "secret", lark.WithOpenBaseUrl(baseURL), lark.WithTokenCache(tc)),
		progress:    channels.NewToolFeedbackAnimator(nil),
	}
	ch.deleteMessageFn = ch.deleteMessageAPI
	ch.sendMediaPartFn = ch.sendMediaPart
	ch.sendTextFn = ch.sendText
	ch.SetOwner(ch)
	ch.SetRunning(true)
	return ch
}

func cardMarkdown(t *testing.T, raw string) string {
	t.Helper()

	var card struct {
		Schema string `json:"schema"`
		Body   struct {
			Elements []struct {
				Tag     string `json:"tag"`
				Content string `json:"content"`
			} `json:"elements"`
		} `json:"body"`
	}
	if err := json.Unmarshal([]byte(raw), &card); err != nil {
		t.Fatalf("unmarshal card: %v\nraw=%s", err, raw)
	}
	if card.Schema != "2.0" {
		t.Fatalf("card schema = %q, want 2.0", card.Schema)
	}
	for _, element := range card.Body.Elements {
		if element.Tag == "markdown" {
			return element.Content
		}
	}
	t.Fatalf("card has no markdown element: %s", raw)
	return ""
}

func TestCardStreamKeepsOneMessageAcrossSplitMarkers(t *testing.T) {
	srv := newFeishuTestServer(t)
	ch := newTestFeishuChannel(
		t,
		srv.server.URL,
		&config.FeishuSettings{Streaming: config.StreamingConfig{Enabled: true}},
	)
	stream, err := ch.BeginStream(t.Context(), "oc_chat")
	if err != nil {
		t.Fatal(err)
	}
	if len(srv.creates()) != 0 {
		t.Fatal("opening a turn sent an empty placeholder")
	}
	if id, sendErr := ch.SendPlaceholder(t.Context(), "oc_chat"); id != "" || sendErr != nil {
		t.Fatalf("unexpected extra placeholder %s: %v", id, sendErr)
	}
	const marker = channels.MessageSplitMarker
	for i := 1; i < len(marker); i++ {
		if got := cardBody("一"+marker[:i], false); got != "一" {
			t.Fatalf("partial marker of length %d leaked into %q", i, got)
		}
		if err = stream.Update(t.Context(), "一"+marker[:i]); err != nil {
			t.Fatal(err)
		}
	}
	if err = stream.Finalize(t.Context(), "一"+marker+"二"); err != nil {
		t.Fatal(err)
	}
	creates := srv.creates()
	if len(creates) != 1 || len(srv.deletes()) != 0 ||
		!strings.Contains(creates[0].body["content"].(string), "card_1") {
		t.Fatalf("expected one CardKit reference, got %v", creates)
	}
	var finalBody string
	for _, req := range srv.snapshot() {
		if !strings.HasPrefix(req.path, "/open-apis/cardkit/") {
			continue
		}
		body, _ := json.Marshal(req.body)
		if strings.Contains(string(body), "SPLIT") || strings.Contains(string(body), "一\\u003c") {
			t.Fatalf("partial marker leaked to %s", req.path)
		}
		if req.path == "/open-apis/cardkit/v1/cards/card_1" {
			finalBody = string(body)
		}
	}
	if !strings.Contains(finalBody, "一") || !strings.Contains(finalBody, "二") {
		t.Fatalf("missing final paragraphs: %s", finalBody)
	}
}

func TestStreamKeepsThreadedRepliesOnOrdinaryPath(t *testing.T) {
	for _, mode := range []string{"card", "live"} {
		srv := newFeishuTestServer(t)
		ch := newTestFeishuChannel(t, srv.server.URL, &config.FeishuSettings{
			Streaming: config.StreamingConfig{Enabled: true}, StepPushMode: mode, ReplyInThread: true,
		})
		in := bus.InboundContext{Channel: "office", ChatID: "oc_chat", ChatType: "group", MessageID: "om_a"}
		ctx := bus.WithStreamTarget(t.Context(), &in)
		if _, err := ch.BeginStream(ctx, in.ChatID); err == nil || len(srv.snapshot()) != 0 {
			t.Fatalf("%s attempted delivery outside the thread", mode)
		}
	}
}

func TestSendRepliesInThreadForGroupChat(t *testing.T) {
	srv := newFeishuTestServer(t)
	cfg := &config.FeishuSettings{ReplyInThread: true}
	ch := newTestFeishuChannel(t, srv.server.URL, cfg)
	// A newer root message in the same group must not redirect this reply.
	ch.lastInbound.Store("oc_chat", bus.InboundContext{ChatID: "oc_chat", ChatType: "group", MessageID: "om_newer"})

	_, err := ch.Send(context.Background(), bus.OutboundMessage{
		ChatID:  "oc_chat",
		Content: "hello",
		Context: bus.InboundContext{
			Channel:   "feishu",
			ChatID:    "oc_chat",
			ChatType:  "group",
			MessageID: "om_inbound",
			Raw:       map[string]string{"root_id": "om_root"},
		},
	})
	if err != nil {
		t.Fatalf("Send() error = %v", err)
	}

	if got := len(srv.creates()); got != 0 {
		t.Fatalf("create requests = %d, want 0", got)
	}
	replies := srv.replies()
	if len(replies) != 1 {
		t.Fatalf("reply requests = %d, want 1", len(replies))
	}
	if replies[0].path != "/open-apis/im/v1/messages/om_inbound/reply" {
		t.Fatalf("reply path = %q", replies[0].path)
	}
	if got := replies[0].body["reply_in_thread"]; got != true {
		t.Fatalf("reply_in_thread = %#v, want true", got)
	}
	if got := replies[0].body["msg_type"]; got != "interactive" {
		t.Fatalf("reply msg_type = %#v, want interactive", got)
	}
	content, _ := replies[0].body["content"].(string)
	if got := cardMarkdown(t, content); got != "hello" {
		t.Fatalf("reply card markdown = %q, want hello", got)
	}
}

func TestSendKeepsPrivateChatUntreaded(t *testing.T) {
	srv := newFeishuTestServer(t)
	cfg := &config.FeishuSettings{ReplyInThread: true}
	ch := newTestFeishuChannel(t, srv.server.URL, cfg)

	_, err := ch.Send(context.Background(), bus.OutboundMessage{
		ChatID:  "oc_private",
		Content: "hello",
		Context: bus.InboundContext{
			Channel:   "feishu",
			ChatID:    "oc_private",
			ChatType:  "direct",
			MessageID: "om_inbound",
		},
	})
	if err != nil {
		t.Fatalf("Send() error = %v", err)
	}

	if got := len(srv.replies()); got != 0 {
		t.Fatalf("reply requests = %d, want 0", got)
	}
	creates := srv.creates()
	if len(creates) != 1 {
		t.Fatalf("create requests = %d, want 1", len(creates))
	}
	if _, hasThread := creates[0].body["reply_in_thread"]; hasThread {
		t.Fatal("private chat create request must not carry reply_in_thread")
	}
}

func TestBeginStreamRejectsMessagesOnlyPushMode(t *testing.T) {
	cfg := &config.FeishuSettings{
		Streaming:    config.StreamingConfig{Enabled: true},
		StepPushMode: "messages",
	}
	ch := newTestFeishuChannel(t, "http://127.0.0.1", cfg)

	if _, err := ch.BeginStream(context.Background(), "oc_chat"); err == nil {
		t.Fatal("BeginStream() succeeded with step_push_mode=messages")
	}
}

func TestExtractContentExpandsMergeForward(t *testing.T) {
	raw := `{"message_list":[{"msg_type":"text","body":{"content":"{\"text\":\"forwarded hello\"}"},` +
		`"sender":{"id":"ou_a"},"create_time":"1700000000"}]}`

	got := extractContent(msgTypeMergeForward, raw)
	if !strings.Contains(got, "forwarded hello") {
		t.Fatalf("extractContent(merge_forward) = %q, want expanded text", got)
	}
	if !strings.HasPrefix(got, "[merged_forward]") {
		t.Fatalf("extractContent(merge_forward) missing boundary: %q", got)
	}
}

func TestCapabilitiesDeclaresFeishuFeatures(t *testing.T) {
	ch := newTestFeishuChannel(t, "http://127.0.0.1", nil)
	caps := ch.Capabilities()

	required := []channels.Capability{
		channels.CapabilityStreaming,
		channels.CapabilityMessageEdit,
		channels.CapabilityMedia,
		channels.CapabilityFile,
		channels.CapabilityImage,
		channels.CapabilityGroupHistory,
		channels.CapabilityVoice,
		channels.CapabilityCommands,
	}
	for _, capability := range required {
		if !caps[capability] {
			t.Fatalf("capability %q not declared", capability)
		}
	}
}

func TestMenuCommandDetection(t *testing.T) {
	tests := []struct {
		input string
		want  bool
	}{
		{"/menu", true},
		{"/m", true},
		{" /MENU ", true},
		{"/menu extra", true},
		{"menu", false},
		{"/more", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := isMenuCommand(tt.input); got != tt.want {
			t.Fatalf("isMenuCommand(%q) = %v, want %v", tt.input, got, tt.want)
		}
	}
}

func TestMenuCardListsCommands(t *testing.T) {
	raw, err := buildMenuCard("zh", "direct")
	if err != nil {
		t.Fatalf("buildMenuCard error = %v", err)
	}

	var card struct {
		Schema string `json:"schema"`
		Header struct {
			Title struct {
				Content string `json:"content"`
			} `json:"title"`
		} `json:"header"`
		Body struct {
			Elements []struct {
				Tag     string `json:"tag"`
				Content string `json:"content"`
				Text    struct {
					Content string `json:"content"`
				} `json:"text"`
				Behaviors []struct {
					Type  string `json:"type"`
					Value struct {
						Command string `json:"command"`
					} `json:"value"`
				} `json:"behaviors"`
			} `json:"elements"`
		} `json:"body"`
	}
	if err := json.Unmarshal([]byte(raw), &card); err != nil {
		t.Fatalf("unmarshal menu card: %v", err)
	}
	if card.Schema != "2.0" {
		t.Fatalf("menu card schema = %q, want 2.0", card.Schema)
	}
	if card.Header.Title.Content != "快捷菜单" {
		t.Fatalf("menu title = %q", card.Header.Title.Content)
	}

	var buttons []string
	for _, element := range card.Body.Elements {
		if element.Tag != "button" {
			continue
		}
		if len(element.Behaviors) != 1 || element.Behaviors[0].Type != "callback" {
			t.Fatalf("button %q has unexpected behaviors: %#v", element.Text.Content, element.Behaviors)
		}
		if element.Behaviors[0].Value.Command != element.Text.Content {
			t.Fatalf("button value = %q, want %q", element.Behaviors[0].Value.Command, element.Text.Content)
		}
		buttons = append(buttons, element.Text.Content)
	}
	if len(buttons) != len(feishuMenuCommands) {
		t.Fatalf("menu buttons = %d, want %d", len(buttons), len(feishuMenuCommands))
	}

	for _, chatType := range []string{"group", ""} {
		groupRaw, err := buildMenuCard("zh", chatType)
		if err != nil {
			t.Fatalf("buildMenuCard(%q) error = %v", chatType, err)
		}
		for _, forbidden := range []string{"/session", "/workspace", "/model"} {
			if strings.Contains(groupRaw, `"`+forbidden+`"`) {
				t.Fatalf("chatType %q menu card must filter %s: %s", chatType, forbidden, groupRaw)
			}
		}
		if !strings.Contains(groupRaw, `"/status"`) {
			t.Fatalf("chatType %q menu card missing /status: %s", chatType, groupRaw)
		}
		fallback := menuTextFallback("zh", chatType)
		for _, forbidden := range []string{"/session", "/workspace", "/model"} {
			if strings.Contains(fallback, forbidden) {
				t.Fatalf("chatType %q menu fallback must filter %s: %s", chatType, forbidden, fallback)
			}
		}
	}
}

func TestTryHandleMenuCommandSendsCard(t *testing.T) {
	srv := newFeishuTestServer(t)
	cfg := &config.FeishuSettings{CardMenu: true}
	ch := newTestFeishuChannel(t, srv.server.URL, cfg)

	if !ch.tryHandleMenuCommand(context.Background(), "oc_chat", "direct", "/m") {
		t.Fatal("tryHandleMenuCommand() = false, want true")
	}
	creates := srv.creates()
	if len(creates) != 1 {
		t.Fatalf("create requests = %d, want 1", len(creates))
	}
	if got := creates[0].body["msg_type"]; got != "interactive" {
		t.Fatalf("menu msg_type = %#v, want interactive", got)
	}
	content, _ := creates[0].body["content"].(string)
	if !strings.Contains(content, "快捷菜单") {
		t.Fatalf("menu card missing title: %s", content)
	}
}

func TestTryHandleMenuCommandDisabledDoesNothing(t *testing.T) {
	srv := newFeishuTestServer(t)
	ch := newTestFeishuChannel(t, srv.server.URL, &config.FeishuSettings{})

	if ch.tryHandleMenuCommand(context.Background(), "oc_chat", "direct", "/menu") {
		t.Fatal("tryHandleMenuCommand() = true with card_menu disabled")
	}
	if got := len(srv.creates()); got != 0 {
		t.Fatalf("create requests = %d, want 0", got)
	}
}

func TestTryHandleMenuCommandFallsBackToText(t *testing.T) {
	srv := newFeishuTestServer(t)
	srv.failCreate = true
	ch := newTestFeishuChannel(t, srv.server.URL, &config.FeishuSettings{CardMenu: true})

	if !ch.tryHandleMenuCommand(context.Background(), "oc_chat", "direct", "/menu") {
		t.Fatal("tryHandleMenuCommand() = false, want true")
	}
	creates := srv.creates()
	if len(creates) != 2 {
		t.Fatalf("create requests = %d, want 2 (card + text fallback)", len(creates))
	}
	if got := creates[1].body["msg_type"]; got != "text" {
		t.Fatalf("fallback msg_type = %#v, want text", got)
	}
	content, _ := creates[1].body["content"].(string)
	if !strings.Contains(content, "命令：") {
		t.Fatalf("fallback menu content = %s", content)
	}
}

func (s *feishuTestServer) cotCreates() []feishuTestRequest {
	return s.requestsMatching(http.MethodPost, func(path string) bool {
		return path == "/open-apis/im/v1/message_cot"
	})
}

func (s *feishuTestServer) cotWrites() []feishuTestRequest {
	return s.requestsMatching(http.MethodPut, func(path string) bool {
		return path == "/open-apis/im/v1/message_cot"
	})
}

func cotEventTypes(t *testing.T, requests []feishuTestRequest) []string {
	t.Helper()
	var out []string
	for _, req := range requests {
		events, _ := req.body["events"].([]any)
		for _, raw := range events {
			event, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if name, ok := event["event_type"].(string); ok {
				out = append(out, name)
			}
		}
	}
	return out
}

func cotEventDeltas(t *testing.T, requests []feishuTestRequest) []string {
	t.Helper()
	var out []string
	for _, req := range requests {
		events, _ := req.body["events"].([]any)
		for _, raw := range events {
			event, ok := raw.(map[string]any)
			if !ok || event["event_type"] != "TEXT_MESSAGE_CONTENT" {
				continue
			}
			content, _ := event["content"].(string)
			var payload struct {
				Delta string `json:"delta"`
			}
			if err := json.Unmarshal([]byte(content), &payload); err == nil {
				out = append(out, payload.Delta)
			}
		}
	}
	return out
}

func TestFeishuLiveCotStreaming(t *testing.T) {
	server := newFeishuTestServer(t)
	cfg := &config.FeishuSettings{
		Streaming:    config.StreamingConfig{Enabled: true, ThrottleSeconds: 1, MinGrowthChars: 1},
		StepPushMode: "live",
	}
	ch := newTestFeishuChannel(t, server.server.URL, cfg)

	streamer, err := ch.BeginStream(context.Background(), "oc_chat")
	if err != nil {
		t.Fatalf("BeginStream: %v", err)
	}
	if len(server.cotCreates()) != 0 {
		t.Fatal("live opened before a final answer")
	}
	if len(server.creates()) != 0 {
		t.Fatalf("card creates = %d, want 0 in live mode", len(server.creates()))
	}

	if err := streamer.Update(context.Background(), "hello"); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if err := streamer.Finalize(context.Background(), "hello world"); err != nil {
		t.Fatalf("Finalize: %v", err)
	}

	types := cotEventTypes(t, server.cotWrites())
	for _, want := range []string{
		"RUN_STARTED", "TEXT_MESSAGE_START", "TEXT_MESSAGE_CONTENT",
		"TEXT_MESSAGE_END", "RUN_FINISHED",
	} {
		found := false
		for _, got := range types {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing COT event %q in %v", want, types)
		}
	}
	deltas := strings.Join(cotEventDeltas(t, server.cotWrites()), "")
	if deltas != "hello world" {
		t.Fatalf("deltas = %q, want %q", deltas, "hello world")
	}
}

func TestFeishuLiveCotCreateRejectionUsesConfiguredFallback(t *testing.T) {
	for _, mode := range []string{"", "card", "messages"} {
		srv := newFeishuTestServer(t)
		srv.failCotCreate = true
		ch := newTestFeishuChannel(t, srv.server.URL, &config.FeishuSettings{
			Streaming: config.StreamingConfig{Enabled: true}, StepPushMode: "live", LiveFallback: mode,
		})
		stream, err := ch.BeginStream(t.Context(), "oc_chat")
		if err != nil {
			t.Fatal(err)
		}
		err = stream.Finalize(t.Context(), "answer")
		if len(srv.cotCreates()) != 1 {
			t.Fatalf("unexpected number of COT creation attempts: %d", len(srv.cotCreates()))
		}
		if mode == "messages" {
			if !errors.Is(err, bus.ErrStreamFallback) || len(srv.creates()) != 0 {
				t.Fatalf("expected ordinary fallback only, got %v, %v", err, srv.creates())
			}
		} else if err != nil || len(srv.creates()) != 1 {
			t.Fatalf("expected one card, got %v, %v", err, srv.creates())
		}
	}
}

func TestFeishuLiveCotWriteFailureDoesNotReplay(t *testing.T) {
	server := newFeishuTestServer(t)
	server.failCotWrite = true
	cfg := &config.FeishuSettings{
		Streaming:    config.StreamingConfig{Enabled: true, ThrottleSeconds: 1, MinGrowthChars: 1},
		StepPushMode: "live",
	}
	ch := newTestFeishuChannel(t, server.server.URL, cfg)

	streamer, err := ch.BeginStream(context.Background(), "oc_chat")
	if err != nil {
		t.Fatalf("BeginStream: %v", err)
	}
	if err := streamer.Update(t.Context(), "partial"); err != nil {
		t.Fatal(err)
	}
	err = streamer.Finalize(t.Context(), "final answer")
	if err == nil || errors.Is(err, bus.ErrStreamFallback) || len(server.creates()) != 0 {
		t.Fatalf("write failure replayed the answer: %v, %v", err, server.creates())
	}
}
