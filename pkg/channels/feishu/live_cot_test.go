//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
)

func liveEvents(t *testing.T, requests []feishuTestRequest) ([]string, []string) {
	t.Helper()
	var kinds, contents []string
	for _, request := range requests {
		if request.method != http.MethodPut || request.path != feishuCotAPIPath {
			continue
		}
		events, ok := request.body["events"].([]any)
		if !ok {
			t.Fatalf("invalid events: %#v", request.body)
		}
		for _, value := range events {
			event, ok := value.(map[string]any)
			if !ok {
				t.Fatalf("invalid event: %#v", value)
			}
			kind, _ := event["event_type"].(string)
			content, _ := event["content"].(string)
			kinds = append(kinds, kind)
			contents = append(contents, content)
		}
	}
	return kinds, contents
}

func TestLiveCotDefersProvisionalTextAndReusesTurn(t *testing.T) {
	srv := newFeishuTestServer(t)
	stream := newLiveCotStreamer(newTestFeishuChannel(t, srv.server.URL, nil), "oc_chat")
	ctx := context.Background()
	_ = stream.Update(ctx, "private candidate")
	stream.Stage(ctx, bus.StreamStage{Round: 1, Tool: "sensitive-tool --secret", ShowTools: true})
	stream.Stage(ctx, bus.StreamStage{Round: 1, Done: true})
	_ = stream.Update(ctx, "another candidate")
	if stream.Visible() || len(srv.snapshot()) != 0 {
		t.Fatal("provisional output created or exposed a message")
	}
	if err := stream.Finalize(ctx, "guarded final"); err != nil {
		t.Fatal(err)
	}
	if !stream.Visible() {
		t.Fatal("confirmed final text is not visible")
	}
	var creates int
	for _, req := range srv.snapshot() {
		if req.method == http.MethodPost && req.path == feishuCotAPIPath {
			creates++
		}
	}
	if creates != 1 {
		t.Fatalf("COT creates = %d, want 1", creates)
	}
	kinds, contents := liveEvents(t, srv.snapshot())
	want := []string{"RUN_STARTED", "TEXT_MESSAGE_START", "TEXT_MESSAGE_CONTENT", "TEXT_MESSAGE_END", "RUN_FINISHED"}
	if !reflect.DeepEqual(kinds, want) {
		t.Fatalf("events = %v, want %v", kinds, want)
	}
	joined := strings.Join(contents, " ")
	if !strings.Contains(joined, "guarded final") || strings.Contains(joined, "candidate") ||
		strings.Contains(joined, "sensitive-tool") {
		t.Fatalf("unexpected event contents: %s", joined)
	}
}

func TestLiveCotCancelAfterCreateAndStart(t *testing.T) {
	for _, started := range []bool{false, true} {
		t.Run(map[bool]string{false: "created", true: "started"}[started], func(t *testing.T) {
			srv := newFeishuTestServer(t)
			ch := newTestFeishuChannel(t, srv.server.URL, nil)
			ctx := context.Background()
			handle, err := ch.createCot(ctx, "oc_chat")
			if err != nil {
				t.Fatal(err)
			}
			s := newLiveCotStreamer(ch, "oc_chat").(*liveCotStreamer)
			s.handle = handle
			if started {
				if err := s.start(ctx); err != nil {
					t.Fatal(err)
				}
			}
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			s.Cancel(canceled)
			s.Cancel(ctx)
			if err := s.CloseTurn(ctx, "stopped"); err != nil {
				t.Fatal(err)
			}
			kinds, _ := liveEvents(t, srv.snapshot())
			if want := []string{"RUN_STARTED", "RUN_ERROR"}; !reflect.DeepEqual(kinds, want) {
				t.Fatalf("events = %v, want %v", kinds, want)
			}
		})
	}
}

func TestLiveCotCancelClosesOpenText(t *testing.T) {
	srv := newFeishuTestServer(t)
	ch := newTestFeishuChannel(t, srv.server.URL, nil)
	ctx := context.Background()
	handle, err := ch.createCot(ctx, "oc_chat")
	if err != nil {
		t.Fatal(err)
	}
	s := newLiveCotStreamer(ch, "oc_chat").(*liveCotStreamer)
	s.handle = handle
	if err := s.start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.write(
		ctx,
		"TEXT_MESSAGE_START",
		map[string]any{"messageId": "text-1", "role": "assistant"},
	); err != nil {
		t.Fatal(err)
	}
	s.textOpen = true
	s.Cancel(ctx)
	s.Cancel(ctx)
	kinds, _ := liveEvents(t, srv.snapshot())
	want := []string{"RUN_STARTED", "TEXT_MESSAGE_START", "TEXT_MESSAGE_END", "RUN_ERROR"}
	if !reflect.DeepEqual(kinds, want) {
		t.Fatalf("events = %v, want %v", kinds, want)
	}
}

