//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
)

type cardKitTestServer struct {
	mu       sync.Mutex
	requests []feishuTestRequest
	fail     func(*http.Request, map[string]any) string
	events   chan string
}

func newCardKitTestServer(t *testing.T) (*cardKitTestServer, string) {
	t.Helper()
	h := &cardKitTestServer{events: make(chan string, 100)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			_, _ = io.WriteString(w, `{"code":0,"tenant_access_token":"token","expire":7200}`)
			return
		}
		h.mu.Lock()
		h.requests = append(h.requests, feishuTestRequest{method: r.Method, path: r.URL.Path, body: body})
		fail := h.fail
		h.mu.Unlock()
		result := ""
		if fail != nil {
			result = fail(r, body)
		}
		if result == "bad gateway" {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":"bad gateway"}`)
		} else if result == "disconnect" {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		} else if result != "" {
			_, _ = io.WriteString(w, result)
		} else if r.URL.Path == "/open-apis/cardkit/v1/cards" {
			_, _ = io.WriteString(w, `{"code":0,"data":{"card_id":"card1"}}`)
		} else if strings.Contains(r.URL.Path, "/im/v1/messages") {
			_, _ = io.WriteString(w, `{"code":0,"data":{"message_id":"msg1"}}`)
		} else {
			_, _ = io.WriteString(w, `{"code":0,"data":{}}`)
		}
		select {
		case h.events <- r.URL.Path:
		default:
		}
	}))
	t.Cleanup(srv.Close)
	return h, srv.URL
}

func (h *cardKitTestServer) snapshot() []feishuTestRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]feishuTestRequest(nil), h.requests...)
}

func (h *cardKitTestServer) wait(t *testing.T, part string) {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		select {
		case path := <-h.events:
			if strings.Contains(path, part) {
				return
			}
		case <-timer.C:
			t.Fatalf("missing request %s", part)
		}
	}
}

func TestCardKitPublicProgressSlot(t *testing.T) {
	s := &cardKitStream{signal: make(chan struct{}, 1)}
	ctx := context.Background()
	for i := 1; i <= 7; i++ {
		s.Stage(ctx, bus.StreamStage{Round: i, Done: true, Progress: fmt.Sprintf("进度%d", i)})
	}
	if s.snapshot.progress != "进度7" || s.snapshot.rounds != 0 || s.snapshot.tools != 0 {
		t.Fatalf("progress changed execution counters: %+v", s.snapshot)
	}
	_ = s.Update(ctx, "temporary answer")
	if !s.TryDiscardRound() || s.snapshot.text != "" || s.snapshot.progress != "进度7" {
		t.Fatalf("discard contaminated progress or answer: %+v", s.snapshot)
	}
	s.Stage(ctx, bus.StreamStage{Tool: "read_file", ShowTools: true})
	s.Stage(ctx, bus.StreamStage{Tool: "read_file", ShowTools: true, Done: true})
	s.Stage(ctx, bus.StreamStage{Tool: "list_dir", ShowTools: true})
	s.Stage(ctx, bus.StreamStage{Tool: "list_dir", ShowTools: true, Done: true})
	if len(s.snapshot.steps) != 1 || s.snapshot.steps[0].count != 2 || s.snapshot.tools != 2 {
		t.Fatalf("adjacent tools not merged: %+v", s.snapshot)
	}
	s.snapshot.text, s.snapshot.final = "final answer", true
	card := encodeCardKit(s.snapshot, false)
	if !strings.Contains(card, "进度7") || strings.Contains(card, "进度6") ||
		strings.Contains(card, "temporary answer") || !strings.Contains(card, "final answer") ||
		!strings.Contains(card, "读取资料 × 2") {
		t.Fatalf("unexpected final card: %s", card)
	}
}

func TestCardKitSevenProgressUpdatesUseOneCard(t *testing.T) {
	h, url := newCardKitTestServer(t)
	s := newCardKitStream(newTestFeishuChannel(t, url, nil), "chat", feishuSendOptions{})
	ctx := context.Background()
	for i := 1; i <= 7; i++ {
		s.Stage(ctx, bus.StreamStage{Progress: fmt.Sprintf("阶段%d", i)})
	}
	if err := s.Finalize(ctx, "final answer"); err != nil {
		t.Fatal(err)
	}
	messages := 0
	var final string
	for _, req := range h.snapshot() {
		if strings.Contains(req.path, "/im/v1/messages") {
			messages++
		}
		if strings.Contains(req.path, "/cards/card1") && !strings.Contains(req.path, "settings") {
			data, _ := json.Marshal(req.body)
			final = string(data)
		}
	}
	if messages != 1 || !strings.Contains(final, "阶段7") || strings.Contains(final, "阶段6") ||
		!strings.Contains(final, "final answer") {
		t.Fatalf("messages=%d final=%s", messages, final)
	}
}

