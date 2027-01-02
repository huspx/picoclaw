package agent

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/session"
)

func TestFeishuDeliveryBotRejectsControlsAndBusy(t *testing.T) {
	al, b := newThreadTestLoop(t, `{}`, &configuredStreamingProvider{})
	c := inboundCollector{loop: al, ctx: t.Context()}
	defer c.shutdown()
	for _, text := range []string{"/stop", "yes", "不同意", "approval 123 approve", "approval\t123\tyes"} {
		msg := feishuDeliveryMessage("office", text, "topic")
		msg.Context.BotSender = true
		done := make(chan struct{}, 1)
		msg.Context.BotDone = func() { done <- struct{}{} }
		msg.Context.BotAllowed = func() bool { return true }
		c.receive(msg)
		select {
		case <-done:
		default:
			t.Fatalf("%q was not rejected", text)
		}
	}
	msg := feishuDeliveryMessage("office", "ordinary", "topic")
	msg.Context.BotSender = true
	done := make(chan struct{}, 1)
	msg.Context.BotDone = func() { done <- struct{}{} }
	msg.Context.BotAllowed = func() bool { return true }
	target, err := al.resolveMessageTarget(msg)
	if err != nil {
		t.Fatal(err)
	}
	al.activeTurnStates.Store(target.sessionKey, &turnState{})
	defer al.activeTurnStates.Delete(target.sessionKey)
	c.receive(msg)
	select {
	case <-done:
	default:
		t.Fatal("busy bot message was not rejected")
	}
	select {
	case out := <-b.OutboundChan():
		t.Fatalf("rejection sent a reply: %+v", out)
	default:
	}
}

type botHistoryProbe struct {
	session.SessionStore
	reads atomic.Int32
}

func (s *botHistoryProbe) GetHistory(key string) []providers.Message {
	s.reads.Add(1)
	return s.SessionStore.GetHistory(key)
}

func (s *botHistoryProbe) GetSummary(key string) string {
	s.reads.Add(1)
	return s.SessionStore.GetSummary(key)
}

func TestFeishuDeliveryBotSkipsHistoryAndUsage(t *testing.T) {
	al, _ := newThreadTestLoop(t, `{}`, &configuredStreamingProvider{})
	msg := feishuDeliveryMessage("office", "bot question", "topic")
	msg.Context.BotSender = true
	target, err := al.resolveMessageTarget(msg)
	if err != nil {
		t.Fatal(err)
	}
	target.agent.Sessions.AddMessage(target.sessionKey, "user", "previous message")
	probe := &botHistoryProbe{SessionStore: target.agent.Sessions}
	target.agent.Sessions = probe
	delivery := newTurnDelivery(msg)
	answer, err := al.processRoutedMessage(t.Context(), msg, target, &delivery)
	if err != nil || answer == "" {
		t.Fatalf("expected a completed bot turn, got %q, %v", answer, err)
	}
	if probe.reads.Load() != 0 || delivery.msg.ContextUsage != nil {
		t.Fatalf("read user history %d times, usage = %+v", probe.reads.Load(), delivery.msg.ContextUsage)
	}
	if history := probe.SessionStore.GetHistory(
		target.sessionKey,
	); len(history) != 1 ||
		history[0].Content != "previous message" {
		t.Fatal("bot turn changed user history")
	}
}

