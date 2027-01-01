package agent

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/providers"
)

const mergeEnabledSettings = `{"inbound_merge":{"enabled":true}}`

func mergeReceipt(id string, at time.Time) bus.InboundMessage {
	msg := feishuDeliveryMessage("office", id, "thread_a")
	msg.Context.SpaceID = "tenant_a"
	msg.Context.ReceivedAt = at
	return msg
}

func TestInboundMergeDeadlineAndSources(t *testing.T) {
	al, _ := newThreadTestLoop(t, mergeEnabledSettings, &configuredStreamingProvider{})
	cfg := al.mergeSettings("office").InboundMerge
	start := time.Unix(100, 0)
	w := inboundWindow{}
	for i, text := range []string{"question", "screenshot", "logs", "more detail"} {
		msg := mergeReceipt(fmt.Sprintf("m%d", i), start.Add(time.Duration(i)*time.Second))
		msg.Content = text
		msg.MediaScope = "scope_" + msg.MessageID
		if i == 1 || i == 2 {
			msg.Media = []string{"media://" + text}
		}
		w.add(msg, cfg)
	}
	if got := w.deadline.Sub(start); got != 4500*time.Millisecond {
		t.Fatalf("quiet deadline %s", got)
	}
	msg := w.message()
	if msg.MessageID != "m0" || msg.Content != "question\nscreenshot\nlogs\nmore detail" ||
		!slices.Equal(msg.Media, []string{"media://screenshot", "media://logs"}) || len(msg.Context.Segments) != 4 {
		t.Fatalf("merged message = %+v", msg)
	}
	for i, s := range msg.Context.Segments {
		item := w.items[i]
		if s.MessageID != item.MessageID || s.SenderID != item.SenderID ||
			!s.ReceivedAt.Equal(item.Context.ReceivedAt) ||
			s.MediaScope != item.MediaScope ||
			!slices.Equal(msg.Media[s.MediaStart:s.MediaStart+s.MediaCount], item.Media) {
			t.Fatalf("misattributed segment %d: %+v", i, s)
		}
	}
	w.add(mergeReceipt("last", start.Add(4*time.Second)), cfg)
	if got := w.deadline.Sub(start); got != 5*time.Second {
		t.Fatalf("hard deadline %s", got)
	}
}

func TestInboundMergeSeparation(t *testing.T) {
	al, _ := newThreadTestLoop(t, mergeEnabledSettings, &configuredStreamingProvider{})
	start := time.Now()
	first := mergeReceipt("first", start)
	target, err := al.resolveMessageTarget(first)
	if err != nil {
		t.Fatal(err)
	}
	settings := al.mergeSettings(first.Channel)
	w := inboundWindow{target: target}
	w.add(first, settings.InboundMerge)
	next := mergeReceipt("next", start.Add(time.Second))
	if !al.canCollect(&next, target, settings) || !w.compatible(next, target) {
		t.Fatal("same user and topic should join")
	}
	for name, change := range map[string]func(*bus.InboundContext){
		"sender":    func(in *bus.InboundContext) { in.SenderID = "another" },
		"tenant":    func(in *bus.InboundContext) { in.SpaceID = "tenant_b" },
		"instance":  func(in *bus.InboundContext) { in.Channel = "other" },
		"topic":     func(in *bus.InboundContext) { in.TopicID = "other" },
		"chat":      func(in *bus.InboundContext) { in.ChatID = "other" },
		"new quote": func(in *bus.InboundContext) { in.ReplyToMessageID = "file" },
		"cutoff":    func(in *bus.InboundContext) { in.ReceivedAt = w.deadline },
	} {
		other := next
		change(&other.Context)
		if w.compatible(other, target) {
			t.Errorf("joined across %s", name)
		}
	}
	w.items[0].Context.ReplyToMessageID = "quoted"
	if !w.compatible(next, target) {
		t.Fatal("unquoted supplement lost")
	}
	next.Context.ReplyToMessageID = "quoted"
	if !w.compatible(next, target) {
		t.Fatal("same quote lost")
	}
	next.Context.ReplyToMessageID = "different"
	if w.compatible(next, target) {
		t.Fatal("changed quote joined")
	}
	for _, field := range []string{"queue_id", metadataKeyGroupAutoReply, "queue_restored"} {
		other := next
		other.Context.Raw = map[string]string{field: "true"}
		if al.canCollect(&other, target, settings) {
			t.Errorf("collected %s", field)
		}
	}
	root := feishuDeliveryMessage("office", "root", "")
	root.Context.SpaceID, root.Context.ReceivedAt = "tenant", start
	policy := &config.FeishuSettings{AutoTopicOnMention: true, InboundMerge: settings.InboundMerge}
	if al.canCollect(&root, target, policy) {
		t.Fatal("independent topic roots coalesced")
	}
	al.activeTurnStates.Store(target.sessionKey, &turnState{})
	defer al.activeTurnStates.Delete(target.sessionKey)
	if al.canCollect(&next, target, settings) {
		t.Fatal("busy session collected")
	}
}

