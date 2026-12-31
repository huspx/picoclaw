package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/providers"
)

func progressCall(i int) providers.ToolCall {
	return providers.ToolCall{
		ID: fmt.Sprintf("progress-%d", i), Type: "function", Name: "message",
		Arguments: map[string]any{"content": fmt.Sprintf("phase %d", i), "purpose": "progress"},
	}
}

func taskProgressConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg := newConfiguredStreamingTestConfig(t, true, true, nil)
	cfg.Agents.Defaults.MaxToolIterations = 12
	cfg.Agents.Defaults.ToolFeedback.Enabled = true
	cfg.Tools.Message.Enabled = true
	cfg.Channels["office"] = &config.Channel{
		Type: config.ChannelFeishu, Enabled: true,
		Settings: config.RawNode(`{"streaming":{"enabled":true},"step_push_mode":"card"}`),
	}
	if err := config.InitChannelList(cfg.Channels); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestFeishuMessageProgressDoesNotClaimFinal(t *testing.T) {
	for _, surface := range []bool{true, false} {
		t.Run(fmt.Sprintf("progress display %t", surface), func(t *testing.T) {
			cfg := taskProgressConfig(t)
			b := bus.NewMessageBus()
			recorder := &turnStreamRecorder{}
			if surface {
				b.SetStreamDelegate(recorder)
			}
			provider := &progressProvider{surface: surface}
			al := NewAgentLoop(cfg, b, provider)
			t.Cleanup(al.Close)
			cm := &recordingChannelManager{}
			al.channelManager = cm
			al.processMessageSync(t.Context(), testInboundMessage(bus.InboundMessage{
				Channel: "office", SenderID: "sender", ChatID: "chat", MessageID: "om_turn", Content: "work",
			}))
			if provider.calls != 8 || !provider.hasHint || len(cm.confirmed) != 0 || !provider.honestReceipts {
				t.Fatalf(
					"model calls=%d, hint=%t, independent sends=%d, receipts=%t",
					provider.calls,
					provider.hasHint,
					len(cm.confirmed),
					provider.honestReceipts,
				)
			}
			if !surface {
				if len(b.OutboundChan()) != 1 {
					t.Fatalf("expected only one ordinary reply, got %d", len(b.OutboundChan()))
				}
				if got := <-b.OutboundChan(); got.Content != "phase 7" ||
					got.Context.Raw[metadataKeyOutboundKind] != outboundKindFinal {
					t.Fatalf("wrong ordinary delivery: %+v", got)
				}
				return
			}
			if len(recorder.opens) != 1 || len(b.OutboundChan()) != 0 {
				t.Fatal("progress escaped the single turn display")
			}
			s := recorder.opens[0]
			count := 0
			for _, stage := range s.stages {
				if stage.Progress != "" {
					count++
				}
				if stage.Tool == "message" {
					t.Fatal("progress itself produced an extra tool step")
				}
			}
			if count != 7 || len(s.finalized) != 1 || s.finalized[0] != "phase 7" {
				t.Fatalf("progress=%d, final=%v", count, s.finalized)
			}
		})
	}
}

type progressProvider struct {
	configuredStreamingProvider
	calls                            int
	surface, hasHint, honestReceipts bool
}

func (p *progressProvider) next(messages []providers.Message) (*providers.LLMResponse, error) {
	p.calls++
	if p.calls == 1 {
		p.honestReceipts = true
		for _, msg := range messages {
			if msg.Role == "system" && strings.Contains(msg.Content, "purpose=progress") {
				p.hasHint = true
			}
		}
	} else {
		found := false
		for _, msg := range messages {
			if msg.Role == "tool" && msg.ToolCallID == fmt.Sprintf("progress-%d", p.calls-1) {
				found = strings.Contains(msg.Content, "no separate message") &&
					(strings.Contains(msg.Content, "recorded") != p.surface)
			}
		}
		p.honestReceipts = p.honestReceipts && found
	}
	if p.calls <= 7 {
		return &providers.LLMResponse{ToolCalls: []providers.ToolCall{progressCall(p.calls)}}, nil
	}
	return &providers.LLMResponse{Content: "phase 7"}, nil
}

func (p *progressProvider) Chat(
	_ context.Context,
	messages []providers.Message,
	_ []providers.ToolDefinition,
	_ string,
	_ map[string]any,
) (*providers.LLMResponse, error) {
	return p.next(messages)
}

func (p *progressProvider) ChatStreamEvents(
	_ context.Context,
	messages []providers.Message,
	_ []providers.ToolDefinition,
	_ string,
	_ map[string]any,
	_ func(providers.StreamChunk),
) (*providers.LLMResponse, error) {
	return p.next(messages)
}

type progressTestManager struct {
	recordingChannelManager
	channel *ordinaryProgressChannel
}

func (m *progressTestManager) GetChannel(name string) (channels.Channel, bool) {
	return m.channel, name == "office"
}

type ordinaryProgressChannel struct {
	fakeChannel
	bus.TurnProgress
	target bus.InboundContext
}

func (c *ordinaryProgressChannel) BeginTaskProgress(ctx context.Context, _ time.Time) bus.TurnProgress {
	c.target = bus.StreamTarget(ctx)
	return c.TurnProgress
}

