package onebot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/media"
)

func TestConnect_DoesNotMutateDefaultDialer(t *testing.T) {
	orig := websocket.DefaultDialer.HandshakeTimeout
	t.Cleanup(func() {
		websocket.DefaultDialer.HandshakeTimeout = orig
	})

	ch := &OneBotChannel{
		config: &config.OneBotSettings{
			WSUrl: "ws://127.0.0.1:1/nonexistent",
		},
	}
	_ = ch.connect()

	if got := websocket.DefaultDialer.HandshakeTimeout; got != orig {
		t.Fatalf(
			"websocket.DefaultDialer.HandshakeTimeout mutated: got %v, want %v (expected != %v)",
			got,
			orig,
			10*time.Second,
		)
	}
}

func TestParseMessageSegments_BlocksLoopbackInboundMediaURL(t *testing.T) {
	ch := &OneBotChannel{}
	store := media.NewFileMediaStore()

	raw := json.RawMessage(`[
		{"type":"text","data":{"text":"see attachment"}},
		{"type":"image","data":{"url":"http://127.0.0.1:8080/evil.png","file":"evil.png"}}
	]`)

	result := ch.parseMessageSegments(raw, 0, store, "onebot:test:msg1")

	if got := result.Text; got != "see attachment" {
		t.Fatalf("Text = %q, want %q", got, "see attachment")
	}
	if len(result.Media) != 0 {
		t.Fatalf("Media count = %d, want 0", len(result.Media))
	}
}

func TestParseMessageSegments_BlocksInboundMediaRedirectToLoopback(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("secret"))
	}))
	defer target.Close()

	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got, want := r.URL.String(), "http://example.com/evil.png"; got != want {
			t.Fatalf("proxy request URL = %q, want %q", got, want)
		}
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer proxy.Close()

	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("http_proxy", proxy.URL)
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("all_proxy", "")
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")

	ch := &OneBotChannel{}
	store := media.NewFileMediaStore()

	raw := json.RawMessage(`[
		{"type":"text","data":{"text":"see attachment"}},
		{"type":"image","data":{"url":"http://example.com/evil.png","file":"evil.png"}}
	]`)

	result := ch.parseMessageSegments(raw, 0, store, "onebot:test:msg-redirect")

	if got := result.Text; got != "see attachment" {
		t.Fatalf("Text = %q, want %q", got, "see attachment")
	}
	if len(result.Media) != 0 {
		t.Fatalf("Media count = %d, want 0", len(result.Media))
	}
}

func TestParseMessageSegments_StoresDownloadedMediaRef(t *testing.T) {
	tmpDir := t.TempDir()
	localPath := filepath.Join(tmpDir, "image.png")
	if err := os.WriteFile(localPath, []byte("fake-image"), 0o600); err != nil {
		t.Fatalf("os.WriteFile() error = %v", err)
	}

	ch := &OneBotChannel{
		downloadFn: func(urlStr, filename string) string {
			if urlStr != "https://cdn.example.com/image.png" {
				t.Fatalf("download url = %q, want %q", urlStr, "https://cdn.example.com/image.png")
			}
			if filename != "image.png" {
				t.Fatalf("download filename = %q, want %q", filename, "image.png")
			}
			return localPath
		},
	}
	store := media.NewFileMediaStore()

	raw := json.RawMessage(`[
		{"type":"text","data":{"text":"see attachment"}},
		{"type":"image","data":{"url":"https://cdn.example.com/image.png","file":"image.png"}}
	]`)

	result := ch.parseMessageSegments(raw, 0, store, "onebot:test:msg2")

	if got := result.Text; got != "see attachment[image]" {
		t.Fatalf("Text = %q, want %q", got, "see attachment[image]")
	}
	if len(result.Media) != 1 {
		t.Fatalf("Media count = %d, want 1", len(result.Media))
	}
	if !strings.HasPrefix(result.Media[0], "media://") {
		t.Fatalf("media ref = %q, want media:// prefix", result.Media[0])
	}

	resolvedPath, meta, err := store.ResolveWithMeta(result.Media[0])
	if err != nil {
		t.Fatalf("ResolveWithMeta() error = %v", err)
	}
	if resolvedPath != localPath {
		t.Fatalf("resolved path = %q, want %q", resolvedPath, localPath)
	}
	if meta.Source != "onebot" {
		t.Fatalf("meta.Source = %q, want %q", meta.Source, "onebot")
	}
	if meta.Filename != "image.png" {
		t.Fatalf("meta.Filename = %q, want %q", meta.Filename, "image.png")
	}
}

