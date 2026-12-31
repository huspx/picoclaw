package agent

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/commands"
	"github.com/sipeed/picoclaw/pkg/config"
	runtimeevents "github.com/sipeed/picoclaw/pkg/events"
	"github.com/sipeed/picoclaw/pkg/providers"
)

// Return a new handle on each open so a regression to per-request streams
// cannot accidentally reuse the test double's state.
type turnStreamRecorder struct {
	opens           []*recordedTurnStream
	visible         bool
	finalErr        error
	finalizeStarted chan struct{}
	finalizeRelease <-chan struct{}
	targets         []bus.InboundContext
}

type recordedTurnStream struct {
	recordingStreamer
	stages          []bus.StreamStage
	closed          []string
	visible         bool
	finalErr        error
	finalizeStarted chan struct{}
	finalizeRelease <-chan struct{}
}

func (r *turnStreamRecorder) GetStreamer(ctx context.Context, _ string, _ string, _ string) (bus.Streamer, bool) {
	r.targets = append(r.targets, bus.StreamTarget(ctx))
	s := &recordedTurnStream{
		visible: r.visible, finalErr: r.finalErr,
		finalizeStarted: r.finalizeStarted, finalizeRelease: r.finalizeRelease,
	}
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
	if s.finalizeStarted != nil {
		close(s.finalizeStarted)
		<-s.finalizeRelease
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

func TestTurnStreamStopAfterHandoff(t *testing.T) {
	al, _ := newTurnStreamLoop(t, &turnStreamRecorder{}, &configuredStreamingProvider{})
	ts := &turnState{turnID: "turn-handoff", sessionKey: "office:handoff", phase: TurnPhaseFinalizing}
	al.registerActiveTurn(ts)
	defer al.clearActiveTurn(ts)
	if !ts.commitStreamHandoff() {
		t.Fatal("unexpected cancellation before handoff")
	}
	result, err := al.stopActiveTurnForSession(ts.sessionKey)
	if err != nil || result.Stopped || ts.hardAbortRequested() || ts.isFinished.Load() {
		t.Fatalf("late stop reported success or rolled back a committed turn: %+v, %v", result, err)
	}
	if err = al.enqueueSteeringMessage(
		ts.sessionKey,
		"main",
		providers.Message{Role: "user", Content: "next"},
	); err != nil {
		t.Fatal(err)
	}
	result, err = al.stopActiveTurnForSession(ts.sessionKey)
	if err != nil || result.Stopped || !result.QueueCleared || al.pendingSteeringCountForScope(ts.sessionKey) != 0 {
		t.Fatalf("late stop should only clear the queue: %+v, %v", result, err)
	}
	if got := commands.FormatStopReplyForLanguage(result, "zh"); got != "已清空排队消息，没有可停止的活动任务。" {
		t.Fatalf("misleading stop reply: %q", got)
	}
}

type stopAtSummary struct {
	ContextManager
	al     *AgentLoop
	result commands.StopResult
	err    error
	called bool
}

func (m *stopAtSummary) Compact(ctx context.Context, req *CompactRequest) error {
	if req.Reason == ContextCompressReasonSummarize {
		m.called = true
		m.result, m.err = m.al.stopActiveTurnForSession(req.SessionKey)
		return m.err
	}
	return m.ContextManager.Compact(ctx, req)
}

func TestTurnStreamStopWhenSummaryStarts(t *testing.T) {
	al, _ := newTurnStreamLoop(t, &turnStreamRecorder{finalErr: bus.ErrStreamFallback}, &configuredStreamingProvider{})
	cm := &stopAtSummary{ContextManager: al.contextManager, al: al}
	al.contextManager = cm
	opts := configuredStreamingProcessOptions("office")
	opts.NoHistory, opts.EnableSummary = false, true
	opts.delivery = &turnDelivery{}
	agent := al.GetRegistry().GetDefaultAgent()
	answer, err := al.runAgentLoop(t.Context(), agent, opts)
	if err != nil || !cm.called || cm.err != nil || cm.result.Stopped || answer != "stream response" {
		t.Fatalf("summary observed an uncommitted answer: %q, %v, stop=%+v, %v", answer, err, cm.result, cm.err)
	}
	history := agent.Sessions.GetHistory(opts.SessionKey)
	if len(history) == 0 || history[len(history)-1].Content != answer {
		t.Fatal("late stop rolled back the history handed to summarization")
	}
}

func TestTurnStreamStopDuringFinalize(t *testing.T) {
	for _, gateway := range []bool{true, false} {
		name := "send response"
		if gateway {
			name = "gateway"
		}
		t.Run(name, func(t *testing.T) {
			started := make(chan struct{})
			release := make(chan struct{})
			defer close(release)
			recorder := &turnStreamRecorder{
				finalErr: bus.ErrStreamFallback, finalizeStarted: started, finalizeRelease: release,
			}
			al, b := newTurnStreamLoop(t, recorder, &configuredStreamingProvider{})
			agent := al.GetRegistry().GetDefaultAgent()
			opts := configuredStreamingProcessOptions("office")
			opts.NoHistory = false
			var delivery turnDelivery
			if gateway {
				opts.delivery = &delivery
			} else {
				opts.SendResponse = true
			}
			agent.Sessions.SetHistory(opts.SessionKey, []providers.Message{
				{Role: "user", Content: "before"},
				{Role: "assistant", Content: "previous answer"},
			})
			originalHistory := agent.Sessions.GetHistory(opts.SessionKey)
			events, closeEvents := subscribeRuntimeEventsForTest(t, al, 16, runtimeevents.KindAgentTurnEnd)
			defer closeEvents()
			type result struct {
				response string
				err      error
			}
			done := make(chan result, 1)
			go func() {
				response, err := al.runAgentLoop(t.Context(), agent, opts)
				done <- result{response, err}
			}()
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("timeout waiting for stream finalization")
			}
			ts := al.getActiveTurnState(opts.SessionKey)
			if ts == nil {
				t.Fatal("missing active turn")
			}
			if !al.tryHandleStopCommand(t.Context(), testInboundMessage(bus.InboundMessage{
				Channel: "office", ChatID: "session-1", SenderID: "ou_user", Content: "/stop",
			}), opts.SessionKey) {
				t.Fatal("stop command was not handled")
			}
			select {
			case out := <-b.OutboundChan():
				want := commands.FormatStopReplyForLanguage(commands.StopResult{
					Stopped: true, TaskName: opts.UserMessage,
				}, al.botLanguage())
				if out.Content != want {
					t.Fatalf("stop reply = %q, want %q", out.Content, want)
				}
			case <-time.After(time.Second):
				t.Fatal("missing successful stop reply")
			}
			release <- struct{}{}
			select {
			case got := <-done:
				if got.err != nil || got.response != "" {
					t.Fatalf("response=%q err=%v", got.response, got.err)
				}
				if gateway {
					al.publishTurnReply(t.Context(), delivery, got.response)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("timeout waiting for stopped turn")
			}
			if got := agent.Sessions.GetHistory(opts.SessionKey); !reflect.DeepEqual(got, originalHistory) {
				t.Fatalf("history after stop = %#v, want %#v", got, originalHistory)
			}
			if len(b.OutboundChan()) != 0 {
				t.Fatal("stopped turn queued an ordinary answer")
			}
			if got := ts.snapshot().Phase; got != TurnPhaseAborted {
				t.Fatalf("turn phase = %v, want aborted", got)
			}
			evt := waitForRuntimeEvent(t, events, time.Second, func(runtimeevents.Event) bool { return true })
			payload, ok := evt.Payload.(TurnEndPayload)
			if !ok || payload.Status != TurnEndStatusAborted || payload.FinalContent != "" ||
				payload.FinalContentLen != 0 {
				t.Fatalf("turn end payload = %#v", evt.Payload)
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
