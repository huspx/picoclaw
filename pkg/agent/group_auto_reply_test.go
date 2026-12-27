package agent

import (
	"context"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/providers"
)

type stubGroupJudgeProvider struct {
	response string
	calls    int
}

func (s *stubGroupJudgeProvider) Chat(
	_ context.Context,
	_ []providers.Message,
	_ []providers.ToolDefinition,
	_ string,
	_ map[string]any,
) (*providers.LLMResponse, error) {
	s.calls++
	return &providers.LLMResponse{Content: s.response}, nil
}

func (s *stubGroupJudgeProvider) GetDefaultModel() string {
	return "mock-judge"
}

func newTestGroupAutoReplyLoop(cfg *config.Config, p providers.LLMProvider, now time.Time) *AgentLoop {
	limiter := newGroupAutoReplyLimiter()
	limiter.nowFn = func() time.Time { return now }
	return &AgentLoop{
		cfg:            cfg,
		registry:       NewAgentRegistry(cfg, p),
		groupAutoReply: limiter,
	}
}

func TestGroupAutoReplyLimiter_CooldownQuotaMinMessagesAndBackoff(t *testing.T) {
	limiter := newGroupAutoReplyLimiter()
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	cfg := &config.GroupAutoReplyConfig{
		Enabled:                   true,
		CooldownSeconds:           120,
		MaxRepliesPerHour:         2,
		MinMessagesBetweenReplies: 3,
	}
	key := groupAutoReplyKey("telegram", "group-1")

	// First evaluation allowed.
	ok, reason := limiter.TryBeginEvaluation(key, cfg, now)
	if !ok {
		t.Fatalf("expected first eval allowed, got reason=%q", reason)
	}
	// Concurrent evaluation in same group is suppressed.
	if ok2, r2 := limiter.TryBeginEvaluation(key, cfg, now); ok2 || r2 != "evaluating" {
		t.Fatalf("expected concurrent eval suppressed, got ok=%v reason=%q", ok2, r2)
	}
	limiter.FinishEvaluation(key, true, now)

	// Within cooldown → suppressed.
	if ok, r := limiter.TryBeginEvaluation(key, cfg, now.Add(30*time.Second)); ok || r != "cooldown" {
		t.Fatalf("expected cooldown, got ok=%v reason=%q", ok, r)
	}

	// Past cooldown but fewer than min_messages → suppressed.
	if ok, r := limiter.TryBeginEvaluation(key, cfg, now.Add(130*time.Second)); ok || r != "min_messages" {
		t.Fatalf("expected min_messages, got ok=%v reason=%q", ok, r)
	}

	// After enough messages → second evaluation allowed.
	limiter.RecordPassiveMessage(key)
	ok, reason = limiter.TryBeginEvaluation(key, cfg, now.Add(140*time.Second))
	if !ok {
		t.Fatalf("expected second eval allowed, got reason=%q", reason)
	}
	limiter.FinishEvaluation(key, true, now.Add(140*time.Second))

	// Now 2 consecutive auto-replies: cooldown doubles (240s) and hourly limit (2) reached.
	limiter.RecordPassiveMessage(key)
	limiter.RecordPassiveMessage(key)
	limiter.RecordPassiveMessage(key)
	if ok, r := limiter.TryBeginEvaluation(key, cfg, now.Add(200*time.Second)); ok || r != "cooldown" {
		t.Fatalf("expected doubled cooldown, got ok=%v reason=%q", ok, r)
	}
	if ok, r := limiter.TryBeginEvaluation(key, cfg, now.Add(500*time.Second)); ok || r != "hourly_limit" {
		t.Fatalf("expected hourly_limit, got ok=%v reason=%q", ok, r)
	}

	// Explicit reply resets consecutive counter (hourly limit still applies within 1h).
	limiter.RecordExplicitReply(key)
	limiter.mu.Lock()
	gotConsec := limiter.buckets[key].consecutiveAutoReplies
	limiter.mu.Unlock()
	if gotConsec != 0 {
		t.Fatalf("expected consecutiveAutoReplies=0 after explicit reply, got %d", gotConsec)
	}

	// After 1 hour window expires, allowed again.
	ok, reason = limiter.TryBeginEvaluation(key, cfg, now.Add(65*time.Minute))
	if !ok {
		t.Fatalf("expected eval allowed after hourly window, got reason=%q", reason)
	}
}

