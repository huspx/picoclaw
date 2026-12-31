//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	lark "github.com/larksuite/oapi-sdk-go/v3"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/config"
)

// Keep the SDK and its receipt decoding in the test while virtual time drives
// actual timers. No network or wall-clock scheduling inside the bubble.
type progressHTTP struct {
	writes  []feishuTestRequest
	onWrite func(feishuTestRequest) string
}

func (h *progressHTTP) Do(r *http.Request) (*http.Response, error) {
	body := `{"code":0,"tenant_access_token":"test","expire":7200}`
	if strings.Contains(r.URL.Path, "/im/v1/messages") {
		req := feishuTestRequest{method: r.Method, path: r.URL.Path}
		if r.Method != http.MethodDelete {
			if err := json.NewDecoder(r.Body).Decode(&req.body); err != nil {
				return nil, err
			}
		}
		h.writes = append(h.writes, req)
		body = `{"code":0,"data":{"message_id":"om_progress"}}`
		if h.onWrite != nil {
			if custom := h.onWrite(req); custom != "" {
				body = custom
			}
		}
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    r,
	}, nil
}

func progressTestChannel(t *testing.T) (*FeishuChannel, *progressHTTP, context.Context) {
	t.Helper()
	h := &progressHTTP{}
	ch := newTestFeishuChannel(
		t,
		"https://example.invalid",
		&config.FeishuSettings{StepPushMode: "messages", MessagesProgress: true},
	)
	ch.client = lark.NewClient("cli_progress", "test", lark.WithHttpClient(h), lark.WithTokenCache(ch.tokenCache))
	ch.SetName("office")
	ch.bc = &config.Channel{}
	in := &bus.InboundContext{
		Channel:   "office",
		ChatID:    "oc_group",
		MessageID: "om_input",
		ChatType:  "group",
		Mentioned: true,
	}
	ctx := bus.WithStreamTarget(bus.WithStreamTurnID(t.Context(), "turn-1"), in)
	return ch, h, ctx
}

func TestMessagesProgressLongActiveTask(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ch, h, ctx := progressTestChannel(t)
		ch.config.AutoTopicOnMention = true
		s := ch.BeginTaskProgress(ctx, time.Now())
		for i := 1; i <= 139; i++ {
			s.Stage(ctx, bus.StreamStage{Round: i, Tool: "mcp_private_name", ShowTools: false})
			if i <= 7 {
				s.Stage(ctx, bus.StreamStage{Progress: strings.Repeat("进", i)})
			}
			time.Sleep(time.Second)
			synctest.Wait()
			want := 0
			if i >= 30 {
				want = 1 + (i-30)/15
			}
			if len(h.writes) != want {
				t.Fatalf("at %ds got %d writes, want %d", i, len(h.writes), want)
			}
		}
		first := h.writes[0]
		if first.method != http.MethodPost || !strings.HasSuffix(first.path, "/om_input/reply") ||
			first.body["reply_in_thread"] != true {
			t.Fatalf("wrong thread: %+v", first)
		}
		for i, w := range h.writes {
			content, _ := w.body["content"].(string)
			if strings.Contains(content, "mcp_private_name") || !strings.Contains(content, strings.Repeat("进", 7)) {
				t.Fatalf("wrong public progress: %s", content)
			}
			if i > 0 && (w.method != http.MethodPatch || !strings.HasSuffix(w.path, "/om_progress")) {
				t.Fatal("update did not reuse the original progress message")
			}
		}
		if err := s.Finalize(ctx, "final answer"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		last := h.writes[len(h.writes)-1]
		content, _ := last.body["content"].(string)
		if len(h.writes) != 9 || last.method != http.MethodPatch || cardMarkdown(t, content) != "final answer" {
			t.Fatalf("unexpected terminal write: %+v", last)
		}
	})
}

func TestMessagesProgressOptInAndShortTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ch, h, ctx := progressTestChannel(t)
		for _, mode := range []string{"card", "live", ""} {
			ch.config.StepPushMode = mode
			ch.config.LiveFallback = "messages"
			if ch.BeginTaskProgress(ctx, time.Now()) != nil {
				t.Fatalf("unexpected progress for mode %q", mode)
			}
		}
		ch.config.StepPushMode = "messages"
		ch.config.MessagesProgress = false
		if ch.BeginTaskProgress(ctx, time.Now()) != nil {
			t.Fatal("disabled progress acquired a display")
		}
		ch.config.MessagesProgress = true
		s := ch.BeginTaskProgress(ctx, time.Now())
		time.Sleep(30*time.Second - time.Nanosecond)
		if !errors.Is(s.Finalize(ctx, "short answer"), bus.ErrStreamFallback) {
			t.Fatal("short answer was not handed to the ordinary publisher")
		}
		time.Sleep(time.Minute)
		if len(h.writes) != 0 {
			t.Fatal("late progress after short answer")
		}
	})
}

func TestMessagesProgressReceipts(t *testing.T) {
	for _, tc := range []struct {
		name, method, body string
		want               error
		writes             int
	}{
		{"unconfirmed progress", http.MethodPost, `{}`, bus.ErrStreamFallback, 1},
		{"rejected progress", http.MethodPost, `{"code":400}`, bus.ErrStreamFallback, 1},
		{"unconfirmed answer", http.MethodPatch, `{}`, channels.ErrOutcomeUnknown, 2},
		{"rejected answer", http.MethodPatch, `{"code":400}`, bus.ErrStreamFallback, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ch, h, ctx := progressTestChannel(t)
				h.onWrite = func(req feishuTestRequest) string {
					if req.method == tc.method {
						return tc.body
					}
					return ""
				}
				s := ch.BeginTaskProgress(ctx, time.Now())
				time.Sleep(31 * time.Second)
				synctest.Wait()
				err := s.Finalize(ctx, "answer")
				if !errors.Is(err, tc.want) ||
					(tc.want == channels.ErrOutcomeUnknown && errors.Is(err, bus.ErrStreamFallback)) ||
					len(h.writes) != tc.writes {
					t.Fatalf("receipt=%v writes=%d", err, len(h.writes))
				}
			})
		})
	}
}

func TestMessagesProgressFailureReceipts(t *testing.T) {
	for _, tc := range []struct {
		name, body  string
		wantVisible bool
		wantErr     error
	}{
		{name: "accepted", wantVisible: true},
		{name: "unknown", body: `{}`, wantVisible: true, wantErr: channels.ErrOutcomeUnknown},
		{name: "rejected", body: `{"code":400}`, wantVisible: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ch, h, ctx := progressTestChannel(t)
				h.onWrite = func(req feishuTestRequest) string {
					if req.method == http.MethodPatch {
						return tc.body
					}
					return ""
				}
				s := ch.BeginTaskProgress(ctx, time.Now())
				time.Sleep(31 * time.Second)
				synctest.Wait()
				err := s.CloseTurn(ctx, "failed")
				if (err != nil) != (tc.name != "accepted") || (tc.wantErr != nil && !errors.Is(err, tc.wantErr)) {
					t.Fatalf("failure receipt: %v", err)
				}
				if got := s.Visible(); got != tc.wantVisible {
					t.Fatalf("visible=%t, want %t", got, tc.wantVisible)
				}
				if len(h.writes) != 2 || h.writes[1].method != http.MethodPatch {
					t.Fatalf("unexpected writes: %+v", h.writes)
				}
				content, _ := h.writes[1].body["content"].(string)
				if !strings.Contains(content, "任务未完成") {
					t.Fatalf("unexpected failure message: %s", content)
				}
			})
		})
	}
}

