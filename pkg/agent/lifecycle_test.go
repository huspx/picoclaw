package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/providers"
)

func TestAgentLoop_RunDrainsTrackedTurnWorkersBeforeReturn(t *testing.T) {
	workspace := t.TempDir()
	cfg := &config.Config{
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Workspace:         workspace,
				ModelName:         "test-model",
				MaxTokens:         4096,
				MaxToolIterations: 10,
			},
		},
	}
	al := NewAgentLoop(cfg, bus.NewMessageBus(), &simpleMockProvider{response: "ok"})
	t.Cleanup(al.Close)

	workerDone := make(chan struct{})
	releaseWorker := make(chan struct{})
	if !al.goTracked(trackedTurnWorker, func() {
		<-releaseWorker
		if err := al.RecordLastChannel("test:chat"); err != nil {
			t.Errorf("RecordLastChannel() error = %v", err)
		}
		close(workerDone)
	}) {
		t.Fatal("goTracked() rejected the turn worker")
	}

	runCtx, cancelRun := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- al.Run(runCtx) }()

	deadline := time.Now().Add(2 * time.Second)
	for !al.running.Load() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for Run to start")
		}
		time.Sleep(time.Millisecond)
	}
	cancelRun()

	// Release the worker only after Run is asked to stop; Run must not return
	// or let t.TempDir cleanup race with the state write.
	go func() {
		time.Sleep(50 * time.Millisecond)
		close(releaseWorker)
	}()

	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Run to drain workers")
	}

	select {
	case <-workerDone:
	default:
		t.Fatal("Run returned before the tracked turn worker finished")
	}
	if _, err := os.Stat(filepath.Join(workspace, "state", "state.json")); err != nil {
		t.Fatalf("state.json was not written before Run returned: %v", err)
	}
}

type lifecycleBlockingProvider struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (p *lifecycleBlockingProvider) Chat(
	ctx context.Context,
	_ []providers.Message,
	_ []providers.ToolDefinition,
	_ string,
	_ map[string]any,
) (*providers.LLMResponse, error) {
	p.once.Do(func() { close(p.started) })
	select {
	case <-p.release:
		return &providers.LLMResponse{Content: "drained response"}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *lifecycleBlockingProvider) GetDefaultModel() string { return "lifecycle-blocking" }

func TestAgentLoop_RunDrainsInFlightTurnOnStop(t *testing.T) {
	workspace := t.TempDir()
	cfg := &config.Config{
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Workspace:         workspace,
				ModelName:         "test-model",
				MaxTokens:         4096,
				MaxToolIterations: 10,
			},
		},
	}
	provider := &lifecycleBlockingProvider{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	msgBus := bus.NewMessageBus()
	al := NewAgentLoop(cfg, msgBus, provider)
	t.Cleanup(al.Close)

	runCtx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()
	runDone := make(chan error, 1)
	go func() { runDone <- al.Run(runCtx) }()

	deadline := time.Now().Add(2 * time.Second)
	for !al.running.Load() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for Run to start")
		}
		time.Sleep(time.Millisecond)
	}

	if err := msgBus.PublishInbound(context.Background(), bus.InboundMessage{
		Context: bus.InboundContext{
			Channel:  "test",
			ChatID:   "chat1",
			ChatType: "direct",
			SenderID: "user1",
		},
		Content: "hello",
	}); err != nil {
		t.Fatalf("PublishInbound() error = %v", err)
	}

	select {
	case <-provider.started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the turn to reach the provider")
	}

	al.Stop()

	select {
	case err := <-runDone:
		t.Fatalf("Run() returned before the in-flight turn drained: %v", err)
	case <-time.After(250 * time.Millisecond):
	}

	close(provider.release)

	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Run to drain the in-flight turn")
	}

	stateData, err := os.ReadFile(filepath.Join(workspace, "state", "state.json"))
	if err != nil {
		t.Fatalf("read state.json after shutdown: %v", err)
	}
	if !bytes.Contains(stateData, []byte("test:chat1")) {
		t.Fatalf("state.json missing recorded channel: %s", stateData)
	}

	journalData, err := os.ReadFile(filepath.Join(workspace, "state", "inflight-turns.json"))
	if err != nil {
		t.Fatalf("read inflight-turns.json after shutdown: %v", err)
	}
	var journal struct {
		Turns map[string]any `json:"turns"`
	}
	if err := json.Unmarshal(journalData, &journal); err != nil {
		t.Fatalf("decode inflight-turns.json: %v", err)
	}
	if len(journal.Turns) != 0 {
		t.Fatalf("inflight-turns.json still has active turns after Run returned: %s", journalData)
	}
}
