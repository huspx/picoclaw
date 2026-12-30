package config

import (
	"strings"
	"testing"
)

func TestValidate_ValidDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	if err := Validate(cfg); err != nil {
		t.Fatalf("expected default config to be valid, got: %v", err)
	}
	if errs := ValidateAll(cfg); len(errs) != 0 {
		t.Fatalf("expected no validation errors, got: %v", errs)
	}
}

func TestValidate_NilConfig(t *testing.T) {
	err := Validate(nil)
	if err == nil {
		t.Fatal("expected error for nil config")
	}
	if !strings.Contains(err.Error(), "config is nil") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestValidate_InvalidFields(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Gateway.Port = 70000
	cfg.Agents.Defaults.BotLanguage = "xx"
	cfg.Session.DmScope = "invalid-scope"
	cfg.Agents.Defaults.MaxParallelTurns = 9
	cfg.Tools.Exec.Enabled = true
	cfg.Tools.Exec.EnableDenyPatterns = true
	cfg.Tools.Exec.CustomDenyPatterns = []string{"[invalid"}
	cfg.Tools.Exec.CustomAllowPatterns = []string{"(unclosed"}

	errs := ValidateAll(cfg)
	joined := strings.Join(errs, "\n")

	wantSubstrings := []string{
		"gateway.port",
		"bot_language",
		"session.dm_scope",
		"max_parallel_turns",
		"custom_deny_patterns[0]",
		"custom_allow_patterns[0]",
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(joined, want) {
			t.Errorf("expected error containing %q, got:\n%s", want, joined)
		}
	}
}

func TestValidate_ChannelChecks(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Channels["tg-main"] = &Channel{
		Type:        ChannelTelegram,
		Enabled:     true,
		AgentID:     "nonexistent",
		DisplayName: strings.Repeat("a", 65),
		DMPolicy:    "invalid",
		Settings:    RawNode(`{"streaming":{"throttle_seconds":-1,"min_growth_chars":-2}}`),
	}
	cfg.Channels["ding"] = &Channel{
		Type:     ChannelDingTalk,
		Enabled:  false,
		Settings: RawNode(`{"reply_format":"xml"}`),
	}
	cfg.Channels["wecom-main"] = &Channel{
		Type:     ChannelWeCom,
		Enabled:  true,
		Settings: RawNode(`{}`),
	}

	errs := ValidateAll(cfg)
	joined := strings.Join(errs, "\n")

	wantSubstrings := []string{
		"agent_id",
		"alias must be 64 characters or fewer",
		"dm_policy",
		"streaming.throttle_seconds",
		"streaming.min_growth_chars",
		"reply_format",
		"channels.telegram.token",
		"channels.wecom.bot_id",
		"channels.wecom.secret",
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(joined, want) {
			t.Errorf("expected error containing %q, got:\n%s", want, joined)
		}
	}
}

func TestValidate_ExecSecurityRejectsGroup(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Tools.Exec.AllowedChatKinds = FlexibleStringSlice{"group"}

	err := Validate(cfg)
	if err == nil {
		t.Fatal("expected error for group allowed_chat_kinds")
	}
	if !strings.Contains(err.Error(), "tools.exec.allowed_chat_kinds") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestValidate_MultiAgentAndDispatch(t *testing.T) {
	cfg := DefaultConfig()
	mentioned := true
	cfg.Agents.List = []AgentConfig{
		{
			ID:        "main",
			Default:   true,
			Name:      "Main",
			Subagents: &SubagentsConfig{AllowAgents: []string{"*"}},
		},
		{
			ID:        "support-bot",
			Name:      "Support",
			Subagents: &SubagentsConfig{AllowAgents: []string{"main"}},
		},
	}
	cfg.Agents.Dispatch = &DispatchConfig{
		Rules: []DispatchRule{
			{
				Name:  "support-tg",
				Agent: "support-bot",
				When:  DispatchSelector{Channel: "telegram", Mentioned: &mentioned},
			},
		},
	}
	if errs := ValidateAll(cfg); len(errs) != 0 {
		t.Fatalf("expected valid multi-agent config, got: %v", errs)
	}

	bad := DefaultConfig()
	bad.Agents.List = []AgentConfig{
		{ID: "", Default: true},
		{ID: "Support Bot", Default: true},
		{ID: "support-bot", Subagents: &SubagentsConfig{AllowAgents: []string{"ghost"}}},
	}
	bad.Agents.Dispatch = &DispatchConfig{
		Rules: []DispatchRule{
			{Name: "empty-when", Agent: "unknown-agent"},
		},
	}
	errs := ValidateAll(bad)
	joined := strings.Join(errs, "\n")
	for _, want := range []string{
		"agents.list[0].id is required",
		"duplicates",
		"multiple default agents",
		"references unknown agent \"ghost\"",
		"agents.dispatch.rules[0].agent \"unknown-agent\"",
		"agents.dispatch.rules[0].when must specify at least one condition",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected error containing %q, got:\n%s", want, joined)
		}
	}
}

func TestValidate_GroupAutoReply(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Channels["tg"] = &Channel{
		Type: ChannelTelegram,
		GroupTrigger: GroupTriggerConfig{
			MentionOnly: true,
			AutoReply: &GroupAutoReplyConfig{
				Enabled:                   true,
				ConfidenceThreshold:       0.3,
				CooldownSeconds:           5,
				MaxRepliesPerHour:         99,
				MinMessagesBetweenReplies: -1,
				MinMessageChars:           600,
				ContextMessages:           50,
				JudgeModel:                "missing-model",
			},
		},
	}
	errs := ValidateAll(cfg)
	joined := strings.Join(errs, "\n")
	for _, want := range []string{
		"confidence_threshold",
		"cooldown_seconds",
		"max_replies_per_hour",
		"min_messages_between_replies",
		"min_message_chars",
		"context_messages",
		"judge_model",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected error containing %q, got:\n%s", want, joined)
		}
	}

	ar := &GroupAutoReplyConfig{
		Enabled:       true,
		AllowedGroups: []string{"g1", "g2"},
		DeniedGroups:  []string{"g2"},
	}
	if !ar.AllowsGroup("g1") || ar.AllowsGroup("g2") || ar.AllowsGroup("g3") {
		t.Fatalf("unexpected AllowsGroup behavior")
	}
}