func TestLiveCotCancelBeforeCreate(t *testing.T) {
	srv := newFeishuTestServer(t)
	s := newLiveCotStreamer(newTestFeishuChannel(t, srv.server.URL, nil), "oc_chat")
	_ = s.Update(context.Background(), "candidate")
	s.Cancel(context.Background())
	if s.Visible() || len(srv.snapshot()) != 0 {
		t.Fatal("cancel created or exposed a message")
	}
}

func TestLiveCotCreateRejectionAllowsFallback(t *testing.T) {
	srv := newFeishuTestServer(t)
	srv.failCotCreate = true
	stream := newLiveCotStreamer(newTestFeishuChannel(t, srv.server.URL, nil), "oc_chat")
	err := stream.Finalize(context.Background(), "answer")
	if !errors.Is(err, bus.ErrStreamFallback) || stream.Visible() {
		t.Fatalf("error = %v, visible = %v", err, stream.Visible())
	}
	if kinds, _ := liveEvents(t, srv.snapshot()); len(kinds) != 0 {
		t.Fatalf("events = %v", kinds)
	}
}

func TestLiveCotWriteFailureAttemptsTermination(t *testing.T) {
	srv := newFeishuTestServer(t)
	srv.failCotWrite = true
	stream := newLiveCotStreamer(newTestFeishuChannel(t, srv.server.URL, nil), "oc_chat")
	err := stream.Finalize(context.Background(), "answer")
	if err == nil || errors.Is(err, bus.ErrStreamFallback) || !stream.Visible() {
		t.Fatalf("error = %v, visible = %v", err, stream.Visible())
	}
	stream.Cancel(context.Background())
	kinds, _ := liveEvents(t, srv.snapshot())
	if want := []string{"RUN_STARTED", "RUN_ERROR"}; !reflect.DeepEqual(kinds, want) {
		t.Fatalf("events = %v, want %v", kinds, want)
	}
	if len(srv.creates()) != 0 {
		t.Fatal("unexpected ordinary message fallback")
	}
}

func TestLiveCotUnknownCreateCannotFallback(t *testing.T) {
	var cotCreates atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			_, _ = io.WriteString(w, `{"code":0,"tenant_access_token":"t-test","expire":7200}`)
			return
		}
		if r.URL.Path == feishuCotAPIPath && r.Method == http.MethodPost {
			cotCreates.Add(1)
			_, _ = io.WriteString(w, `{"code":0,"data":{}}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	stream := newLiveCotStreamer(newTestFeishuChannel(t, server.URL, nil), "oc_chat")
	err := stream.Finalize(context.Background(), "answer")
	if err == nil || errors.Is(err, bus.ErrStreamFallback) || !stream.Visible() {
		t.Fatalf("error = %v, visible = %v", err, stream.Visible())
	}
	_ = stream.Finalize(context.Background(), "answer")
	stream.Cancel(context.Background())
	if got := cotCreates.Load(); got != 1 {
		t.Fatalf("create attempts = %d", got)
	}
}

func TestLiveCotFailedTextWriteClosesSegment(t *testing.T) {
	var mu sync.Mutex
	var requests []feishuTestRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			_, _ = io.WriteString(w, `{"code":0,"tenant_access_token":"t-test","expire":7200}`)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == feishuCotAPIPath {
			_, _ = io.WriteString(w, `{"code":0,"data":{"cot_id":"cot_1","message_id":"om_cot"}}`)
			return
		}
		if r.Method == http.MethodPut && r.URL.Path == feishuCotAPIPath {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			requests = append(requests, feishuTestRequest{method: r.Method, path: r.URL.Path, body: body})
			mu.Unlock()
			events, _ := body["events"].([]any)
			var kind string
			if len(events) != 0 {
				event, _ := events[0].(map[string]any)
				kind, _ = event["event_type"].(string)
			}
			if kind == "TEXT_MESSAGE_CONTENT" {
				_, _ = io.WriteString(w, `{"code":999,"msg":"failed"}`)
				return
			}
			_, _ = io.WriteString(w, `{"code":0}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	stream := newLiveCotStreamer(newTestFeishuChannel(t, server.URL, nil), "oc_chat")
	err := stream.Finalize(context.Background(), "answer")
	if err == nil || errors.Is(err, bus.ErrStreamFallback) || !stream.Visible() {
		t.Fatalf("error = %v, visible = %v", err, stream.Visible())
	}
	mu.Lock()
	defer mu.Unlock()
	kinds, _ := liveEvents(t, requests)
	want := []string{"RUN_STARTED", "TEXT_MESSAGE_START", "TEXT_MESSAGE_CONTENT", "TEXT_MESSAGE_END", "RUN_ERROR"}
	if !reflect.DeepEqual(kinds, want) {
		t.Fatalf("events = %v, want %v", kinds, want)
	}
}
