//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/config"
)

func threadStreamInbound(id string) bus.InboundContext {
	return bus.InboundContext{ChatID: "oc_group", ChatType: "group", MessageID: id}
}

func threadStreamReplies(t *testing.T, requests []feishuTestRequest, target string, want int) {
	t.Helper()
	var messages []feishuTestRequest
	for _, req := range requests {
		if req.method == http.MethodPost && strings.HasPrefix(req.path, "/open-apis/im/v1/messages") {
			messages = append(messages, req)
		}
		if strings.HasPrefix(req.path, feishuCotAPIPath) {
			t.Fatalf("topic delivery attempted live protocol: %s", req.path)
		}
	}
	if len(messages) != want {
		t.Fatalf("message requests = %v, want %d replies", messages, want)
	}
	for _, req := range messages {
		if req.path != "/open-apis/im/v1/messages/"+target+"/reply" || req.body["reply_in_thread"] != true {
			t.Fatalf("message escaped target %s: %+v", target, req)
		}
	}
}

func threadStreamEvent(chat, root string) *larkim.EventMessage {
	return &larkim.EventMessage{ChatId: strPtr(chat), ThreadId: strPtr("omt_thread"), RootId: strPtr(root)}
}

func TestThreadStreamCardRoutingAndContinuation(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  config.FeishuSettings
		in   bus.InboundContext
	}{
		{"reply in thread", config.FeishuSettings{ReplyInThread: true}, threadStreamInbound("om_reply")},
		{"mentioned root", config.FeishuSettings{AutoTopicOnMention: true}, bus.InboundContext{ChatID: "oc_group", ChatType: "group", MessageID: "om_mention", Mentioned: true}},
		{"existing thread", config.FeishuSettings{AutoTopicOnMention: true}, bus.InboundContext{ChatID: "oc_group", ChatType: "group", MessageID: "om_followup", Raw: map[string]string{"thread_id": "omt_thread", "root_id": "om_root"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, url := newCardKitTestServer(t)
			tc.cfg.Streaming.Enabled = true
			tc.cfg.StepPushMode = "card"
			ch := newTestFeishuChannel(t, url, &tc.cfg)
			ctx := bus.WithStreamTarget(t.Context(), &tc.in)
			stream, err := ch.BeginStream(ctx, tc.in.ChatID)
			if err != nil {
				t.Fatal(err)
			}
			if err := stream.Finalize(ctx, strings.Repeat("长内容\n", 2600)); err != nil {
				t.Fatal(err)
			}
			var replies int
			var card, continuation bool
			for _, req := range h.snapshot() {
				if req.method == http.MethodPost && strings.HasPrefix(req.path, "/open-apis/im/v1/messages") {
					replies++
					card = card || req.body["msg_type"] == "interactive"
					continuation = continuation || req.body["msg_type"] == "text"
				}
			}
			if !card || !continuation {
				t.Fatalf("missing card or continuation: %+v", h.snapshot())
			}
			threadStreamReplies(t, h.snapshot(), tc.in.MessageID, replies)
		})
	}
}