func TestParseMessageSegments_StringCQReply(t *testing.T) {
	ch := &OneBotChannel{}

	cases := []struct {
		name      string
		raw       string
		selfID    int64
		wantText  string
		wantReply string
		wantAt    bool
	}{
		{
			name:      "reply with at and text",
			raw:       `"[CQ:reply,id=98765] [CQ:at,qq=100] hello"`,
			selfID:    100,
			wantText:  "hello",
			wantReply: "98765",
			wantAt:    true,
		},
		{
			name:      "pure reply only",
			raw:       `"[CQ:reply,id=-42]"`,
			selfID:    100,
			wantText:  "",
			wantReply: "-42",
			wantAt:    false,
		},
		{
			name:      "reply with extra cq params",
			raw:       `"[CQ:reply,qq=1,id=abc123]hi"`,
			selfID:    100,
			wantText:  "hi",
			wantReply: "abc123",
			wantAt:    false,
		},
		{
			name:      "unclosed cq tag preserved",
			raw:       `"[CQ:reply,id=123"`,
			selfID:    100,
			wantText:  "[CQ:reply,id=123",
			wantReply: "",
			wantAt:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ch.parseMessageSegments(json.RawMessage(tc.raw), tc.selfID, nil, "onebot:test:cq")
			if got.Text != tc.wantText {
				t.Fatalf("Text = %q, want %q", got.Text, tc.wantText)
			}
			if got.ReplyTo != tc.wantReply {
				t.Fatalf("ReplyTo = %q, want %q", got.ReplyTo, tc.wantReply)
			}
			if got.IsBotMentioned != tc.wantAt {
				t.Fatalf("IsBotMentioned = %v, want %v", got.IsBotMentioned, tc.wantAt)
			}
		})
	}
}

func startMockOneBotServer(
	t *testing.T,
	onAPI func(writeJSON func(any) error, req map[string]any),
) (wsURL string, sendEvent func(any) error) {
	t.Helper()
	upgrader := websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool { return true },
	}
	var writeMu sync.Mutex
	ready := make(chan *websocket.Conn, 1)
	var activeConn *websocket.Conn
	var connMu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		connMu.Lock()
		activeConn = conn
		connMu.Unlock()
		select {
		case ready <- conn:
		default:
		}

		writeJSON := func(v any) error {
			writeMu.Lock()
			defer writeMu.Unlock()
			return conn.WriteJSON(v)
		}

		defer func() {
			_ = conn.Close()
		}()
		for {
			_, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req map[string]any
			if err := json.Unmarshal(msg, &req); err != nil {
				continue
			}
			if req["action"] == "get_login_info" {
				_ = writeJSON(map[string]any{
					"status":  "ok",
					"retcode": 0,
					"data": map[string]any{
						"user_id":  100,
						"nickname": "PicoBot",
					},
					"echo": req["echo"],
				})
				continue
			}
			if onAPI != nil {
				onAPI(writeJSON, req)
			}
		}
	}))

	t.Cleanup(func() {
		connMu.Lock()
		c := activeConn
		connMu.Unlock()
		if c != nil {
			_ = c.Close()
		}
		srv.Close()
	})

	wsURL = "ws" + strings.TrimPrefix(srv.URL, "http")
	sendEvent = func(v any) error {
		var conn *websocket.Conn
		select {
		case conn = <-ready:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for OneBot client connection")
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		return conn.WriteJSON(v)
	}
	return wsURL, sendEvent
}

func startTestOneBotChannel(
	t *testing.T,
	wsURL string,
	downloadFn func(urlStr, filename string) string,
) (*OneBotChannel, *bus.MessageBus) {
	t.Helper()
	messageBus := bus.NewMessageBus()
	t.Cleanup(messageBus.Close)

	bc := &config.Channel{
		Type:    config.ChannelOneBot,
		Enabled: true,
	}
	cfg := &config.OneBotSettings{
		WSUrl:             wsURL,
		ReconnectInterval: 0,
	}
	ch, err := NewOneBotChannel(bc, cfg, messageBus)
	if err != nil {
		t.Fatalf("NewOneBotChannel: %v", err)
	}
	ch.downloadFn = downloadFn
	ch.SetMediaStore(media.NewFileMediaStore())

	ctx, cancel := context.WithCancel(context.Background())
	if err := ch.Start(ctx); err != nil {
		cancel()
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer stopCancel()
		_ = ch.Stop(stopCtx)
		cancel()
	})
	return ch, messageBus
}

func waitOneBotInbound(t *testing.T, b *bus.MessageBus, timeout time.Duration) bus.InboundMessage {
	t.Helper()
	select {
	case msg := <-b.InboundChan():
		return msg
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for OneBot inbound message after %v", timeout)
		return bus.InboundMessage{}
	}
}

