package agent

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/memstore"
	"github.com/sipeed/picoclaw/pkg/providers"
)

func TestRunExtractionJobsProcessesDurableReference(t *testing.T) {
	workspace := t.TempDir()
	cfg := &config.Config{}
	cfg.Agents.Defaults.Workspace = workspace
	cfg.Memory.Enabled = true
	cfg.Memory.AutoExtract = true
	cfg.Memory.ReviewRequired = false
	al := NewAgentLoop(cfg, bus.NewMessageBus(), &mockProvider{})
	defer al.Close()
	agent := al.registry.GetDefaultAgent()
	if agent == nil {
		t.Fatal("default agent missing")
	}
	const sessionKey = "extract-worker-session"
	const text = "以后叫我小舟"
	agent.Sessions.AddFullMessage(sessionKey, providers.Message{Role: "user", Content: text})
	if err := agent.Sessions.Save(sessionKey); err != nil {
		t.Fatal(err)
	}
	store, err := memstore.OpenForWorkspace(workspace, memstore.Config{
		Enabled: true, DBPath: "memory/memory.db",
	})
	if err != nil {
		t.Fatal(err)
	}
	source := memstore.ExtractSource{
		EventID:    memstore.BuildOriginEventID("pico", sessionKey, "msg-1", "user"),
		SessionKey: sessionKey, MessageID: "msg-1", Role: "user",
		DomainID: memstore.DomainLegacyUnassigned,
	}
	if _, err := store.EnqueueExtractionJob(context.Background(), source, text); err != nil {
		t.Fatal(err)
	}
	al.runExtractionJobs(context.Background())
	jobs, err := store.ListJobs(context.Background(), memstore.JobDone, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 {
		t.Fatalf("done extraction jobs = %+v", jobs)
	}
	entries, err := store.List(context.Background(), memstore.SearchOptions{
		Query: "小舟", Limit: 10, DomainID: memstore.DomainLegacyUnassigned,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatalf("no extracted memory in %s", filepath.Join(workspace, "memory", "memory.db"))
	}
}

func TestInboundMergeExtractionWorkerUsesIndividualSource(t *testing.T) {
	workspace := t.TempDir()
	cfg := &config.Config{}
	cfg.Agents.Defaults.Workspace = workspace
	cfg.Memory.Enabled = true
	cfg.Memory.AutoExtract = true
	al := NewAgentLoop(cfg, bus.NewMessageBus(), &mockProvider{})
	defer al.Close()
	const sessionKey = "merge-extraction-session"
	const first = "以后叫我小舟"
	const second = "我喜欢喝乌龙茶"
	parent := first + "\n" + second
	al.registry.GetDefaultAgent().Sessions.AddMessage(sessionKey, "user", parent)
	store, err := memstore.OpenForWorkspace(workspace, memstore.Config{Enabled: true, DBPath: "memory/memory.db"})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		id         string
		start, end int
	}{{"one", 0, len(first)}, {"two", len(first) + 1, len(parent)}} {
		source := memstore.ExtractSource{
			EventID:    memstore.BuildOriginEventID("pico", sessionKey, item.id, "user"),
			SessionKey: sessionKey, MessageID: item.id, Role: "user", DomainID: memstore.DomainLegacyUnassigned,
		}
		if _, err := store.EnqueueExtractionSegmentJob(
			context.Background(),
			source,
			parent,
			item.start,
			item.end,
		); err != nil {
			t.Fatal(err)
		}
	}
	al.runExtractionJobs(context.Background())
	jobs, err := store.ListJobs(context.Background(), memstore.JobDone, 10)
	if err != nil || len(jobs) != 2 {
		t.Fatalf("done jobs = %+v, err = %v", jobs, err)
	}
	for _, query := range []string{"小舟", "乌龙茶"} {
		entries, err := store.List(
			context.Background(),
			memstore.SearchOptions{Query: query, Limit: 10, DomainID: memstore.DomainLegacyUnassigned},
		)
		if err != nil || len(entries) == 0 {
			t.Fatalf("missing %q: entries=%+v err=%v", query, entries, err)
		}
	}
}

func TestRunExtractionJobs_ShortCircuitsSecretAndOffSensitive(t *testing.T) {
	cases := []struct {
		name    string
		session string
		mode    string
		text    string
		query   string
	}{
		{
			name:    "secret_never_calls_llm",
			session: "secret-worker-session",
			mode:    memstore.SensitivityCaptureOn,
			text:    "记住我的密码是 super-secret-123",
			query:   "super-secret",
		},
		{
			name:    "off_sensitive_never_calls_llm",
			session: "sens-off-worker-session",
			mode:    memstore.SensitivityCaptureOff,
			text:    "记住我确诊了糖尿病",
			query:   "糖尿病",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			al, cfg, _, _, cleanup := newTestAgentLoop(t)
			defer cleanup()
			cfg.Memory = config.MemoryConfig{
				Enabled:              true,
				AutoExtract:          true,
				LLMExtractionEnabled: true,
				SensitivityCapture:   tc.mode,
			}
			agent := al.agentForSession(tc.session)
			if agent == nil {
				t.Fatal("no agent for session")
			}
			counting := &egressCountingProvider{}
			agent.Provider = counting
			agent.Sessions.AddMessage(tc.session, "user", tc.text)

			store, err := memstore.OpenForWorkspace(cfg.Agents.Defaults.Workspace, memstoreConfigFrom(cfg.Memory))
			if err != nil {
				t.Fatalf("open store: %v", err)
			}
			source := memstore.ExtractSource{
				EventID:    memstore.BuildOriginEventID("pico", tc.session, "m1", "user"),
				SessionKey: tc.session, MessageID: "m1", Role: "user",
				DomainID: memstore.DomainLegacyUnassigned,
			}
			if _, err := store.EnqueueExtractionJob(context.Background(), source, tc.text); err != nil {
				t.Fatalf("enqueue: %v", err)
			}
			al.runExtractionJobs(context.Background())

			if counting.calls != 0 {
				t.Fatalf("%s reached LLM %d times, want 0", tc.name, counting.calls)
			}
			jobs, err := store.ListJobs(context.Background(), memstore.JobDone, 10)
			if err != nil {
				t.Fatalf("list jobs: %v", err)
			}
			if len(jobs) != 1 {
				t.Fatalf("done jobs = %d, want 1", len(jobs))
			}
			entries, err := store.List(context.Background(), memstore.SearchOptions{
				Query: tc.query, Limit: 10, DomainID: memstore.DomainLegacyUnassigned,
			})
			if err != nil {
				t.Fatalf("list entries: %v", err)
			}
			if len(entries) != 0 {
				t.Fatalf("%s stored entry: %+v", tc.name, entries)
			}
		})
	}
}