func TestInboundMergeTenMessagesSubmitOneTurn(t *testing.T) {
	var calls []string
	provider := &funcMockProvider{
		chat: func(_ context.Context, msgs []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]any) (*providers.LLMResponse, error) {
			calls = append(calls, msgs[len(msgs)-1].Content)
			return &providers.LLMResponse{Content: "accepted"}, nil
		},
	}
	al, b := newThreadTestLoop(t, mergeEnabledSettings, provider)
	collector := inboundCollector{loop: al, ctx: t.Context()}
	defer collector.shutdown()
	now := time.Now()
	want := make([]string, 0, 10)
	for i := range 10 {
		id := fmt.Sprintf("piece_%d", i)
		want = append(want, id)
		collector.receive(mergeReceipt(id, now))
		if i < 9 && len(collector.windows) != 1 {
			t.Fatalf("submitted after %d inputs", i+1)
		}
	}
	if len(collector.windows) != 0 || collector.tick != nil {
		t.Fatal("count limit still waiting")
	}
	if text := expectThreadReply(t, b, mergeReceipt(want[0], now)); text != "accepted" {
		t.Fatalf("unexpected response %q", text)
	}
	if len(calls) != 1 || !strings.Contains(calls[0], strings.Join(want, "\n")) {
		t.Fatalf("model calls = %v", calls)
	}
}

func TestInboundMergeStopWinsAndQuestionIsNotConsumed(t *testing.T) {
	al, b := newThreadTestLoop(t, mergeEnabledSettings, &configuredStreamingProvider{})
	c := inboundCollector{loop: al, ctx: t.Context()}
	defer c.shutdown()
	first := mergeReceipt("first", time.Now())
	c.receive(first)
	target, err := al.resolveMessageTarget(first)
	if err != nil {
		t.Fatal(err)
	}
	w := c.windows[target.sessionKey]
	if w == nil {
		t.Fatal("missing window")
	}
	stop := mergeReceipt("stop", time.Time{})
	stop.Content = "/stop"
	other := stop
	other.SenderID, other.Context.SenderID = "other", "other"
	c.receive(other)
	expectThreadReply(t, b, other)
	if c.windows[target.sessionKey] != w {
		t.Fatal("another sender canceled input")
	}
	c.receive(stop)
	c.expire(w.deadline)
	expectThreadReply(t, b, stop)
	if len(c.windows) != 0 || c.tick != nil || al.getActiveTurnState(target.sessionKey) != nil {
		t.Fatal("canceled turn resumed")
	}
	al.pendingQuestions.Store(
		target.sessionKey,
		pendingQuestion{Channel: first.Channel, ChatID: first.ChatID, CreatedAt: time.Now()},
	)
	if !b.IsInboundControl(first.Context, "2") || !al.awaitingAnswer(target.sessionKey, &first.Context) {
		t.Fatal("question bypass consumed the answer")
	}
	if _, ok := al.takePendingQuestion(target.sessionKey, first.Channel, first.ChatID); !ok {
		t.Fatal("missing pending question")
	}
	al.pendingApprovals.put(
		&pendingApproval{id: "one", channel: first.Channel, chatID: first.ChatID, senderID: first.SenderID},
	)
	if !b.IsInboundControl(first.Context, "同意") || al.pendingApprovals.get("one") == nil {
		t.Fatal("approval not bypassed intact")
	}
}

func TestInboundMergeShutdownAndReplay(t *testing.T) {
	al, _ := newThreadTestLoop(t, mergeEnabledSettings, &configuredStreamingProvider{})
	path := filepath.Join(t.TempDir(), "pending.json")
	al.pendingInbound = newBusyQueue(path)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := inboundCollector{loop: al, ctx: ctx}
	first := mergeReceipt("first", time.Now())
	second := mergeReceipt("second", first.Context.ReceivedAt)
	second.Media = []string{"media://file"}
	c.receive(first)
	c.receive(second)
	cancel()
	c.shutdown()
	target, err := al.resolveMessageTarget(first)
	if err != nil {
		t.Fatal(err)
	}
	items := newBusyQueue(path).claimSession(target.sessionKey)
	if len(items) != 1 {
		t.Fatalf("persisted items %d", len(items))
	}
	msg := queuedPublishMessage(items[0], true)
	if msg.MessageID != first.MessageID || len(msg.Context.Segments) != 2 || msg.Context.Segments[1].MediaCount != 1 ||
		msg.Context.Raw["queue_id"] == "" || al.canCollect(&msg, target, al.mergeSettings(msg.Channel)) {
		t.Fatalf("restored batch %+v", msg)
	}
}

func TestInboundMergeManualBatchAndReload(t *testing.T) {
	al, b := newThreadTestLoop(t, mergeEnabledSettings, &configuredStreamingProvider{})
	runThreadTestLoop(t, al)
	msg := mergeReceipt("start", time.Time{})
	msg.Context.ChatType = "direct"
	msg.Content = "/batch"
	for _, text := range []string{"/batch", "manual", "/cancel"} {
		msg.Content = text
		if err := b.PublishInbound(t.Context(), msg); err != nil {
			t.Fatal(err)
		}
		if got := expectThreadReply(t, b, msg); got == "chat response" {
			t.Fatalf("manual input reached model: %s", text)
		}
	}
	msg.Content = "new input"
	msg.Context.ReceivedAt = time.Now()
	if err := b.PublishInbound(t.Context(), msg); err != nil {
		t.Fatal(err)
	}
	if err := al.FlushInboundMerge(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := expectThreadReply(t, b, msg); got != "chat response" {
		t.Fatalf("after flush = %q", got)
	}
}