func TestOneBotReplyReference_E2ETextAndImage(t *testing.T) {
	tmpDir := t.TempDir()
	imgPath := filepath.Join(tmpDir, "quoted.png")
	if err := os.WriteFile(imgPath, []byte("quoted-image-bytes"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	wsURL, sendEvent := startMockOneBotServer(t, func(writeJSON func(any) error, req map[string]any) {
		if req["action"] != "get_msg" {
			return
		}
		params, _ := req["params"].(map[string]any)
		if params["message_id"] != float64(555) {
			t.Errorf("get_msg message_id = %#v, want 555", params["message_id"])
		}
		_ = writeJSON(map[string]any{
			"status":  "ok",
			"retcode": 0,
			"echo":    req["echo"],
			"data": map[string]any{
				"message_id":   555,
				"message_type": "group",
				"group_id":     9001,
				"user_id":      2002,
				"sender": map[string]any{
					"user_id":  2002,
					"nickname": "Alice",
					"card":     "AliceCard",
				},
				"message": []map[string]any{
					{"type": "text", "data": map[string]any{"text": "check this chart"}},
					{
						"type": "image",
						"data": map[string]any{"url": "https://cdn.example.com/quoted.png", "file": "quoted.png"},
					},
					{"type": "file", "data": map[string]any{"name": "report.pdf"}},
					{"type": "record", "data": map[string]any{"file": "voice.amr"}},
					{"type": "video", "data": map[string]any{"file": "clip.mp4"}},
				},
			},
		})
	})

	var downloadCalls int
	ch, b := startTestOneBotChannel(t, wsURL, func(urlStr, filename string) string {
		downloadCalls++
		return imgPath
	})

	if err := sendEvent(map[string]any{
		"post_type":    "message",
		"message_type": "group",
		"group_id":     9001,
		"user_id":      3003,
		"self_id":      100,
		"message_id":   777,
		"raw_message":  "[CQ:reply,id=555] [CQ:at,qq=100]",
		"message":      "[CQ:reply,id=555] [CQ:at,qq=100]",
		"sender":       map[string]any{"user_id": 3003, "nickname": "Bob"},
	}); err != nil {
		t.Fatalf("sendEvent: %v", err)
	}

	msg := waitOneBotInbound(t, b, 3*time.Second)
	if msg.Context.ReplyToMessageID != "555" {
		t.Fatalf("ReplyToMessageID = %q, want %q", msg.Context.ReplyToMessageID, "555")
	}
	ref := msg.Context.ReplyReference
	if ref == nil {
		t.Fatal("ReplyReference is nil")
	}
	if ref.UnavailableReason != "" {
		t.Fatalf("UnavailableReason = %q, want empty", ref.UnavailableReason)
	}
	if ref.AuthorName != "AliceCard" || ref.AuthorID != "2002" {
		t.Fatalf("author = (%q, %q), want (%q, %q)", ref.AuthorID, ref.AuthorName, "2002", "AliceCard")
	}
	if ref.Content != "check this chart" {
		t.Fatalf("Content = %q, want %q", ref.Content, "check this chart")
	}
	if len(ref.Images) != 1 || !strings.HasPrefix(ref.Images[0], "media://") {
		t.Fatalf("Images = %+v, want 1 media:// ref", ref.Images)
	}
	if downloadCalls != 1 {
		t.Fatalf("downloadCalls = %d, want 1 (only image downloaded)", downloadCalls)
	}
	resolved, err := ch.GetMediaStore().Resolve(ref.Images[0])
	if err != nil || resolved != imgPath {
		t.Fatalf("Resolve(%q) = (%q, %v), want (%q, nil)", ref.Images[0], resolved, err, imgPath)
	}
	if len(ref.Attachments) != 3 {
		t.Fatalf("Attachments = %+v, want 3 summaries", ref.Attachments)
	}
	if ref.Attachments[0].Kind != "file" || ref.Attachments[0].Name != "report.pdf" {
		t.Fatalf("Attachments[0] = %+v", ref.Attachments[0])
	}
	if ref.Attachments[1].Kind != "audio" || ref.Attachments[2].Kind != "video" {
		t.Fatalf("Attachments[1:] = %+v", ref.Attachments[1:])
	}
}

func TestOneBotReplyReference_CrossSessionDropped(t *testing.T) {
	wsURL, sendEvent := startMockOneBotServer(t, func(writeJSON func(any) error, req map[string]any) {
		if req["action"] != "get_msg" {
			return
		}
		_ = writeJSON(map[string]any{
			"status":  "ok",
			"retcode": 0,
			"echo":    req["echo"],
			"data": map[string]any{
				"message_id":   888,
				"message_type": "group",
				"group_id":     9999,
				"user_id":      2002,
				"sender":       map[string]any{"user_id": 2002, "nickname": "SecretUser"},
				"message":      "secret from another group",
			},
		})
	})

	_, b := startTestOneBotChannel(t, wsURL, nil)
	if err := sendEvent(map[string]any{
		"post_type":    "message",
		"message_type": "group",
		"group_id":     9001,
		"user_id":      3003,
		"self_id":      100,
		"message_id":   778,
		"raw_message":  "[CQ:reply,id=888] [CQ:at,qq=100] what is this?",
		"message":      "[CQ:reply,id=888] [CQ:at,qq=100] what is this?",
		"sender":       map[string]any{"user_id": 3003, "nickname": "Bob"},
	}); err != nil {
		t.Fatalf("sendEvent: %v", err)
	}

	msg := waitOneBotInbound(t, b, 3*time.Second)
	if msg.Context.ReplyReference == nil {
		t.Fatal("ReplyReference is nil")
	}
	if msg.Context.ReplyReference.UnavailableReason != "not-found" {
		t.Fatalf("UnavailableReason = %q, want not-found", msg.Context.ReplyReference.UnavailableReason)
	}
	if msg.Context.ReplyReference.Content != "" {
		t.Fatalf("cross-session content leaked: %q", msg.Context.ReplyReference.Content)
	}
}

func TestOneBotReplyReference_TimeoutDegrades(t *testing.T) {
	wsURL, sendEvent := startMockOneBotServer(t, func(writeJSON func(any) error, req map[string]any) {
		// Intentionally drop get_msg response to verify 5s timeout degradation without deadlock.
	})

	_, b := startTestOneBotChannel(t, wsURL, nil)
	if err := sendEvent(map[string]any{
		"post_type":    "message",
		"message_type": "private",
		"user_id":      3003,
		"self_id":      100,
		"message_id":   779,
		"raw_message":  "[CQ:reply,id=999] hello",
		"message":      "[CQ:reply,id=999] hello",
		"sender":       map[string]any{"user_id": 3003, "nickname": "Bob"},
	}); err != nil {
		t.Fatalf("sendEvent: %v", err)
	}

	msg := waitOneBotInbound(t, b, 8*time.Second)
	if msg.Content != "hello" {
		t.Fatalf("Content = %q, want %q", msg.Content, "hello")
	}
	if msg.Context.ReplyReference == nil || msg.Context.ReplyReference.UnavailableReason != "not-found" {
		t.Fatalf("ReplyReference = %+v, want unavailable_reason=not-found", msg.Context.ReplyReference)
	}
}

func TestMatchesOneBotConversation(t *testing.T) {
	cases := []struct {
		name      string
		data      oneBotGetMsgData
		msgType   string
		groupID   int64
		userID    int64
		selfID    int64
		wantMatch bool
	}{
		{
			name: "group matches",
			data: oneBotGetMsgData{
				MessageType: "group",
				GroupID:     json.RawMessage(`9001`),
				UserID:      json.RawMessage(`2002`),
			},
			msgType:   "group",
			groupID:   9001,
			userID:    3003,
			selfID:    100,
			wantMatch: true,
		},
		{
			name: "group mismatch dropped",
			data: oneBotGetMsgData{
				MessageType: "group",
				GroupID:     json.RawMessage(`9999`),
			},
			msgType:   "group",
			groupID:   9001,
			userID:    3003,
			selfID:    100,
			wantMatch: false,
		},
		{
			name: "private peer message matches",
			data: oneBotGetMsgData{
				MessageType: "private",
				UserID:      json.RawMessage(`3003`),
			},
			msgType:   "private",
			userID:    3003,
			selfID:    100,
			wantMatch: true,
		},
		{
			name: "private bot own message matches",
			data: oneBotGetMsgData{
				MessageType: "private",
				UserID:      json.RawMessage(`100`),
			},
			msgType:   "private",
			userID:    3003,
			selfID:    100,
			wantMatch: true,
		},
		{
			name: "private third party dropped",
			data: oneBotGetMsgData{
				MessageType: "private",
				UserID:      json.RawMessage(`4004`),
			},
			msgType:   "private",
			userID:    3003,
			selfID:    100,
			wantMatch: false,
		},
		{
			name: "private referencing group dropped",
			data: oneBotGetMsgData{
				MessageType: "group",
				GroupID:     json.RawMessage(`9001`),
				UserID:      json.RawMessage(`3003`),
			},
			msgType:   "private",
			userID:    3003,
			selfID:    100,
			wantMatch: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := matchesOneBotConversation(
				tc.data,
				tc.msgType,
				tc.groupID,
				tc.userID,
				tc.selfID,
			); got != tc.wantMatch {
				t.Fatalf("matchesOneBotConversation() = %v, want %v", got, tc.wantMatch)
			}
		})
	}
}
