package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	runtimeevents "github.com/sipeed/picoclaw/pkg/events"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/session"
)

func TestTurnStreamSaveFailureDelivery(t *testing.T) {
	for _, tc := range []struct {
		name      string
		finalErr  error
		gateway   bool
		wantErr   bool
		wantReply bool
	}{
		{name: "gateway fallback", finalErr: bus.ErrStreamFallback, gateway: true, wantReply: true},
		{name: "send response fallback", finalErr: bus.ErrStreamFallback, wantReply: true},
		{name: "gateway delivered", gateway: true},
		{name: "send response delivered"},
		{name: "gateway unknown", finalErr: errors.New("outcome unknown"), gateway: true, wantErr: true},
		{name: "send response unknown", finalErr: errors.New("outcome unknown"), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &turnStreamRecorder{finalErr: tc.finalErr}
			al, b := newTurnStreamLoop(t, recorder, &configuredStreamingProvider{})
			agent := al.GetRegistry().GetDefaultAgent()
			agent.Sessions = &saveFailingSessionStore{
				SessionStore: session.NewSessionManager(""),
				err:          errors.New("save failed"),
			}
			events, closeEvents := subscribeRuntimeEventsForTest(t, al, 16, runtimeevents.KindAgentError)
			defer closeEvents()
			opts := configuredStreamingProcessOptions("office")
			opts.NoHistory = false
			var delivery turnDelivery
			if tc.gateway {
				opts.delivery = &delivery
			} else {
				opts.SendResponse = true
			}
			response, err := al.runAgentLoop(t.Context(), agent, opts)
			if (err != nil) != tc.wantErr {
				t.Fatalf("response=%q err=%v", response, err)
			}
			if !tc.wantErr && response != "stream response" {
				t.Fatalf("response=%q", response)
			}
			if tc.gateway && !tc.wantErr {
				if delivery.handled == tc.wantReply {
					t.Fatalf("unexpected gateway delivery: %+v", delivery)
				}
				if tc.wantReply {
					al.publishTurnReply(t.Context(), delivery, response)
				}
			}
			if tc.wantReply {
				select {
				case out := <-b.OutboundChan():
					if out.Content != "stream response" {
						t.Fatalf("reply=%q", out.Content)
					}
				default:
					t.Fatal("missing fallback reply")
				}
			}
			if len(b.OutboundChan()) != 0 {
				t.Fatal("unexpected extra reply")
			}
			if len(recorder.opens) != 1 || len(recorder.opens[0].finalized) != 1 {
				t.Fatalf("unexpected stream completion: %+v", recorder.opens)
			}
			waitForRuntimeEvent(t, events, time.Second, func(evt runtimeevents.Event) bool {
				payload, ok := evt.Payload.(ErrorPayload)
				return ok && payload.Stage == "session_save"
			})
		})
	}
}

type retryStopProvider struct{ configuredStreamingProvider }

func (p *retryStopProvider) Chat(
	context.Context,
	[]providers.Message,
	[]providers.ToolDefinition,
	string,
	map[string]any,
) (*providers.LLMResponse, error) {
	return nil, errors.New("connection reset")
}

func TestTurnStreamStopDuringRetryBackoff(t *testing.T) {
	recorder := &turnStreamRecorder{}
	al, b := newTurnStreamLoop(t, recorder, &configuredStreamingProvider{})
	agent := al.GetRegistry().GetDefaultAgent()
	agent.Provider = &retryStopProvider{configuredStreamingProvider: configuredStreamingProvider{
		streamPlan: []configuredStreamingCall{{err: errors.New("connection reset")}},
	}}
	agent.CandidateProviders = nil
	al.cfg.Agents.Defaults.LLMRetryBackoffSecs = 60
	events, closeEvents := subscribeRuntimeEventsForTest(t, al, 16, runtimeevents.KindAgentLLMRetry)
	defer closeEvents()
	opts := configuredStreamingProcessOptions("office")
	opts.SendResponse = true
	type result struct {
		response string
		err      error
	}
	done := make(chan result, 1)
	go func() {
		response, err := al.runAgentLoop(t.Context(), agent, opts)
		done <- result{response, err}
	}()
	waitForRuntimeEvent(t, events, 5*time.Second, func(runtimeevents.Event) bool { return true })
	stop, err := al.stopActiveTurnForSession(opts.SessionKey)
	if err != nil || !stop.Stopped {
		t.Fatalf("stop=%+v err=%v", stop, err)
	}
	select {
	case got := <-done:
		if got.err != nil || got.response != "" {
			t.Fatalf("response=%q err=%v", got.response, got.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("turn did not stop")
	}
	if len(recorder.opens) != 1 || len(recorder.opens[0].closed) != 1 || recorder.opens[0].closed[0] != "stopped" ||
		len(recorder.opens[0].finalized) != 0 {
		t.Fatalf("unexpected stream outcome: %+v", recorder.opens)
	}
	if len(b.OutboundChan()) != 0 {
		t.Fatal("stop published a default answer")
	}
}