func TestThreadStreamLiveFallbackSelection(t *testing.T) {
	for _, fallback := range []string{"", "card", "messages"} {
		t.Run("fallback="+fallback, func(t *testing.T) {
			h, url := newCardKitTestServer(t)
			ch := newTestFeishuChannel(t, url, &config.FeishuSettings{
				Streaming: config.StreamingConfig{
					Enabled: true,
				},
				StepPushMode:  "live",
				LiveFallback:  fallback,
				ReplyInThread: true,
			})
			in := threadStreamInbound("om_live")
			ctx := bus.WithStreamTarget(t.Context(), &in)
			stream, err := ch.BeginStream(ctx, in.ChatID)
			if fallback == "messages" {
				if err == nil || stream != nil {
					t.Fatalf("messages fallback opened stream: %v", err)
				}
				if len(h.snapshot()) != 0 {
					t.Fatalf("BeginStream sent requests: %+v", h.snapshot())
				}
				if _, err := ch.Send(
					t.Context(),
					bus.OutboundMessage{ChatID: in.ChatID, Context: in, Content: "ordinary answer"},
				); err != nil {
					t.Fatal(err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if err := stream.Finalize(ctx, "card answer"); err != nil {
					t.Fatal(err)
				}
				var card bool
				for _, req := range h.snapshot() {
					if req.path == "/open-apis/cardkit/v1/cards" {
						card = true
					}
				}
				if !card {
					t.Fatal("live topic did not select CardKit")
				}
			}
			threadStreamReplies(t, h.snapshot(), in.MessageID, 1)
		})
	}
}

func TestThreadStreamFrozenTargetsAcrossInstances(t *testing.T) {
	hA, urlA := newCardKitTestServer(t)
	hB, urlB := newCardKitTestServer(t)
	cfg := &config.FeishuSettings{
		Streaming:          config.StreamingConfig{Enabled: true},
		StepPushMode:       "card",
		AutoTopicOnMention: true,
	}
	a := newTestFeishuChannel(t, urlA, cfg)
	b := newTestFeishuChannel(t, urlB, cfg)
	inA := threadStreamInbound("om_a")
	inA.Raw = map[string]string{"thread_id": "omt_a", "root_id": "om_root_a"}
	inB := threadStreamInbound("om_b")
	inB.Raw = map[string]string{"thread_id": "omt_b", "root_id": "om_root_b"}
	ctxA := bus.WithStreamTarget(t.Context(), &inA)
	ctxB := bus.WithStreamTarget(t.Context(), &inB)
	inA.MessageID, inA.Raw["thread_id"], inA.Raw["root_id"] = "om_wrong_a", "omt_wrong", "om_wrong_root"
	inB.MessageID, inB.Raw["thread_id"], inB.Raw["root_id"] = "om_wrong_b", "omt_wrong", "om_wrong_root"
	streamA, err := a.BeginStream(ctxA, inA.ChatID)
	if err != nil {
		t.Fatal(err)
	}
	streamB, err := b.BeginStream(ctxB, inB.ChatID)
	if err != nil {
		t.Fatal(err)
	}
	a.lastInbound.Store("oc_group", inB)
	b.lastInbound.Store("oc_group", inA)
	if err := streamB.Finalize(ctxB, "answer b"); err != nil {
		t.Fatal(err)
	}
	if err := streamA.Finalize(ctxA, "answer a"); err != nil {
		t.Fatal(err)
	}
	threadStreamReplies(t, hA.snapshot(), "om_a", 1)
	threadStreamReplies(t, hB.snapshot(), "om_b", 1)
	for _, tc := range []struct {
		ch         *FeishuChannel
		chat, root string
		want       bool
	}{
		{a, "oc_group", "om_root_a", true},
		{b, "oc_group", "om_root_b", true},
		{a, "oc_group", "om_root_b", false},
		{b, "oc_group", "om_root_a", false},
		{a, "oc_other", "om_root_a", false},
		{b, "oc_other", "om_root_b", false},
		{a, "oc_group", "om_wrong_root", false},
		{b, "oc_group", "om_wrong_root", false},
	} {
		if got := tc.ch.autoTopicMention(threadStreamEvent(tc.chat, tc.root)); got != tc.want {
			t.Errorf("autoTopicMention(%s, %s) = %v, want %v", tc.chat, tc.root, got, tc.want)
		}
	}
}

func TestThreadStreamFailedReplyDoesNotRegisterRoot(t *testing.T) {
	for _, tc := range []struct{ name, response string }{
		{"rejected", `{"code":400,"msg":"no"}`},
		{"unconfirmed", `{"code":0,"data":{}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, url := newCardKitTestServer(t)
			h.fail = func(r *http.Request, _ map[string]any) string {
				if strings.HasSuffix(r.URL.Path, "/reply") {
					return tc.response
				}
				return ""
			}
			ch := newTestFeishuChannel(
				t,
				url,
				&config.FeishuSettings{
					Streaming:          config.StreamingConfig{Enabled: true},
					StepPushMode:       "card",
					AutoTopicOnMention: true,
				},
			)
			in := threadStreamInbound("om_failed")
			in.Mentioned = true
			ctx := bus.WithStreamTarget(t.Context(), &in)
			stream, err := ch.BeginStream(ctx, in.ChatID)
			if err != nil {
				t.Fatal(err)
			}
			if err := stream.Finalize(ctx, "answer"); err == nil {
				t.Fatal("failed reply reported success")
			}
			if ch.autoTopicMention(threadStreamEvent(in.ChatID, in.MessageID)) {
				t.Fatal("failed reply registered a root")
			}
			threadStreamReplies(t, h.snapshot(), in.MessageID, 1)
		})
	}
}

func TestMentionOpensThreadAndRoutesFollowUp(t *testing.T) {
	h, url := newCardKitTestServer(t)
	cfg := &config.FeishuSettings{
		Streaming:          config.StreamingConfig{Enabled: true},
		ReplyInThread:      true,
		AutoTopicOnMention: true,
	}
	ch := newTestFeishuChannel(t, url, cfg)
	messages := bus.NewMessageBus()
	defer messages.Close()
	ch.BaseChannel = channels.NewBaseChannel(
		"office",
		cfg,
		messages,
		nil,
		channels.WithGroupTrigger(config.GroupTriggerConfig{MentionOnly: true}),
	)
	ch.SetOwner(ch)
	ch.SetRunning(true)
	ch.botOpenID.Store("ou_bot")
	ch.bc = &config.Channel{}
	user := &larkim.EventSender{SenderId: &larkim.UserId{OpenId: strPtr("ou_alice")}}
	deliver := func(msg *larkim.EventMessage) bus.InboundContext {
		t.Helper()
		msg.ChatType = strPtr("group")
		msg.ChatId = strPtr("oc_group")
		msg.MessageType = strPtr(larkim.MsgTypeText)
		event := &larkim.P2MessageReceiveV1{Event: &larkim.P2MessageReceiveV1Data{Message: msg, Sender: user}}
		if err := ch.handleMessageReceive(t.Context(), event); err != nil {
			t.Fatal(err)
		}
		select {
		case in := <-messages.InboundChan():
			return in.Context
		default:
			t.Fatalf("group trigger dropped %s", *msg.MessageId)
			return bus.InboundContext{}
		}
	}
	first := deliver(&larkim.EventMessage{
		MessageId: strPtr("om_root"), Content: strPtr(`{"text":"@_user_1 question"}`),
		Mentions: []*larkim.MentionEvent{{Key: strPtr("@_user_1"), Id: &larkim.UserId{OpenId: strPtr("ou_bot")}}},
	})
	ctx := bus.WithStreamTarget(t.Context(), &first)
	stream, err := ch.BeginStream(ctx, first.ChatID)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Finalize(ctx, "first answer"); err != nil {
		t.Fatal(err)
	}
	threadStreamReplies(t, h.snapshot(), "om_root", 1)
	follow := deliver(&larkim.EventMessage{
		MessageId: strPtr("om_follow"), Content: strPtr(`{"text":"follow up"}`),
		RootId: strPtr("om_root"), ThreadId: strPtr("omt_root"),
	})
	if !follow.Mentioned || follow.TopicID != "omt_root" || follow.Channel != "office" {
		t.Fatalf("follow-up lost its thread: %+v", follow)
	}
	start := len(h.snapshot())
	if _, err := ch.Send(
		t.Context(),
		bus.OutboundMessage{ChatID: follow.ChatID, Context: follow, Content: "next answer"},
	); err != nil {
		t.Fatal(err)
	}
	threadStreamReplies(t, h.snapshot()[start:], "om_follow", 1)
}

func TestThreadToolFeedbackOnlyEditsItsOwnMessage(t *testing.T) {
	h, url := newCardKitTestServer(t)
	ch := newTestFeishuChannel(t, url, &config.FeishuSettings{AutoTopicOnMention: true})
	defer ch.progress.StopAll()
	in := threadStreamInbound("om_a")
	in.TopicID = "omt_a"
	in.Raw = map[string]string{"message_kind": "tool_feedback"}
	if _, err := ch.Send(
		t.Context(),
		bus.OutboundMessage{ChatID: in.ChatID, Context: in, Content: "running"},
	); err != nil {
		t.Fatal(err)
	}
	other := threadStreamInbound("om_b")
	other.TopicID = "omt_b"
	if _, err := ch.Send(
		t.Context(),
		bus.OutboundMessage{ChatID: other.ChatID, Context: other, Content: "answer b"},
	); err != nil {
		t.Fatal(err)
	}
	in.Raw = nil
	if _, err := ch.Send(
		t.Context(),
		bus.OutboundMessage{ChatID: in.ChatID, Context: in, Content: "answer a"},
	); err != nil {
		t.Fatal(err)
	}
	requests := h.snapshot()
	if len(requests) != 3 || requests[2].method != http.MethodPatch ||
		requests[2].path != "/open-apis/im/v1/messages/msg1" {
		t.Fatalf("expected two independent sends and one edit: %+v", requests)
	}
	threadStreamReplies(t, requests[:1], "om_a", 1)
	threadStreamReplies(t, requests[1:2], "om_b", 1)
}

func TestInterleavedThreadStreamsKeepTargetsOnCardFailure(t *testing.T) {
	h, url := newCardKitTestServer(t)
	ch := newTestFeishuChannel(t, url, &config.FeishuSettings{
		Streaming: config.StreamingConfig{Enabled: true}, StepPushMode: "card", AutoTopicOnMention: true,
	})
	a, b := threadStreamInbound("om_a"), threadStreamInbound("om_b")
	a.TopicID, b.TopicID = "omt_a", "omt_b"
	ctxA := bus.WithStreamTarget(t.Context(), &a)
	ctxB := bus.WithStreamTarget(t.Context(), &b)
	streamA, err := ch.BeginStream(ctxA, a.ChatID)
	if err != nil {
		t.Fatal(err)
	}
	streamB, err := ch.BeginStream(ctxB, b.ChatID)
	if err != nil {
		t.Fatal(err)
	}
	if err := streamB.Finalize(ctxB, "answer b"); err != nil {
		t.Fatal(err)
	}
	threadStreamReplies(t, h.snapshot(), b.MessageID, 1)
	h.mu.Lock()
	h.fail = func(r *http.Request, _ map[string]any) string {
		if r.URL.Path == "/open-apis/cardkit/v1/cards" {
			return `{"code":400}`
		}
		return ""
	}
	h.mu.Unlock()
	start := len(h.snapshot())
	if err := streamA.Finalize(ctxA, "answer a"); !errors.Is(err, bus.ErrStreamFallback) {
		t.Fatalf("expected ordinary fallback, got %v", err)
	}
	if _, err := ch.Send(ctxA, bus.OutboundMessage{ChatID: a.ChatID, Context: a, Content: "answer a"}); err != nil {
		t.Fatal(err)
	}
	threadStreamReplies(t, h.snapshot()[start:], a.MessageID, 1)
}

func TestThreadStreamOrdinaryFallbackDoesNotUseAnotherTopic(t *testing.T) {
	h, url := newCardKitTestServer(t)
	ch := newTestFeishuChannel(
		t,
		url,
		&config.FeishuSettings{
			Streaming:          config.StreamingConfig{Enabled: true},
			StepPushMode:       "live",
			LiveFallback:       "messages",
			AutoTopicOnMention: true,
		},
	)
	in := threadStreamInbound("om_original")
	in.Raw = map[string]string{"thread_id": "omt_original", "root_id": "om_original_root"}
	ctx := bus.WithStreamTarget(t.Context(), &in)
	if stream, err := ch.BeginStream(ctx, in.ChatID); err == nil || stream != nil {
		t.Fatalf("unexpected stream: %v", err)
	}
	ch.lastInbound.Store(
		in.ChatID,
		bus.InboundContext{ChatID: in.ChatID, ChatType: "group", MessageID: "om_other", Mentioned: true},
	)
	if _, err := ch.Send(
		t.Context(),
		bus.OutboundMessage{ChatID: in.ChatID, Context: in, Content: "fallback"},
	); err != nil {
		t.Fatal(err)
	}
	threadStreamReplies(t, h.snapshot(), in.MessageID, 1)
	if !ch.autoTopicMention(threadStreamEvent(in.ChatID, "om_original_root")) ||
		ch.autoTopicMention(threadStreamEvent(in.ChatID, "om_other")) {
		t.Fatal("fallback registered the wrong root")
	}
}
