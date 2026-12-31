package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadConfigLegacyFeishuStreaming(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	raw := `{"version":3,"channel_list":{"work":{"type":"feishu","settings":{"step_push_mode":"live","streaming":{"enabled":true}}}}}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := cfg.Channels["work"].GetDecoded()
	if err != nil {
		t.Fatal(err)
	}
	settings := decoded.(*FeishuSettings)
	if !settings.Streaming.Enabled || settings.StepPushMode != "live" || settings.LiveFallback != "" {
		t.Fatal("loading legacy Feishu settings changed the delivery mode")
	}
	if settings.MessagesProgress {
		t.Fatal("legacy Feishu settings must default messages progress to false")
	}
}

func TestFeishuMessagesProgressInstancePersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	raw := `{"version":3,"channel_list":{"work":{"type":"feishu","settings":{"step_push_mode":"messages","messages_progress":true}},"personal":{"type":"feishu","settings":{"step_push_mode":"messages","messages_progress":false}}}}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"work": true, "personal": false} {
		decoded, err := cfg.Channels[name].GetDecoded()
		if err != nil {
			t.Fatal(err)
		}
		settings := decoded.(*FeishuSettings)
		if settings.StepPushMode != "messages" || settings.MessagesProgress != want {
			t.Errorf(
				"%s: mode = %q, messages progress = %t, want messages, %t",
				name,
				settings.StepPushMode,
				settings.MessagesProgress,
				want,
			)
		}
	}
}

func TestFeishuLiveFallbackCompatibility(t *testing.T) {
	for _, tc := range []struct {
		name     string
		settings string
		want     string
		invalid  bool
	}{
		{"legacy messages", `{"step_push_mode":"messages"}`, "", false},
		{"legacy live", `{"step_push_mode":"live"}`, "", false},
		{"card fallback", `{"step_push_mode":"live","live_fallback":"card"}`, "card", false},
		{"messages fallback", `{"step_push_mode":"live","live_fallback":"messages"}`, "messages", false},
		{"invalid", `{"live_fallback":"live"}`, "live", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Channels["work"] = &Channel{Type: ChannelFeishu, Settings: RawNode(tc.settings)}
			decoded, err := cfg.Channels["work"].GetDecoded()
			if err != nil {
				t.Fatal(err)
			}
			settings := decoded.(*FeishuSettings)
			if settings.LiveFallback != tc.want {
				t.Fatalf("fallback = %q, want %q", settings.LiveFallback, tc.want)
			}
			encoded, err := json.Marshal(settings)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" && strings.Contains(string(encoded), "live_fallback") {
				t.Fatalf("legacy setting gained fallback: %s", encoded)
			}
			if strings.Contains(tc.settings, `"step_push_mode":"messages"`) &&
				!strings.Contains(string(encoded), `"step_push_mode":"messages"`) {
				t.Fatalf("legacy messages mode changed: %s", encoded)
			}
			err = Validate(cfg)
			if (err != nil && strings.Contains(err.Error(), "settings.live_fallback")) != tc.invalid {
				t.Fatalf("validation error = %v", err)
			}
		})
	}
}