func TestMessagesProgressOwnsPlaceholderAndStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ch, h, ctx := progressTestChannel(t)
		ch.bc.Placeholder = config.PlaceholderConfig{Enabled: true, Text: config.FlexibleStringSlice{"waiting"}}
		if id, err := ch.SendPlaceholder(t.Context(), "oc_group"); id != "" || err != nil {
			t.Fatal("an unscoped placeholder was sent")
		}
		s := ch.BeginTaskProgress(ctx, time.Now())
		synctest.Wait()
		time.Sleep(31 * time.Second)
		synctest.Wait()
		if err := s.CloseTurn(ctx, "stopped"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		if len(h.writes) != 3 || h.writes[0].method != http.MethodPost || h.writes[1].method != http.MethodPatch ||
			h.writes[2].method != http.MethodPatch {
			t.Fatalf("expected one reused placeholder, got %+v", h.writes)
		}
		content, _ := h.writes[2].body["content"].(string)
		if !strings.Contains(content, "任务已停止") {
			t.Fatal("still showing progress after stop")
		}
	})
}

func TestMessageProgressUndoesOnlyItsOwnReaction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ch, h, ctx := progressTestChannel(t)
		b := bus.NewMessageBus()
		ch.BaseChannel = channels.NewBaseChannel("office", ch.config, b, []string{"sender"})
		ch.SetOwner(ch)
		ch.SetRunning(true)
		ch.SetPlaceholderRecorder(&channels.Manager{})
		h.onWrite = func(req feishuTestRequest) string {
			if strings.HasSuffix(req.path, "/reactions") {
				return `{"code":0,"data":{"reaction_id":"reaction"}}`
			}
			return ""
		}
		start := func(id string) bus.TurnProgress {
			in := bus.InboundContext{ChatType: "group", SenderID: "sender", MessageID: id}
			if err := ch.HandleInboundContext(ctx, "oc_group", "work", nil, in); err != nil {
				t.Fatal(err)
			}
			select {
			case msg := <-b.InboundChan():
				target := bus.WithStreamTarget(bus.WithStreamTurnID(ctx, "turn-"+id), &msg.Context)
				return ch.BeginTaskProgress(target, time.Now())
			default:
				t.Fatal("missing inbound message")
				return nil
			}
		}
		first := start("om_first")
		time.Sleep(31 * time.Second)
		synctest.Wait()
		second := start("om_second")
		if err := first.Finalize(ctx, "answer"); err != nil {
			t.Fatal(err)
		}
		if err := first.CloseTurn(ctx, "handled"); err != nil {
			t.Fatal(err)
		}
		assertDeleted := func(want string) {
			t.Helper()
			var deleted []string
			for _, req := range h.writes {
				if req.method == http.MethodDelete {
					deleted = append(deleted, strings.TrimPrefix(req.path, "/open-apis/im/v1/messages/"))
				}
			}
			if strings.Join(deleted, ",") != want {
				t.Fatalf("unexpected reaction cleanup %v, want %s", deleted, want)
			}
		}
		assertDeleted("om_first/reactions/reaction")
		if err := second.CloseTurn(ctx, "stopped"); err != nil {
			t.Fatal(err)
		}
		assertDeleted("om_first/reactions/reaction,om_second/reactions/reaction")
	})
}

func TestMessagesProgressFinishDuringCreation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ch, h, ctx := progressTestChannel(t)
		entered, release := make(chan struct{}), make(chan struct{})
		h.onWrite = func(req feishuTestRequest) string {
			if req.method == http.MethodPost {
				close(entered)
				<-release
			}
			return ""
		}
		s := ch.BeginTaskProgress(ctx, time.Now())
		<-entered
		result := make(chan error, 1)
		go func() { result <- s.Finalize(ctx, "finished") }()
		synctest.Wait()
		close(release)
		if err := <-result; err != nil {
			t.Fatal(err)
		}
		if len(h.writes) != 2 || h.writes[1].method != http.MethodPatch ||
			!strings.HasSuffix(h.writes[1].path, "/om_progress") {
			t.Fatal("a late create must be consumed by exactly one final edit")
		}
	})
}
