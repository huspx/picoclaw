package agent

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/providers"
)

// Return a new handle on each open so a regression to per-request streams
// cannot accidentally reuse the test double's state.
type turnStreamRecorder struct {
	opens    []*recordedTurnStream
	visible  bool
	finalErr error
}

type recordedTurnStream struct {
	recordingStreamer
	stages   []bus.StreamStage
	closed   []string
	visible  bool
	finalErr error
}

func (r *turnStreamRecorder) GetStreamer(context.Context, string, string, string) (bus.Streamer, bool) {
	s := &recordedTurnStream{visible: r.visible, finalErr: r.finalErr}
	r.opens = append(r.opens, s)
	return s, true
}

func (s *recordedTurnStream) Visible() bool { return s.visible && len(s.updates) != 0 }

func (s *recordedTurnStream) TryDiscardRound() bool {
	return !s.Visible()
}

func (s *recordedTurnStream) Stage(_ context.Context, stage bus.StreamStage) {
	s.stages = append(s.stages, stage)
}

func (s *recordedTurnStream) CloseTurn(ctx context.Context, reason string) error {
	s.closed = append(s.closed, reason)
	return ctx.Err()
}

func (s *recordedTurnStream) Finalize(ctx context.Context, content string) error {
	if err := s.recordingStreamer.Finalize(ctx, content); err != nil {
		return err
	}
	return s.finalErr
}

func newTurnStreamLoop(
	t *testing.T,
	recorder *turnStreamRecorder,
	provider *configuredStreamingProvider,
) (*AgentLoop, *bus.MessageBus) {
	t.Helper()
	cfg := newConfiguredStreamingTestConfig(t, true, true, nil)
	cfg.Agents.Defaults.MaxToolIterations = 20
	cfg.Agents.Defaults.ToolFeedback.Enabled = true
	cfg.Channels["office"] = &config.Channel{
		Type: "feishu", Enabled: true,
		Settings: config.RawNode(`{"streaming":{"enabled":true}}`),
	}
	if err := config.InitChannelList(cfg.Channels); err != nil {
		t.Fatal(err)
	}
	b := bus.NewMessageBus()
	b.SetStreamDelegate(recorder)
	al := NewAgentLoop(cfg, b, provider)
	t.Cleanup(al.Close)
	return al, b
}

func TestTurnStreamAcrossToolRounds(t *testing.T) {
	provider := &configuredStreamingProvider{}
	for i := range 15 {
		call := configuredStreamingCall{response: &providers.LLMResponse{ToolCalls: []providers.ToolCall{{
			ID: fmt.Sprintf("call-%d", i), Type: "function", Name: "tool_limit_test_tool",
			Arguments: map[string]any{"value": fmt.Sprintf("value-%d", i)},
		}}}}
		if i%2 == 0 {
			call.chunks = []string{"superseded candidate"}
		}
		provider.streamPlan = append(provider.streamPlan, call)
	}
	provider.streamPlan = append(provider.streamPlan, configuredStreamingCall{
		response: &providers.LLMResponse{Content: "final answer", ReasoningContent: "private reasoning"},
	})
	recorder := &turnStreamRecorder{}
	al, b := newTurnStreamLoop(t, recorder, provider)
	al.GetRegistry().GetDefaultAgent().Tools.Register(&toolLimitTestTool{})
	al.processMessageSync(t.Context(), testInboundMessage(bus.InboundMessage{
		Channel: "office", ChatID: "oc_chat", SenderID: "ou_user", Content: "work",
	}))
	if len(recorder.opens) != 1 || provider.streamCalls != 16 || provider.chatCalls != 0 {
		t.Fatalf(
			"opens=%d stream requests=%d ordinary requests=%d",
			len(recorder.opens),
			provider.streamCalls,
			provider.chatCalls,
		)
	}
	s := recorder.opens[0]
	if len(s.finalized) != 1 || s.finalized[0] != "final answer" || s.canceled != 0 || len(s.closed) != 0 {
		t.Fatalf("wrong completion: %+v", s)
	}
	var starts, ends int
	for _, stage := range s.stages {
		if stage.Tool != "" && stage.ShowTools {
			if stage.Done {
				ends++
			} else {
				starts++
			}
		}
	}
	if starts != 15 || ends != 15 || len(b.OutboundChan()) != 0 {
		t.Fatalf("starts=%d ends=%d extra messages=%d", starts, ends, len(b.OutboundChan()))
	}
}

func TestTurnStreamDeliveryOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name         string
		visible      bool
		providerErr  error
		finalErr     error
		wantError    bool
		wantOrdinary bool
	}{
		{name: "buffered chunk permits provider fallback", providerErr: errors.New("offline")},
		{name: "visible answer prevents retry", visible: true, providerErr: errors.New("offline"), wantError: true},
		{name: "rejected card permits one ordinary answer", finalErr: bus.ErrStreamFallback, wantOrdinary: true},
		{name: "unknown delivery prevents replay", finalErr: errors.New("outcome unknown"), wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &configuredStreamingProvider{streamPlan: []configuredStreamingCall{{
				chunks: []string{"candidate"}, err: tc.providerErr,
			}}}
			recorder := &turnStreamRecorder{visible: tc.visible, finalErr: tc.finalErr}
			al, b := newTurnStreamLoop(t, recorder, provider)
			opts := configuredStreamingProcessOptions("office")
			opts.SendResponse = true
			_, err := al.runAgentLoop(t.Context(), al.GetRegistry().GetDefaultAgent(), opts)
			if (err != nil) != tc.wantError || len(recorder.opens) != 1 || provider.streamCalls != 1 {
				t.Fatalf("err=%v opens=%d calls=%d", err, len(recorder.opens), provider.streamCalls)
			}
			s := recorder.opens[0]
			if tc.providerErr != nil && tc.visible {
				if provider.chatCalls != 0 || len(s.finalized) != 0 || len(s.closed) != 1 || s.closed[0] != "failed" {
					t.Fatalf("visible failure replayed or did not close: %+v", s)
				}
			} else if len(s.finalized) != 1 || len(s.closed) != 0 || (tc.providerErr != nil && s.finalized[0] != "chat response") {
				t.Fatalf("wrong completion: %+v", s)
			}
			if tc.wantOrdinary {
				select {
				case out := <-b.OutboundChan():
					if out.Content != "stream response" || out.TurnID == "" {
						t.Fatalf("unexpected fallback: %+v", out)
					}
				default:
					t.Fatal("missing ordinary fallback")
				}
			}
			if len(b.OutboundChan()) != 0 {
				t.Fatal("additional ordinary answer after stream")
			}
		})
	}
}

func TestTurnStreamClosesAfterHandledTool(t *testing.T) {
	provider := &configuredStreamingProvider{streamPlan: []configuredStreamingCall{{
		response: &providers.LLMResponse{ToolCalls: []providers.ToolCall{{
			ID: "call", Type: "function", Name: "handled_user_tool", Arguments: map[string]any{},
		}}},
	}}}
	recorder := &turnStreamRecorder{}
	al, b := newTurnStreamLoop(t, recorder, provider)
	al.GetRegistry().GetDefaultAgent().Tools.Register(&handledUserTool{})
	if got := runConfiguredStreamingTurn(t, al, "office"); got != "" || len(recorder.opens) != 1 {
		t.Fatalf("unexpected response %q, opens=%d", got, len(recorder.opens))
	}
	s := recorder.opens[0]
	if len(s.closed) != 1 || s.closed[0] != "handled" || len(s.finalized) != 0 || len(b.OutboundChan()) != 1 {
		t.Fatalf("unexpected managed delivery: %+v", s)
	}
	if out := <-b.OutboundChan(); out.Content != "Handled user output from tool." {
		t.Fatalf("unexpected tool output %q", out.Content)
	}
}