func TestProgressTextIsShortAndInert(t *testing.T) {
	text := progressText("  # 标题\n[终稿](https://example.com) <at id=all> @all\u202e " + strings.Repeat("长", 100))
	if strings.ContainsAny(text, "\n\r\u202e") || strings.Contains(text, "<at") ||
		strings.Contains(text, "[终稿](") || !strings.Contains(text, `\#`) ||
		!strings.HasSuffix(text, "…") {
		t.Fatalf("unsafe progress: %q", text)
	}
	if got := progressText(" \n\t "); got != "" {
		t.Fatalf("blank progress: %q", got)
	}
}

func TestCardKitLazinessAndFinal(t *testing.T) {
	h, url := newCardKitTestServer(t)
	s := newCardKitStream(newTestFeishuChannel(t, url, &config.FeishuSettings{}), "chat", feishuSendOptions{})
	ctx := context.Background()
	s.Stage(ctx, bus.StreamStage{Round: 1})
	if len(h.snapshot()) != 0 {
		t.Fatal("empty round created a card")
	}
	if err := s.Finalize(ctx, "最终正文"); err != nil {
		t.Fatal(err)
	}
	reqs := h.snapshot()
	if len(reqs) != 4 {
		t.Fatalf("requests=%v", reqs)
	}
	if !strings.Contains(reqs[2].path, "/cards/card1") || !strings.Contains(reqs[3].path, "settings") {
		t.Fatalf("unexpected protocol: %v", reqs)
	}
	raw, _ := json.Marshal(reqs[2].body)
	if !strings.Contains(string(raw), "最终正文") || strings.Contains(string(raw), "正在整理") {
		t.Fatalf("bad final card %s", raw)
	}
	if !s.Visible() {
		t.Fatal("final text must be visible")
	}
}

func TestCardKitRejectedAndUnknownDelivery(t *testing.T) {
	for _, tc := range []struct {
		name    string
		entity  bool
		unknown bool
	}{{"entity rejected", true, false}, {"message rejected", false, false}, {"message receipt missing", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			h, url := newCardKitTestServer(t)
			h.fail = func(r *http.Request, _ map[string]any) string {
				if tc.entity && r.URL.Path == "/open-apis/cardkit/v1/cards" {
					return `{"code":400,"msg":"no"}`
				}
				if !tc.entity && strings.Contains(r.URL.Path, "/im/v1/messages") {
					if tc.unknown {
						return `{"code":0,"data":{}}`
					}
					return `{"code":400,"msg":"no"}`
				}
				return ""
			}
			s := newCardKitStream(newTestFeishuChannel(t, url, nil), "chat", feishuSendOptions{})
			err := s.Finalize(context.Background(), "正文")
			if !errors.Is(err, bus.ErrStreamFallback) || s.Visible() {
				t.Fatalf("placeholder blocked answer: error=%v visible=%v", err, s.Visible())
			}
			if tc.unknown {
				assertPlaceholderClosed(t, h.snapshot())
			}
		})
	}
}

func TestCardKitEntityUnknownBeforeSendFallsBack(t *testing.T) {
	h, url := newCardKitTestServer(t)
	h.fail = func(r *http.Request, _ map[string]any) string {
		if r.URL.Path == "/open-apis/cardkit/v1/cards" {
			return "disconnect"
		}
		return ""
	}
	s := newCardKitStream(newTestFeishuChannel(t, url, nil), "chat", feishuSendOptions{})
	err := s.Finalize(context.Background(), "body")
	if !errors.Is(err, bus.ErrStreamFallback) || s.Visible() {
		t.Fatalf("error=%v visible=%v", err, s.Visible())
	}
	for _, r := range h.snapshot() {
		if strings.Contains(r.path, "/im/v1/messages") {
			t.Fatal("sent a message without an entity receipt")
		}
	}
}

func TestCardKitReopenAndMonotonicSequence(t *testing.T) {
	h, url := newCardKitTestServer(t)
	var once sync.Once
	h.fail = func(r *http.Request, _ map[string]any) string {
		if strings.Contains(r.URL.Path, "/elements/") {
			result := ""
			once.Do(func() { result = `{"code":200850,"msg":"expired"}` })
			return result
		}
		return ""
	}
	s := newCardKitStream(newTestFeishuChannel(t, url, nil), "chat", feishuSendOptions{})
	ctx := context.Background()
	_ = s.Update(ctx, "hello")
	h.wait(t, "/elements/")
	h.wait(t, "settings")
	h.wait(t, "/elements/")
	if err := s.Finalize(ctx, "hello world"); err != nil {
		t.Fatal(err)
	}
	last := float64(0)
	count := 0
	for _, r := range h.snapshot() {
		if v, ok := r.body["sequence"].(float64); ok {
			if v <= last {
				t.Fatalf("sequence %v after %v", v, last)
			}
			last = v
			count++
		}
	}
	if count < 5 {
		t.Fatalf("too few writes: %d", count)
	}
}