func TestFeishuDeliveryBotTurnIsolatedAndRetainsRoute(t *testing.T) {
	entered := make(chan []providers.Message, 1)
	release := make(chan struct{})
	var calls atomic.Int32
	provider := &funcMockProvider{
		chat: func(ctx context.Context, msgs []providers.Message, defs []providers.ToolDefinition, _ string, _ map[string]any) (*providers.LLMResponse, error) {
			if calls.Add(1) == 1 {
				for _, def := range defs {
					if !botTestToolAllowed(def.Function.Name) {
						t.Errorf("unsafe tool exposed: %s", def.Function.Name)
					}
				}
			}
			entered <- append([]providers.Message(nil), msgs...)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return &providers.LLMResponse{Content: "bot answer"}, nil
		},
	}
	al, b := newThreadTestLoop(t, `{}`, provider)
	runThreadTestLoop(t, al)
	msg := feishuDeliveryMessage("office", "bot request", "topic")
	msg.SenderID, msg.Context.SenderID = "ou_bot", "ou_bot"
	msg.Context.BotSender = true
	done := make(chan struct{}, 1)
	msg.Context.BotDone = func() { done <- struct{}{} }
	msg.Context.BotAllowed = func() bool { return true }
	if err := b.PublishInbound(t.Context(), msg); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("bot turn did not start")
	}
	select {
	case <-done:
		t.Fatal("bot slot released while model was running")
	default:
	}
	user := feishuDeliveryMessage("office", "ordinary user message", "topic")
	if err := b.PublishInbound(t.Context(), user); err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-b.OutboundChan():
		if out.Context.MessageID != user.Context.MessageID {
			t.Fatalf("expected user queue receipt: %+v", out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("missing user queue receipt")
	}
	close(release)
	select {
	case out := <-b.OutboundChan():
		assertFeishuDeliveryTarget(t, out.Context, msg.Context)
		if !out.Context.BotSender || out.Context.SenderID != msg.Context.SenderID ||
			out.Context.MessageID != msg.Context.MessageID || out.Context.ChatType != "group" ||
			out.Context.ChatID != msg.Context.ChatID || out.Context.BotDone != nil ||
			out.Context.BotAllowed != nil || out.Content != "bot answer" {
			t.Fatalf("wrong bot reply: %+v", out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("missing bot reply")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("bot slot not released")
	}
	select {
	case msgs := <-entered:
		for _, m := range msgs {
			if strings.Contains(m.Content, "ordinary user message") {
				return
			}
		}
		t.Fatal("queued user turn lost its input")
	case <-time.After(5 * time.Second):
		t.Fatal("queued user turn did not start")
	}
}

func botTestToolAllowed(name string) bool {
	return name == "group_history" || name == "web_search"
}

func TestFeishuDeliveryBotRejectsPendingSteering(t *testing.T) {
	al, b := newThreadTestLoop(t, `{}`, &configuredStreamingProvider{})
	msg := feishuDeliveryMessage("office", "bot request", "topic")
	msg.Context.BotSender = true
	msg.Context.BotAllowed = func() bool { return true }
	done := make(chan struct{}, 1)
	msg.Context.BotDone = func() { done <- struct{}{} }
	target, err := al.resolveMessageTarget(msg)
	if err != nil {
		t.Fatal(err)
	}
	if err := al.enqueueSteeringMessageWithContext(target.sessionKey, target.agent.ID,
		providers.Message{Role: "user", Content: "previous input"}, &msg.Context); err != nil {
		t.Fatal(err)
	}
	c := inboundCollector{loop: al, ctx: t.Context()}
	c.receive(msg)
	select {
	case <-done:
	default:
		t.Fatal("bot message was not rejected behind steering")
	}
	if al.pendingSteeringCountForScope(target.sessionKey) != 1 {
		t.Fatal("queued user input was consumed")
	}
	select {
	case out := <-b.OutboundChan():
		t.Fatalf("queued rejection sent a reply: %+v", out)
	default:
	}
}

func TestFeishuDeliveryBotLeavesQuestionAndBatchUntouched(t *testing.T) {
	var input string
	provider := &funcMockProvider{
		chat: func(_ context.Context, msgs []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]any) (*providers.LLMResponse, error) {
			input = msgs[len(msgs)-1].Content
			return &providers.LLMResponse{Content: "answer"}, nil
		},
	}
	al, _ := newThreadTestLoop(t, `{}`, provider)
	msg := feishuDeliveryMessage("office", "2", "topic")
	msg.Context.BotSender = true
	target, err := al.resolveMessageTarget(msg)
	if err != nil {
		t.Fatal(err)
	}
	al.pendingQuestions.Store(target.sessionKey, pendingQuestion{
		Channel: msg.Channel, ChatID: msg.ChatID, CreatedAt: time.Now(),
	})
	al.batchInput.collecting[target.sessionKey] = true
	if _, err := al.processRoutedMessage(t.Context(), msg, target, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(input, "[Answer to previous question]") || !strings.Contains(input, "2") {
		t.Fatalf("bot input was rewritten as an answer: %q", input)
	}
	if _, ok := al.pendingQuestions.Load(target.sessionKey); !ok {
		t.Fatal("bot consumed the pending question")
	}
	if !al.batchInput.collecting[target.sessionKey] || len(al.batchInput.messages[target.sessionKey]) != 0 {
		t.Fatal("bot changed the pending manual batch")
	}
}

func TestFeishuDeliveryUserStopDoesNotLeakPastBotReservation(t *testing.T) {
	al, _ := newThreadTestLoop(t, `{}`, &configuredStreamingProvider{})
	user := feishuDeliveryMessage("office", "/stop", "topic")
	const key = "bot-reservation"
	ph := &turnState{turnID: makePendingTurnID(key, 1), botSender: true}
	al.activeTurnStates.Store(key, ph)
	defer al.releaseSessionTurnState(key, ph)
	if !al.tryHandleStopCommand(t.Context(), user, key) || !ph.hardAbortRequested() || al.takePendingStop(key) {
		t.Fatal("user stop did not cancel only the bot reservation")
	}
}

func TestFeishuDeliveryBotRechecksAuthorization(t *testing.T) {
	al, b := newThreadTestLoop(t, `{}`, &configuredStreamingProvider{})
	msg := feishuDeliveryMessage("office", "request", "topic")
	msg.Context.BotSender = true
	msg.Context.BotAllowed = func() bool { return false }
	done := make(chan struct{}, 1)
	msg.Context.BotDone = func() { done <- struct{}{} }
	c := inboundCollector{loop: al, ctx: t.Context()}
	c.receive(msg)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("revoked bot turn did not release its slot")
	}
	select {
	case out := <-b.OutboundChan():
		t.Fatalf("revoked turn sent a reply: %+v", out)
	default:
	}
}