func TestParseGroupAutoReplyVerdict(t *testing.T) {
	raw := "```json\n" +
		`{"should_reply":true,"confidence":0.86,"reason":"direct question"}` +
		"\n```"
	v, err := parseGroupAutoReplyVerdict(raw)
	if err != nil {
		t.Fatalf("parseGroupAutoReplyVerdict error: %v", err)
	}
	if !v.ShouldReply || v.Confidence != 0.86 || v.Reason != "direct question" {
		t.Fatalf("unexpected verdict: %+v", v)
	}
	if _, err := parseGroupAutoReplyVerdict("not-json"); err == nil {
		t.Fatal("expected error for malformed verdict JSON")
	}
}

func TestEvaluateGroupAutoReplyCandidate(t *testing.T) {
	baseCfg := func(ar *config.GroupAutoReplyConfig, qh *config.QuietHoursConfig) *config.Config {
		cfg := config.DefaultConfig()
		cfg.Heartbeat.QuietHours = qh
		ch := cfg.Channels.Get("telegram")
		if ch == nil {
			ch = &config.Channel{Type: "telegram", Enabled: true}
			cfg.Channels["telegram"] = ch
		}
		ch.Enabled = true
		ch.GroupTrigger.AutoReply = ar
		return cfg
	}

	msg := bus.InboundMessage{
		Channel: "telegram",
		ChatID:  "-100123",
		Content: "anyone know how to configure cron timezone?",
		Context: bus.InboundContext{ChatType: "group"},
	}
	now := time.Date(2026, 12, 27, 14, 0, 0, 0, time.UTC)

	t.Run("triggers above threshold and records quota", func(t *testing.T) {
		p := &stubGroupJudgeProvider{response: `{"should_reply":true,"confidence":0.9,"reason":"direct help"}`}
		al := newTestGroupAutoReplyLoop(baseCfg(&config.GroupAutoReplyConfig{
			Enabled:             true,
			ConfidenceThreshold: 0.78,
			CooldownSeconds:     180,
			MaxRepliesPerHour:   4,
		}, nil), p, now)
		triggered, reason := al.evaluateGroupAutoReplyCandidate(context.Background(), msg, "sess-1", "main")
		if !triggered {
			t.Fatalf("expected trigger=true, got false reason=%q", reason)
		}
		if p.calls != 1 {
			t.Fatalf("expected 1 judge call, got %d", p.calls)
		}
		// Immediately re-evaluating in same group hits cooldown without calling LLM.
		triggered2, reason2 := al.evaluateGroupAutoReplyCandidate(context.Background(), msg, "sess-1", "main")
		if triggered2 || reason2 != "cooldown" {
			t.Fatalf("expected cooldown suppression, got triggered=%v reason=%q", triggered2, reason2)
		}
		if p.calls != 1 {
			t.Fatalf("expected cooldown to skip judge call, got %d", p.calls)
		}
	})

	t.Run("suppresses below threshold", func(t *testing.T) {
		p := &stubGroupJudgeProvider{response: `{"should_reply":true,"confidence":0.55,"reason":"weak match"}`}
		al := newTestGroupAutoReplyLoop(baseCfg(&config.GroupAutoReplyConfig{
			Enabled:             true,
			ConfidenceThreshold: 0.78,
		}, nil), p, now)
		triggered, reason := al.evaluateGroupAutoReplyCandidate(context.Background(), msg, "sess-2", "main")
		if triggered || reason != "below_threshold" {
			t.Fatalf("expected below_threshold, got triggered=%v reason=%q", triggered, reason)
		}
	})

	t.Run("suppresses malformed JSON fail-closed", func(t *testing.T) {
		p := &stubGroupJudgeProvider{response: `sorry I cannot answer in JSON`}
		al := newTestGroupAutoReplyLoop(baseCfg(&config.GroupAutoReplyConfig{
			Enabled:             true,
			ConfidenceThreshold: 0.78,
		}, nil), p, now)
		triggered, reason := al.evaluateGroupAutoReplyCandidate(context.Background(), msg, "sess-3", "main")
		if triggered || reason != "judge_parse_error" {
			t.Fatalf("expected judge_parse_error, got triggered=%v reason=%q", triggered, reason)
		}
	})

	t.Run("silences during quiet hours without calling LLM", func(t *testing.T) {
		p := &stubGroupJudgeProvider{response: `{"should_reply":true,"confidence":0.99,"reason":"urgent"}`}
		qh := &config.QuietHoursConfig{Enabled: true, Start: "13:00", End: "15:00", Timezone: "UTC"}
		al := newTestGroupAutoReplyLoop(baseCfg(&config.GroupAutoReplyConfig{
			Enabled:             true,
			ConfidenceThreshold: 0.78,
		}, qh), p, now)
		triggered, reason := al.evaluateGroupAutoReplyCandidate(context.Background(), msg, "sess-4", "main")
		if triggered || reason != "quiet_hours" {
			t.Fatalf("expected quiet_hours, got triggered=%v reason=%q", triggered, reason)
		}
		if p.calls != 0 {
			t.Fatalf("expected 0 judge calls during quiet hours, got %d", p.calls)
		}
	})
}