func TestCardKitProgressYieldsToAnswerAtBudget(t *testing.T) {
	p := cardKitSnapshot{final: true}
	p.progress = "正在核对资料"
	p.text = strings.Repeat("a", cardKitBudget-len(encodeCardKit(p, true)))
	first, rest := cardKitFit(p)
	data := encodeCardKit(first, false)
	if len(data) > cardKitBudget || strings.Contains(data, "collapsible_panel") || first.text != p.text ||
		len(rest) != 0 {
		t.Fatalf("answer should exactly fit without the panel: bytes=%d continuations=%d", len(data), len(rest))
	}
}

func TestCardKitLongTextAndStages(t *testing.T) {
	h, url := newCardKitTestServer(t)
	s := newCardKitStream(newTestFeishuChannel(t, url, nil), "chat", feishuSendOptions{})
	ctx := context.Background()
	for i := 1; i <= 15; i++ {
		s.Stage(ctx, bus.StreamStage{Round: i})
		s.Stage(ctx, bus.StreamStage{Round: i, Tool: "secret read /private", ShowTools: false})
		s.Stage(ctx, bus.StreamStage{Round: i, Tool: "secret read /private", ShowTools: false, Done: true})
		s.Stage(ctx, bus.StreamStage{Round: i, Done: true})
	}
	s.Stage(ctx, bus.StreamStage{Progress: "已完成资料核对"})
	text := strings.Repeat("长内容\n", 5000)
	if err := s.Finalize(ctx, text); err != nil {
		t.Fatal(err)
	}
	reqs := h.snapshot()
	var received strings.Builder
	for _, r := range reqs {
		raw, _ := json.Marshal(r.body)
		if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "/private") {
			t.Fatal("sensitive tool leaked")
		}
		if strings.Contains(r.path, "/cards/card1") && !strings.Contains(r.path, "settings") {
			var card struct {
				Card struct {
					Data string `json:"data"`
				} `json:"card"`
			}
			b, _ := json.Marshal(r.body)
			_ = json.Unmarshal(b, &card)
			if card.Card.Data != "" {
				if len(card.Card.Data) > cardKitBudget {
					t.Fatal("card exceeds budget")
				}
				var v struct {
					Body struct {
						Elements []struct {
							Content string `json:"content"`
						} `json:"elements"`
					} `json:"body"`
				}
				_ = json.Unmarshal([]byte(card.Card.Data), &v)
				for _, e := range v.Body.Elements {
					if strings.Contains(e.Content, "后续内容见下一条消息") {
						received.WriteString(strings.TrimSuffix(e.Content, "\n\n（后续内容见下一条消息）"))
					}
				}
			}
		}
		if strings.Contains(r.path, "/im/v1/messages") && r.body["msg_type"] == "text" {
			var v struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal([]byte(r.body["content"].(string)), &v)
			received.WriteString(v.Text)
		}
	}
	if received.String() != text {
		t.Fatalf("long answer lost or duplicated: got %d want %d", received.Len(), len(text))
	}
}

func TestCardKitFifteenRoundsPanel(t *testing.T) {
	h, url := newCardKitTestServer(t)
	s := newCardKitStream(newTestFeishuChannel(t, url, nil), "chat", feishuSendOptions{})
	ctx := context.Background()
	for i := 1; i <= 15; i++ {
		s.Stage(ctx, bus.StreamStage{Round: i})
		s.Stage(ctx, bus.StreamStage{Round: i, Tool: "read_file", ShowTools: true})
		s.Stage(ctx, bus.StreamStage{Round: i, Tool: "read_file", ShowTools: true, Done: true})
		s.Stage(ctx, bus.StreamStage{Round: i, Done: true})
	}
	if err := s.Finalize(ctx, "done"); err != nil {
		t.Fatal(err)
	}
	reqs := h.snapshot()
	raw, _ := json.Marshal(reqs[len(reqs)-2].body)
	card := string(raw)
	if !strings.Contains(card, "15 轮推理") || !strings.Contains(card, "15 次工具") || !strings.Contains(card, "读取资料 × 15") ||
		strings.Contains(card, "read_file") {
		t.Fatalf("invalid panel: %s", card)
	}
	if !strings.Contains(card, `\"expanded\":false`) {
		t.Fatalf("panel did not collapse: %s", card)
	}
}

