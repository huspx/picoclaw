//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/channels"
)

func TestCardKitContinuationRateLimitRetriesCurrentPart(t *testing.T) {
	h, url := newCardKitTestServer(t)
	var mu sync.Mutex
	var sent []string
	h.fail = func(_ *http.Request, body map[string]any) string {
		var content struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal([]byte(body["content"].(string)), &content)
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, content.Text)
		if len(sent) == 1 {
			return `{"code":230020,"msg":"rate limited"}`
		}
		return ""
	}
	s := &cardKitStream{c: newTestFeishuChannel(t, url, nil), chat: "chat"}
	if err := s.sendContinuationsPaced(context.Background(), []string{"one", "two"}, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"one", "one", "two"}; !reflect.DeepEqual(sent, want) {
		t.Fatalf("sent %v, want %v", sent, want)
	}
}

func TestCardKitContinuationStopsOnUnconfirmedDelivery(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		unknown        bool
	}{
		{"disconnect", "disconnect", true},
		{"missing receipt", `{"code":0,"data":{}}`, true},
		{"rejected", `{"code":123456,"msg":"rejected"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, url := newCardKitTestServer(t)
			h.fail = func(_ *http.Request, _ map[string]any) string { return tc.response }
			s := &cardKitStream{c: newTestFeishuChannel(t, url, nil), chat: "chat"}
			err := s.sendContinuationsPaced(context.Background(), []string{"one", "two"}, time.Millisecond)
			if err == nil || errors.Is(err, channels.ErrOutcomeUnknown) != tc.unknown {
				t.Fatalf("unexpected error: %v", err)
			}
			if !strings.Contains(err.Error(), "continuation 1 of 2 after 1 confirmed parts") {
				t.Fatalf("missing partial delivery context: %v", err)
			}
			if got := len(h.snapshot()); got != 1 {
				t.Fatalf("got %d sends, want 1", got)
			}
		})
	}
}

func TestCardKitContinuationRetryLimit(t *testing.T) {
	h, url := newCardKitTestServer(t)
	h.fail = func(_ *http.Request, _ map[string]any) string {
		return `{"code":230020,"msg":"rate limited"}`
	}
	s := &cardKitStream{c: newTestFeishuChannel(t, url, nil), chat: "chat"}
	err := s.sendContinuationsPaced(context.Background(), []string{"one", "two"}, time.Millisecond)
	var rejection *cardKitDeliveryError
	if !errors.As(err, &rejection) || rejection.code != 230020 {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := len(h.snapshot()); got != cardKitContinuationRetries+1 {
		t.Fatalf("got %d sends, want %d", got, cardKitContinuationRetries+1)
	}
}

func TestCardKitContinuationCancellationDuringPacing(t *testing.T) {
	h, url := newCardKitTestServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.fail = func(_ *http.Request, _ map[string]any) string {
		cancel()
		return `{"code":230020,"msg":"rate limited"}`
	}
	s := &cardKitStream{c: newTestFeishuChannel(t, url, nil), chat: "chat"}
	err := s.sendContinuations(ctx, []string{"one", "two"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want cancellation", err)
	}
	if got := len(h.snapshot()); got != 1 {
		t.Fatalf("got %d sends, want 1", got)
	}
}