func TestNormalizeGroupAutoReply_EnablesMentionOnly(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Channels["tg"] = &Channel{
		Type: ChannelTelegram,
		GroupTrigger: GroupTriggerConfig{
			MentionOnly: false,
			AutoReply:   &GroupAutoReplyConfig{Enabled: true},
		},
	}
	NormalizeGroupAutoReply(cfg.Channels)
	if !cfg.Channels["tg"].GroupTrigger.MentionOnly {
		t.Fatal("enabled auto_reply must force mention_only")
	}

	cfg.Channels["tg"].GroupTrigger.AutoReply.Enabled = false
	NormalizeGroupAutoReply(cfg.Channels)
	if !cfg.Channels["tg"].GroupTrigger.MentionOnly {
		t.Fatal("disabling auto_reply must not rewrite an existing mention_only setting")
	}
}

func TestValidate_MemorySensitivityCapture(t *testing.T) {
	for _, valid := range []string{"", "off", "explicit_only", "on", " ON "} {
		cfg := DefaultConfig()
		cfg.Memory.SensitivityCapture = valid
		if err := Validate(cfg); err != nil {
			t.Errorf("expected sensitivity_capture=%q to be valid, got: %v", valid, err)
		}
	}

	cfg := DefaultConfig()
	cfg.Memory.SensitivityCapture = "always"
	err := Validate(cfg)
	if err == nil {
		t.Fatal("expected error for invalid memory.sensitivity_capture")
	}
	if !strings.Contains(err.Error(), "memory.sensitivity_capture") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestValidate_MemoryGovernanceModes(t *testing.T) {
	for _, valid := range []string{"", "off", "audit", "enforced", " AUDIT "} {
		cfg := DefaultConfig()
		cfg.Memory.ActorBindingMode = valid
		cfg.Memory.ProcessingGrantsMode = valid
		if err := Validate(cfg); err != nil {
			t.Errorf("expected governance mode=%q to be valid, got: %v", valid, err)
		}
	}

	cfg := DefaultConfig()
	cfg.Memory.ActorBindingMode = "strict"
	if err := Validate(cfg); err == nil || !strings.Contains(err.Error(), "memory.actor_binding_mode") {
		t.Fatalf("expected error for invalid memory.actor_binding_mode, got %v", err)
	}

	cfg = DefaultConfig()
	cfg.Memory.ProcessingGrantsMode = "warn"
	if err := Validate(cfg); err == nil || !strings.Contains(err.Error(), "memory.processing_grants_mode") {
		t.Fatalf("expected error for invalid memory.processing_grants_mode, got %v", err)
	}
}

func TestValidate_EvolutionFields(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Evolution = EvolutionConfig{
		Enabled:         true,
		Mode:            "draft",
		ColdPathTrigger: "scheduled",
		ColdPathTimes:   []string{"00:00", "09:30", "23:59"},
	}
	if err := Validate(cfg); err != nil {
		t.Fatalf("expected valid evolution config, got: %v", err)
	}

	for _, trigger := range []string{"", "after_turn", "scheduled", "manual", "none", "off"} {
		c := DefaultConfig()
		c.Evolution.ColdPathTrigger = trigger
		if err := Validate(c); err != nil {
			t.Errorf("expected cold_path_trigger=%q to be valid, got: %v", trigger, err)
		}
	}

	bad := DefaultConfig()
	bad.Evolution = EvolutionConfig{
		Enabled:         true,
		Mode:            "yolo",
		ColdPathTrigger: "every_minute",
		ColdPathTimes:   []string{"9:30", "24:00", "12:60", "invalid"},
	}
	errs := ValidateAll(bad)
	joined := strings.Join(errs, "\n")
	for _, want := range []string{
		"evolution.mode",
		"evolution.cold_path_trigger",
		"evolution.cold_path_times[0]",
		"evolution.cold_path_times[1]",
		"evolution.cold_path_times[2]",
		"evolution.cold_path_times[3]",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected error containing %q, got:\n%s", want, joined)
		}
	}
}