func TestFeishuProgressWithoutModelStreaming(t *testing.T) {
	cfg := taskProgressConfig(t)
	cfg.ModelList[0].Streaming.Enabled = false
	cfg.Channels["office"] = &config.Channel{
		Type: config.ChannelFeishu, Enabled: true,
		Settings: config.RawNode(`{"step_push_mode":"messages","messages_progress":true}`),
	}
	if err := config.InitChannelList(cfg.Channels); err != nil {
		t.Fatal(err)
	}
	b := bus.NewMessageBus()
	provider := &configuredStreamingChatOnlyProvider{}
	al := NewAgentLoop(cfg, b, provider)
	t.Cleanup(al.Close)
	view := &recordedTurnStream{}
	ch := &ordinaryProgressChannel{TurnProgress: struct{ bus.TurnProgress }{view}}
	al.channelManager = &progressTestManager{channel: ch}
	al.processMessageSync(t.Context(), testInboundMessage(bus.InboundMessage{
		Channel: "office", SenderID: "sender", ChatID: "chat", MessageID: "om_plain", Content: "work",
	}))
	if ch.target.MessageID != "om_plain" || provider.chatCalls != 1 || len(view.finalized) != 1 ||
		view.finalized[0] != "chat only" ||
		len(b.OutboundChan()) != 0 {
		t.Fatalf(
			"target=%+v, calls=%d, final=%v, extra=%d",
			ch.target,
			provider.chatCalls,
			view.finalized,
			len(b.OutboundChan()),
		)
	}
}

type failedProgressProvider struct{ configuredStreamingProvider }

func (p *failedProgressProvider) Chat(
	context.Context,
	[]providers.Message,
	[]providers.ToolDefinition,
	string,
	map[string]any,
) (*providers.LLMResponse, error) {
	return nil, errors.New("provider refused request")
}

type failureReceiptProgress struct {
	recordedTurnStream
	visible  bool
	closeErr error
}

func (s *failureReceiptProgress) Visible() bool { return s.visible }

func (s *failureReceiptProgress) CloseTurn(_ context.Context, reason string) error {
	s.closed = append(s.closed, reason)
	return s.closeErr
}

func TestProgressFailurePublishesOnlyWhenNotVisible(t *testing.T) {
	for _, tc := range []struct {
		name      string
		visible   bool
		closeErr  error
		wantReply bool
	}{
		{name: "accepted", visible: true},
		{name: "unknown", visible: true, closeErr: channels.ErrOutcomeUnknown},
		{name: "rejected", closeErr: errors.New("edit rejected"), wantReply: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := taskProgressConfig(t)
			cfg.ModelList[0].Streaming.Enabled = false
			cfg.Channels["office"] = &config.Channel{
				Type: config.ChannelFeishu, Enabled: true,
				Settings: config.RawNode(`{"step_push_mode":"messages","messages_progress":true}`),
			}
			if err := config.InitChannelList(cfg.Channels); err != nil {
				t.Fatal(err)
			}
			b := bus.NewMessageBus()
			al := NewAgentLoop(cfg, b, &failedProgressProvider{})
			t.Cleanup(al.Close)
			view := &failureReceiptProgress{visible: tc.visible, closeErr: tc.closeErr}
			ch := &ordinaryProgressChannel{TurnProgress: view}
			al.channelManager = &progressTestManager{channel: ch}
			al.processMessageSync(t.Context(), testInboundMessage(bus.InboundMessage{
				Context: bus.InboundContext{
					Channel: "office", SenderID: "sender", ChatID: "chat", ChatType: "group",
					MessageID: "om_error", TopicID: "thread_a", Mentioned: true,
					Raw: map[string]string{"thread_id": "thread_a", "root_id": "root_a"},
				},
				Content: "work",
			}))
			if len(view.closed) != 1 || view.closed[0] != "failed" {
				t.Fatalf("progress close reasons: %v", view.closed)
			}
			wantReplies := 0
			if tc.wantReply {
				wantReplies = 1
			}
			if got := len(b.OutboundChan()); got != wantReplies {
				t.Fatalf("queued errors=%d, want %d", got, wantReplies)
			}
			if tc.wantReply {
				out := <-b.OutboundChan()
				if out.Content == "" || out.Context.ChatID != "chat" || out.Context.ChatType != "group" ||
					out.Context.MessageID != "om_error" || out.Context.TopicID != "thread_a" || !out.Context.Mentioned ||
					out.Context.Raw["thread_id"] != "thread_a" || out.Context.Raw["root_id"] != "root_a" {
					t.Fatalf("unexpected error reply: %+v", out)
				}
			}
		})
	}
}

func TestProgressAlongsideHandledToolDoesNotRequestMoreText(t *testing.T) {
	b := bus.NewMessageBus()
	recorder := &turnStreamRecorder{}
	b.SetStreamDelegate(recorder)
	provider := &configuredStreamingProvider{
		streamPlan: []configuredStreamingCall{{response: &providers.LLMResponse{ToolCalls: []providers.ToolCall{
			progressCall(1), {ID: "handled", Type: "function", Name: "handled_user_tool", Arguments: map[string]any{}},
		}}}},
	}
	al := NewAgentLoop(taskProgressConfig(t), b, provider)
	t.Cleanup(al.Close)
	al.GetRegistry().GetDefaultAgent().Tools.Register(&handledUserTool{})
	if answer := runConfiguredStreamingTurn(
		t,
		al,
		"office",
	); answer != "" || provider.streamCalls != 1 ||
		len(b.OutboundChan()) != 1 {
		t.Fatalf("answer=%q calls=%d queued=%d", answer, provider.streamCalls, len(b.OutboundChan()))
	}
	if out := <-b.OutboundChan(); out.Content != "Handled user output from tool." {
		t.Fatalf("unexpected user output: %s", out.Content)
	}
}