func TestGroupAutoReplyCandidateDoesNotReserveSessionOrWorker(t *testing.T) {
	cfg := config.DefaultConfig()
	ch := cfg.Channels.Get("telegram")
	if ch == nil {
		ch = &config.Channel{Type: "telegram", Enabled: true}
		cfg.Channels["telegram"] = ch
	}
	ch.Enabled = true
	ch.GroupTrigger.MentionOnly = true
	ch.GroupTrigger.AutoReply = &config.GroupAutoReplyConfig{
		Enabled:             true,
		ConfidenceThreshold: 0.78,
		CooldownSeconds:     180,
		MaxRepliesPerHour:   4,
	}
	judge := &stubGroupJudgeProvider{response: `{"should_reply":false,"confidence":0.2,"reason":"not relevant"}`}
	al := newTestGroupAutoReplyLoop(cfg, judge, time.Now())
	msgBus := bus.NewMessageBus()
	defer msgBus.Close()
	al.bus = msgBus

	msg := bus.InboundMessage{
		Channel: "telegram",
		ChatID:  "-100123",
		Content: "anyone know how to configure cron timezone?",
		Context: bus.InboundContext{
			Channel:            "telegram",
			ChatID:             "-100123",
			ChatType:           "group",
			AutoReplyCandidate: true,
		},
	}
	al.dispatchGroupAutoReplyCandidate(context.Background(), msg)

	if _, loaded := al.activeTurnStates.Load(al.resolveSteeringTargetSessionForTest(t, msg)); loaded {
		t.Fatal("candidate evaluation must not reserve activeTurnStates")
	}
	if len(al.getWorkerSem()) != 0 {
		t.Fatal("candidate evaluation must not touch the worker semaphore")
	}
	if judge.calls != 1 {
		t.Fatalf("judge calls = %d, want 1", judge.calls)
	}
	select {
	case got := <-al.bus.InboundChan():
		t.Fatalf("declined candidate must not be republished: %+v", got)
	default:
	}
}

func (al *AgentLoop) resolveSteeringTargetSessionForTest(t *testing.T, msg bus.InboundMessage) string {
	t.Helper()
	key, _, ok := al.resolveSteeringTarget(msg)
	if !ok {
		t.Fatal("expected routable candidate")
	}
	return key
}
