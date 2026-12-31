//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
)

func assertPlaceholderClosed(t *testing.T, requests []feishuTestRequest) {
	t.Helper()
	n := len(requests)
	if n < 2 || !strings.Contains(requests[n-2].path, "/cards/card1/elements/answer/content") ||
		requests[n-2].body["content"] != "请查看后续回复。" || !strings.HasSuffix(requests[n-1].path, "/settings") {
		t.Fatal("loading label was not replaced and closed on the original card")
	}
}

func TestCardKitCleanupDoesNotBlockFirstAnswer(t *testing.T) {
	for _, missingIM := range []bool{true, false} {
		name := "rejected layout"
		if missingIM {
			name = "lost placeholder receipt"
		}
		t.Run(name, func(t *testing.T) {
			h, url := newCardKitTestServer(t)
			h.fail = func(r *http.Request, _ map[string]any) string {
				switch {
				case missingIM && strings.Contains(r.URL.Path, "/im/v1/messages"):
					return "disconnect"
				case strings.HasSuffix(r.URL.Path, "/cards/card1"):
					return `{"code":300305}`
				case strings.HasSuffix(r.URL.Path, "/settings"):
					return "disconnect"
				}
				return ""
			}
			s := newCardKitStream(newTestFeishuChannel(t, url, nil), "chat", feishuSendOptions{})
			if err := s.Finalize(t.Context(), "answer"); !errors.Is(err, bus.ErrStreamFallback) || s.Visible() {
				t.Fatalf("no answer submitted, but fallback blocked: %v", err)
			}
			assertPlaceholderClosed(t, h.snapshot())
		})
	}
}

// Block in the actual HTTP request so both sides of the provider-switch
// decision are deterministic even under the race detector.
func blockCardKitRequest(t *testing.T, h *cardKitTestServer, path, response string) (<-chan struct{}, func()) {
	t.Helper()
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	var once sync.Once
	h.fail = func(r *http.Request, _ map[string]any) string {
		result := ""
		if strings.Contains(r.URL.Path, path) {
			once.Do(func() {
				close(entered)
				<-release
				result = response
			})
		}
		return result
	}
	return entered, unblock
}

func TestCardKitSwitchDropsQueuedAnswer(t *testing.T) {
	h, url := newCardKitTestServer(t)
	entered, release := blockCardKitRequest(t, h, "/im/v1/messages", "")
	s := newCardKitStream(newTestFeishuChannel(t, url, nil), "chat", feishuSendOptions{})
	ctx := t.Context()
	if err := s.Update(ctx, "discard me"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no placeholder")
	}
	if !s.TryDiscardRound() {
		t.Fatal("creation already counted as answer delivery")
	}
	release()
	if err := s.Update(ctx, "replacement"); err != nil {
		t.Fatal(err)
	}
	h.wait(t, "/elements/")
	if err := s.Finalize(ctx, "replacement"); err != nil {
		t.Fatal(err)
	}
	for _, r := range h.snapshot() {
		if strings.Contains(r.path, "/elements/") && r.body["content"] != "replacement" {
			t.Fatalf("abandoned provider appeared on the card: %v", r.body)
		}
	}
}

func TestCardKitOldWriteIsolatedFromNewRound(t *testing.T) {
	h, url := newCardKitTestServer(t)
	entered, release := blockCardKitRequest(t, h, "/elements/", "disconnect")
	s := newCardKitStream(newTestFeishuChannel(t, url, nil), "chat", feishuSendOptions{})
	ctx := t.Context()
	if err := s.Update(ctx, "old"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no in-flight answer")
	}
	if s.TryDiscardRound() {
		t.Fatal("provider switch permitted during current write")
	}
	s.Stage(ctx, bus.StreamStage{Round: 1, Done: true})
	s.Stage(ctx, bus.StreamStage{Round: 2})
	if s.Visible() || !s.TryDiscardRound() {
		t.Fatal("old request blocked next provider")
	}
	release()
	select {
	case <-s.(*cardKitStream).workerDone:
	case <-time.After(3 * time.Second):
		t.Fatal("old write did not finish")
	}
	if s.Visible() || !s.TryDiscardRound() {
		t.Fatal("late unknown receipt marked the new answer visible")
	}
	if err := s.Finalize(ctx, "new"); err != nil {
		t.Fatal(err)
	}
}