func TestCardKitContinuationFailureDoesNotReplay(t *testing.T) {
	h, url := newCardKitTestServer(t)
	h.fail = func(r *http.Request, body map[string]any) string {
		if body["msg_type"] == "text" {
			return "disconnect"
		}
		return ""
	}
	s := newCardKitStream(newTestFeishuChannel(t, url, nil), "chat", feishuSendOptions{})
	ctx := context.Background()
	err := s.Finalize(ctx, strings.Repeat("长内容", 10000))
	if err == nil || errors.Is(err, bus.ErrStreamFallback) {
		t.Fatalf("error=%v", err)
	}
	count := len(h.snapshot())
	if s.Finalize(ctx, "again") == nil || len(h.snapshot()) != count {
		t.Fatal("replayed failed continuation")
	}
}

func TestCardKitFinalRejectionAndUnknown(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		fallback       bool
	}{
		{"rejected", `{"code":300305,"msg":"bad card"}`, true},
		{"unknown", "disconnect", false},
		{"missing code", `{}`, false},
		{"null code", `{"code":null}`, false},
		{"gateway error", "bad gateway", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, url := newCardKitTestServer(t)
			h.fail = func(r *http.Request, _ map[string]any) string {
				if r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/cards/card1") {
					return tc.response
				}
				return ""
			}
			s := newCardKitStream(newTestFeishuChannel(t, url, nil), "chat", feishuSendOptions{})
			err := s.Finalize(t.Context(), strings.Repeat("body", 7000))
			if err == nil || errors.Is(err, bus.ErrStreamFallback) != tc.fallback {
				t.Fatalf("error=%v", err)
			}
			if s.Visible() == tc.fallback {
				t.Fatalf("visible=%v", s.Visible())
			}
			if tc.fallback {
				assertPlaceholderClosed(t, h.snapshot())
			} else if requests := h.snapshot(); len(requests) != 4 || !strings.HasSuffix(requests[3].path, "/settings") {
				t.Fatalf("uncertain answer was replayed or continued: %d requests", len(requests))
			}
		})
	}
}

func TestCardKitMergesWhileWriting(t *testing.T) {
	h, url := newCardKitTestServer(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	h.fail = func(r *http.Request, _ map[string]any) string {
		if strings.Contains(r.URL.Path, "/elements/") {
			once.Do(func() { close(entered); <-release })
		}
		return ""
	}
	s := newCardKitStream(newTestFeishuChannel(t, url, nil), "chat", feishuSendOptions{})
	ctx := context.Background()
	_ = s.Update(ctx, "first")
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("content write did not start")
	}
	if !s.Visible() || s.TryDiscardRound() {
		t.Error("in-flight content must block retry")
	}
	_ = s.Update(ctx, "second")
	_ = s.Update(ctx, "last")
	go func() { <-s.(*cardKitStream).stop; close(release) }()
	if err := s.Finalize(ctx, "authoritative"); err != nil {
		t.Fatal(err)
	}
	reqs := h.snapshot()
	var contents []string
	for _, r := range reqs {
		if strings.Contains(r.path, "/elements/") {
			contents = append(contents, r.body["content"].(string))
		}
	}
	if len(contents) != 1 || contents[0] != "first" {
		t.Fatalf("queued writes were not superseded: %v", contents)
	}
	raw, _ := json.Marshal(reqs[len(reqs)-2].body)
	if !strings.Contains(string(raw), "authoritative") {
		t.Fatalf("final snapshot missing: %s", raw)
	}
}

func TestCardKitCloseFailureDoesNotReplayConfirmedText(t *testing.T) {
	h, url := newCardKitTestServer(t)
	h.fail = func(r *http.Request, _ map[string]any) string {
		if strings.HasSuffix(r.URL.Path, "/settings") {
			return "disconnect"
		}
		return ""
	}
	s := newCardKitStream(newTestFeishuChannel(t, url, nil), "chat", feishuSendOptions{})
	for range 2 {
		if err := s.Finalize(t.Context(), "confirmed"); err != nil || !s.Visible() {
			t.Fatalf("confirmed answer lost after close: %v", err)
		}
	}
	if requests := h.snapshot(); len(requests) != 4 || !strings.HasSuffix(requests[3].path, "/settings") {
		t.Fatalf("unexpected replay: %v", requests)
	}
}

func TestCardKitStopIdempotent(t *testing.T) {
	h, url := newCardKitTestServer(t)
	s := newCardKitStream(newTestFeishuChannel(t, url, nil), "chat", feishuSendOptions{})
	ctx := context.Background()
	if err := s.CloseTurn(ctx, "stopped"); err != nil {
		t.Fatal(err)
	}
	count := len(h.snapshot())
	s.Cancel(ctx)
	if len(h.snapshot()) != count {
		t.Fatal("cancel repeated delivery")
	}
	reqs := h.snapshot()
	raw, _ := json.Marshal(reqs[len(reqs)-2].body)
	if !strings.Contains(string(raw), "已停止") {
		t.Fatal("missing stop notice")
	}
}
