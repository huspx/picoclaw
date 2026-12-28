package config

import (
	"os"
	"path/filepath"
	"testing"
)

// Encrypted settings written by older versions (without ephemeral_approvals or
// bot_settings) must keep loading with defaults and no unknown-field errors.
func TestTelegramBotAPI105SettingsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.json")
	raw := `{
		"version": 3,
		"channel_list": {
			"telegram": {
				"enabled": false,
				"type": "telegram",
				"settings": {
					"token": "123456:test",
					"ephemeral_approvals": true,
					"bot_settings": {
						"can_read_all_group_messages": true,
						"supports_inline_queries": false,
						"inline_query_placeholder": "search",
						"inline_feedback_share_denominator": 100,
						"callback_query_mode": "auto"
					}
				}
			}
		}
	}`
	if err := os.WriteFile(configPath, []byte(raw), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	cfg, err := LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	bc := cfg.Channels.GetByType(ChannelTelegram)
	if bc == nil {
		t.Fatal("telegram channel missing")
	}
	decoded, err := bc.GetDecoded()
	if err != nil {
		t.Fatalf("GetDecoded: %v", err)
	}
	tg := decoded.(*TelegramSettings)
	if !tg.EphemeralApprovals {
		t.Fatal("ephemeral_approvals was not decoded")
	}
	if tg.BotSettings == nil || tg.BotSettings.InlineQueryPlaceholder != "search" ||
		tg.BotSettings.InlineFeedbackShareDenominator != 100 ||
		tg.BotSettings.CallbackQueryMode != "auto" ||
		tg.BotSettings.CanReadAllGroupMessages == nil || !*tg.BotSettings.CanReadAllGroupMessages ||
		tg.BotSettings.SupportsInlineQueries == nil || *tg.BotSettings.SupportsInlineQueries {
		t.Fatalf("bot_settings mismatch: %+v", tg.BotSettings)
	}
	if err := Validate(cfg); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestTelegramBotAPI105LegacyConfigLoads(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.json")
	raw := `{
		"version": 3,
		"channel_list": {
			"telegram": {
				"enabled": false,
				"type": "telegram",
				"settings": {"token": "123456:test"}
			}
		}
	}`
	if err := os.WriteFile(configPath, []byte(raw), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	cfg, err := LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	decoded, err := cfg.Channels.GetByType(ChannelTelegram).GetDecoded()
	if err != nil {
		t.Fatalf("GetDecoded: %v", err)
	}
	tg := decoded.(*TelegramSettings)
	if tg.EphemeralApprovals || tg.BotSettings != nil {
		t.Fatalf("legacy defaults changed: ephemeral=%v bot_settings=%+v", tg.EphemeralApprovals, tg.BotSettings)
	}
}
