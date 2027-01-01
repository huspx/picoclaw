//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/media"
)

func mergeEvent(id, kind, content string) *larkim.P2MessageReceiveV1 {
	return &larkim.P2MessageReceiveV1{Event: &larkim.P2MessageReceiveV1Data{
		Message: &larkim.EventMessage{
			MessageId: strPtr(id), ChatId: strPtr("chat"),
			ChatType: strPtr("group"), MessageType: strPtr(kind), Content: strPtr(content),
		},
		Sender: &larkim.EventSender{SenderId: &larkim.UserId{OpenId: strPtr("sender")}, TenantKey: strPtr("tenant")},
	}}
}

func mergeTestChannel(t *testing.T, enabled bool, serverURL string) (*FeishuChannel, *bus.MessageBus) {
	t.Helper()
	b := bus.NewMessageBus()
	t.Cleanup(b.Close)
	cfg := &config.FeishuSettings{InboundMerge: &config.FeishuInboundMergeConfig{Enabled: enabled, MaxWaitMS: 5000}}
	ch := newTestFeishuChannel(t, serverURL, cfg)
	ch.BaseChannel = channels.NewBaseChannel("feishu", cfg, b, nil)
	ch.SetMediaStore(media.NewFileMediaStore())
	return ch, b
}

func mergeReceive(t *testing.T, b *bus.MessageBus) bus.InboundMessage {
	t.Helper()
	select {
	case msg := <-b.InboundChan():
		return msg
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for inbound message")
	}
	return bus.InboundMessage{}
}

func TestFeishuInboundMergeDedupAndDisabled(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			ch, b := mergeTestChannel(t, enabled, "http://127.0.0.1:1")
			event := mergeEvent("message", "text", `{"text":"hello"}`)
			for range 2 {
				if err := ch.handleMessageReceive(context.Background(), event); err != nil {
					t.Fatal(err)
				}
			}
			got := mergeReceive(t, b)
			if got.Content != "hello" || got.Context.SpaceID != "tenant" || got.Context.ReceivedAt.IsZero() == enabled {
				t.Fatalf("unexpected inbound: %+v", got)
			}
			if enabled {
				select {
				case got := <-b.InboundChan():
					t.Fatalf("duplicate published: %+v", got)
				default:
				}
			} else if got := mergeReceive(t, b); got.Content != "hello" {
				t.Fatalf("second delivery: %+v", got)
			}
		})
	}
}

func TestFeishuInboundMergeTimeoutKeepsFollowingText(t *testing.T) {
	for _, next := range []string{"supplement", "/new", "/reset title", "/session another", "/ws other", "/model abc"} {
		t.Run(next, func(t *testing.T) { testFeishuInputAfterDownload(t, next, false) })
	}
	t.Run("answer before new", func(t *testing.T) { testFeishuInputAfterDownload(t, "/new", true) })
}

