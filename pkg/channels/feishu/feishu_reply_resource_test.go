//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/media"
)

type replyResourceFixture struct {
	mu             sync.Mutex
	currentChat    string
	targetChat     string
	currentSender  string
	currentParent  string
	targetType     string
	targetDeleted  bool
	resourceStatus int
	resource       string
	downloads      int
}

func newReplyResourceFixture(t *testing.T) (*FeishuChannel, *replyResourceFixture) {
	t.Helper()
	f := &replyResourceFixture{
		currentChat:   "chat",
		targetChat:    "chat",
		currentSender: "sender",
		currentParent: "source",
		targetType:    "file",
		resource:      "hello",
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"test","expire":7200}`)
			return
		}
		if r.URL.Path == "/open-apis/im/v1/messages/source/resources/key" {
			f.downloads++
			if f.resourceStatus != 0 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(f.resourceStatus)
				fmt.Fprint(w, `{"code":99991672}`)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", `attachment; filename="data.xlsx"`)
			fmt.Fprint(w, f.resource)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		var msg map[string]any
		switch r.URL.Path {
		case "/open-apis/im/v1/messages/current":
			if f.currentSender == "u_tenant" && r.URL.Query().Get("user_id_type") != "user_id" {
				http.Error(w, "wrong identity type", http.StatusBadRequest)
				return
			}
			msg = map[string]any{
				"message_id": "current",
				"chat_id":    f.currentChat,
				"parent_id":  f.currentParent,
				"deleted":    false,
				"sender":     map[string]any{"id": f.currentSender},
			}
		case "/open-apis/im/v1/messages/source":
			msg = map[string]any{
				"message_id": "source",
				"chat_id":    f.targetChat,
				"msg_type":   f.targetType,
				"deleted":    f.targetDeleted,
				"body":       map[string]any{"content": `{"file_key":"key","file_name":"data.xlsx"}`},
			}
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"items": []any{msg}}})
	}))
	t.Cleanup(server.Close)
	ch := newTestFeishuChannel(t, server.URL, &config.FeishuSettings{ReplyAttachments: true})
	ch.client = lark.NewClient(
		"cli_test",
		"secret",
		lark.WithOpenBaseUrl(server.URL),
		lark.WithTokenCache(ch.tokenCache),
		lark.WithHttpClient(&replyLimitedHTTPClient{client: server.Client()}),
	)
	ch.SetMediaStore(media.NewFileMediaStore())
	return ch, f
}

func replyResourceInbound() (bus.InboundContext, bus.ReplyAttachment) {
	a := bus.ReplyAttachment{Kind: "file", Name: "data.xlsx", Fetchable: true}
	return bus.InboundContext{
		Channel:          "feishu",
		ChatID:           "chat",
		SenderID:         "sender",
		MessageID:        "current",
		ReplyToMessageID: "source",
		ReplyReference:   &bus.ReplyReference{MessageID: "source", Attachments: []bus.ReplyAttachment{a}},
	}, a
}

func TestReplyResourceExplicitReply(t *testing.T) {
	ch, _ := newReplyResourceFixture(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name                       string
		enabled                    bool
		parent, root, thread, chat string
		want                       bool
	}{
		{"explicit", true, "source", "", "", "chat", true},
		{"disabled", false, "source", "", "", "chat", false},
		{"topic root", true, "", "source", "thread", "chat", false},
		{"topic parent is root", true, "source", "source", "thread", "chat", false},
		{"cross chat", true, "source", "", "", "other", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ch.config.ReplyAttachments = tc.enabled
			msg := &larkim.EventMessage{
				MessageId: strPtr("current"),
				ParentId:  strPtr(tc.parent),
				RootId:    strPtr(tc.root),
				ThreadId:  strPtr(tc.thread),
			}
			ref := ch.buildReplyReference(ctx, msg, tc.chat)
			if ref == nil || ref.MessageID != "source" || len(ref.Attachments) != 1 ||
				ref.Attachments[0].Fetchable != tc.want {
				t.Fatalf("unexpected reference: %+v", ref)
			}
		})
	}
}

func TestReplyResourceScopeAndBounds(t *testing.T) {
	ch, f := newReplyResourceFixture(t)
	in, a := replyResourceInbound()
	workspace := t.TempDir()
	first := ch.ResolveReplyAttachment(context.Background(), in, a, 20, workspace)
	second := ch.ResolveReplyAttachment(context.Background(), in, a, 20, workspace)
	if first.UnavailableReason != "" || second.UnavailableReason != "" || first.Size != 5 || first.ContentType == "" ||
		!strings.HasPrefix(first.ResourceRef, "media://") || first.ResourceScope == second.ResourceScope {
		t.Fatalf("unexpected resources: %+v %+v", first, second)
	}
	firstPath, err := ch.GetMediaStore().Resolve(first.ResourceRef)
	if err != nil {
		t.Fatal(err)
	}
	secondPath, err := ch.GetMediaStore().Resolve(second.ResourceRef)
	if err != nil {
		t.Fatal(err)
	}
	if firstPath == secondPath || filepath.Ext(firstPath) != ".xlsx" {
		t.Fatalf("paths must be independent and retain extension")
	}
	if err := ch.GetMediaStore().ReleaseAll(first.ResourceScope); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(secondPath); err != nil {
		t.Fatalf("releasing first removed second: %v", err)
	}
	if _, err := os.Stat(firstPath); !os.IsNotExist(err) {
		t.Fatalf("first file remains")
	}
	if err := ch.GetMediaStore().ReleaseAll(second.ResourceScope); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.resource = "123456"
	f.mu.Unlock()
	tooLarge := ch.ResolveReplyAttachment(context.Background(), in, a, 5, workspace)
	if tooLarge.UnavailableReason != "too-large" || tooLarge.ResourceRef != "" {
		t.Fatalf("unexpected limit result: %+v", tooLarge)
	}
	entries, err := os.ReadDir(filepath.Join(workspace, "media"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("partial file left after limit: %v", err)
	}
}

func TestReplyResourceRevalidates(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		change       func(*FeishuChannel, *replyResourceFixture, *bus.InboundContext)
	}{
		{"disabled", "unavailable", func(c *FeishuChannel, _ *replyResourceFixture, _ *bus.InboundContext) {
			c.config.ReplyAttachments = false
		}},
		{"instance", "unavailable", func(_ *FeishuChannel, _ *replyResourceFixture, in *bus.InboundContext) { in.Channel = "other" }},
		{"current chat", "forbidden", func(_ *FeishuChannel, f *replyResourceFixture, _ *bus.InboundContext) { f.currentChat = "other" }},
		{"target chat", "forbidden", func(_ *FeishuChannel, f *replyResourceFixture, _ *bus.InboundContext) { f.targetChat = "other" }},
		{"sender", "forbidden", func(_ *FeishuChannel, f *replyResourceFixture, _ *bus.InboundContext) { f.currentSender = "other" }},
		{"parent", "forbidden", func(_ *FeishuChannel, f *replyResourceFixture, _ *bus.InboundContext) { f.currentParent = "other" }},
		{"deleted", "deleted", func(_ *FeishuChannel, f *replyResourceFixture, _ *bus.InboundContext) { f.targetDeleted = true }},
		{"changed type", "unsupported", func(_ *FeishuChannel, f *replyResourceFixture, _ *bus.InboundContext) { f.targetType = "text" }},
		{"permission", "forbidden", func(_ *FeishuChannel, f *replyResourceFixture, _ *bus.InboundContext) {
			f.resourceStatus = http.StatusForbidden
		}},
		{"missing resource", "not-found", func(_ *FeishuChannel, f *replyResourceFixture, _ *bus.InboundContext) {
			f.resourceStatus = http.StatusNotFound
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ch, f := newReplyResourceFixture(t)
			in, a := replyResourceInbound()
			// Populate the ordinary context cache before changing the source.
			_, _ = ch.fetchMessageByID(context.Background(), "source")
			f.mu.Lock()
			tc.change(ch, f, &in)
			f.mu.Unlock()
			got := ch.ResolveReplyAttachment(context.Background(), in, a, 20, t.TempDir())
			if got.UnavailableReason != tc.reason || got.ResourceRef != "" {
				t.Fatalf("unexpected result: %+v", got)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if tc.name != "permission" && tc.name != "missing resource" && f.downloads != 0 {
				t.Fatalf("downloaded without authority")
			}
		})
	}
}

func TestReplyResourceMatchesTenantUserID(t *testing.T) {
	ch, f := newReplyResourceFixture(t)
	in, a := replyResourceInbound()
	in.SenderID = "u_tenant"
	in.Raw = map[string]string{"reply_sender_id_type": "user_id"}
	f.mu.Lock()
	f.currentSender = in.SenderID
	f.mu.Unlock()
	got := ch.ResolveReplyAttachment(t.Context(), in, a, 20, t.TempDir())
	if got.ResourceRef == "" {
		t.Fatalf("user ID did not resolve: %s", got.UnavailableReason)
	}
	if err := ch.GetMediaStore().ReleaseAll(got.ResourceScope); err != nil {
		t.Fatal(err)
	}
}

func TestReplyResourceOtherMediaTypes(t *testing.T) {
	for _, tc := range []struct{ kind, messageType string }{{"audio", larkim.MsgTypeAudio}, {"video", larkim.MsgTypeMedia}} {
		t.Run(tc.kind, func(t *testing.T) {
			ch, f := newReplyResourceFixture(t)
			f.mu.Lock()
			f.targetType = tc.messageType
			f.mu.Unlock()
			in, a := replyResourceInbound()
			a.Kind = tc.kind
			in.ReplyReference.Attachments[0] = a
			got := ch.ResolveReplyAttachment(context.Background(), in, a, 20, t.TempDir())
			if got.UnavailableReason != "" || got.Size != int64(len(f.resource)) || got.ResourceRef == "" {
				t.Fatalf("unexpected resource: %+v", got)
			}
			_ = ch.GetMediaStore().ReleaseAll(got.ResourceScope)
		})
	}
}

type replyHTTPFunc func(*http.Request) (*http.Response, error)

func (f replyHTTPFunc) Do(req *http.Request) (*http.Response, error) { return f(req) }

type countingReplyReader struct {
	reader io.Reader
	read   int
}

func (r *countingReplyReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	r.read += n
	return n, err
}

func TestReplyResourceHTTPReadBudget(t *testing.T) {
	const resource = "https://example.invalid/open-apis/im/v1/messages/source/resources/key"
	const payloadSize = 32 << 10
	for _, tc := range []struct {
		name, url   string
		status      int
		limit, want int64
	}{
		{"download", resource, http.StatusOK, 6, 6},
		{"small budget", resource, http.StatusForbidden, 8, 8},
		{"gateway error", resource, http.StatusBadGateway, maxReplyAttachmentBytes, maxReplyErrorBytes},
		{"rate limited", resource, http.StatusTooManyRequests, maxReplyAttachmentBytes, maxReplyErrorBytes},
		{"unrelated API", "https://example.invalid/auth", http.StatusOK, 6, payloadSize},
		{"ordinary download", resource, http.StatusBadRequest, 0, payloadSize},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &countingReplyReader{reader: bytes.NewReader(bytes.Repeat([]byte("x"), payloadSize))}
			client := &replyLimitedHTTPClient{client: replyHTTPFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(body)}, nil
			})}
			ctx := t.Context()
			if tc.limit > 0 {
				ctx = context.WithValue(ctx, replyReadLimitKey{}, tc.limit)
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, tc.url, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			n, err := io.Copy(io.Discard, resp.Body)
			if err != nil || n != tc.want || int64(body.read) != tc.want || resp.StatusCode != tc.status {
				t.Fatalf("status=%d bytes=%d read=%d error=%v", resp.StatusCode, n, body.read, err)
			}
		})
	}
}

func TestReplyResourceCancellationAndSymlink(t *testing.T) {
	ch, f := newReplyResourceFixture(t)
	in, a := replyResourceInbound()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := ch.ResolveReplyAttachment(ctx, in, a, 20, t.TempDir()); got.UnavailableReason != "unavailable" {
		t.Fatalf("cancel: %+v", got)
	}
	deadline, cancelDeadline := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelDeadline()
	if got := ch.ResolveReplyAttachment(deadline, in, a, 20, t.TempDir()); got.UnavailableReason != "timeout" {
		t.Fatalf("deadline: %+v", got)
	}
	workspace := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(workspace, "media")); err != nil {
		t.Fatal(err)
	}
	if got := ch.ResolveReplyAttachment(
		context.Background(),
		in,
		a,
		20,
		workspace,
	); got.ResourceRef != "" ||
		got.UnavailableReason != "unavailable" {
		t.Fatalf("symlink: %+v", got)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.downloads != 1 {
		t.Fatalf("unexpected resource requests: %d", f.downloads)
	}
}