func testFeishuInputAfterDownload(t *testing.T, next string, answering bool) {
	t.Helper()
	entered := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"test","expire":7200}`)
			return
		}
		select {
		case entered <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}))
	defer server.Close()
	ch, b := mergeTestChannel(t, true, server.URL)
	ch.inboundOrder.downloadTimeout = 300 * time.Millisecond
	if answering {
		b.SetInboundControlCheck(func(in bus.InboundContext, _ string) bool { return in.MessageID == "slow" })
	}
	slow := mergeEvent("slow", "file", `{"file_key":"key","file_name":"log.txt"}`)
	slow.Event.Message.ParentId = strPtr("source")
	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		_ = ch.handleMessageReceive(context.Background(), slow)
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("download did not start")
	}
	secondDone := make(chan struct{})
	go func() {
		defer close(secondDone)
		_ = ch.handleMessageReceive(context.Background(), mergeEvent("next", "text", fmt.Sprintf(`{"text":%q}`, next)))
	}()
	first, second := mergeReceive(t, b), mergeReceive(t, b)
	if first.MessageID != "slow" || first.Content != "log.txt [attachment unavailable]" ||
		second.Content != next || first.Context.ReceivedAt.IsZero() != answering ||
		first.Context.Raw["merge_download_timeout"] != "true" {
		t.Fatalf("timed out input lost or reordered: %+v, %+v", first, second)
	}
	<-firstDone
	<-secondDone
}

func TestFeishuInboundMergeDefersQuotedImages(t *testing.T) {
	var downloads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "tenant_access_token"):
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"test","expire":7200}`)
		case strings.HasSuffix(r.URL.Path, "/messages/source"):
			fmt.Fprint(
				w,
				`{"code":0,"data":{"items":[{"message_id":"source","chat_id":"chat","msg_type":"image","deleted":false,"body":{"content":"{\"image_key\":\"key\"}"}}]}}`,
			)
		case strings.HasSuffix(r.URL.Path, "/source/resources/key"):
			downloads.Add(1)
			w.Header().Set("Content-Type", "application/octet-stream")
			fmt.Fprint(w, "image")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	ch, b := mergeTestChannel(t, true, server.URL)
	var anchor bus.InboundMessage
	for _, id := range []string{"first", "second"} {
		event := mergeEvent(id, "text", `{"text":"caption"}`)
		event.Event.Message.ParentId = strPtr("source")
		if err := ch.handleMessageReceive(t.Context(), event); err != nil {
			t.Fatal(err)
		}
		msg := mergeReceive(t, b)
		if msg.Context.ReplyToMessageID != "source" || msg.Context.Raw["merge_pending_quote"] != "true" ||
			downloads.Load() != 0 {
			t.Fatalf("quote fetched before collection: %+v", msg.Context)
		}
		if id == "first" {
			anchor = msg
		}
	}
	ref := ch.ResolveMergedQuote(t.Context(), anchor.Context, anchor.MediaScope)
	if ref == nil || len(ref.Images) != 1 || downloads.Load() != 1 {
		t.Fatalf("resolved quote = %+v", ref)
	}
	if _, err := ch.GetMediaStore().Resolve(ref.Images[0]); err != nil {
		t.Fatal(err)
	}
	if err := ch.GetMediaStore().ReleaseAll(anchor.MediaScope); err != nil {
		t.Fatal(err)
	}
	if _, err := ch.GetMediaStore().Resolve(ref.Images[0]); err == nil {
		t.Fatal("anchor scope leaked")
	}
}

func TestFeishuInboundMergeStopOnlySameTopic(t *testing.T) {
	var order feishuInboundOrder
	first, _, _ := order.admit("tenant", "chat", "sender", "topic-a", "one", true, false)
	other, previous, _ := order.admit("tenant", "chat", "sender", "topic-b", "two", true, false)
	if previous != first.done {
		t.Fatal("same sender receipts must be sequenced")
	}
	stop, _, accepted := order.admit("tenant", "chat", "sender", "topic-a", "stop", false, true)
	if !accepted || !first.canceled || other.canceled {
		t.Fatal("stop canceled the wrong topic")
	}
	later, previous, ok := order.admit("tenant", "chat", "sender", "topic-a", "later", true, false)
	if !ok || later.afterStop != stop.done || previous != other.done {
		t.Fatal("new input can overtake stop or earlier topic")
	}
	order.finish(stop)
	order.finish(first)
	order.finish(other)
	order.finish(later)
}

func TestFeishuInboundMergeOrderingAndStop(t *testing.T) {
	for _, stop := range []bool{false, true} {
		t.Run(fmt.Sprint(stop), func(t *testing.T) {
			entered := make(chan struct{}, 1)
			release := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(r.URL.Path, "tenant_access_token") {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"code":0,"tenant_access_token":"test","expire":7200}`)
					return
				}
				select {
				case entered <- struct{}{}:
				default:
				}
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
				w.Header().Set("Content-Type", "application/octet-stream")
				fmt.Fprint(w, "image")
			}))
			defer server.Close()
			ch, b := mergeTestChannel(t, true, server.URL)
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = ch.handleMessageReceive(context.Background(), mergeEvent("first", "image", `{"image_key":"key"}`))
			}()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("download did not start")
			}
			secondDone := make(chan struct{})
			go func() {
				defer close(secondDone)
				_ = ch.handleMessageReceive(context.Background(), mergeEvent("second", "text", `{"text":"second"}`))
			}()
			if stop {
				_ = ch.handleMessageReceive(context.Background(), mergeEvent("stop", "text", `{"text":"/stop"}`))
				if got := mergeReceive(t, b); got.Content != "/stop" {
					t.Fatalf("control delayed: %+v", got)
				}
			}
			close(release)
			<-done
			<-secondDone
			if stop {
				// A second event admitted after /stop is a new input and may publish.
				select {
				case got := <-b.InboundChan():
					if got.MessageID != "second" {
						t.Fatalf("canceled input returned: %+v", got)
					}
				default:
				}
			} else {
				first, second := mergeReceive(t, b), mergeReceive(t, b)
				if first.MessageID != "first" || second.Content != "second" ||
					first.Context.ReceivedAt.After(second.Context.ReceivedAt) {
					t.Fatalf("out of order: %+v, %+v", first, second)
				}
			}
		})
	}
}
