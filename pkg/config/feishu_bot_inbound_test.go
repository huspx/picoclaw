package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLoadLegacyFeishuWithoutBotInbound(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(
		path,
		[]byte(`{"version":3,"channel_list":{"feishu":{"settings":{"app_id":"legacy"}}}}`),
		0o600,
	); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := cfg.Channels[ChannelFeishu].GetDecoded()
	if err != nil {
		t.Fatal(err)
	}
	if decoded.(*FeishuSettings).BotInbound != nil {
		t.Fatal("legacy bot_inbound should be absent")
	}
}

func TestFeishuBotInboundConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name    string
		raw     string
		invalid bool
	}{
		{"legacy", `{}`, false},
		{"disabled empty", `{"bot_inbound":{"enabled":false,"rules":[]}}`, false},
		{"enabled empty", `{"bot_inbound":{"enabled":true,"rules":[]}}`, true},
		{"valid pairs", `{"bot_inbound":{"enabled":true,"rules":[{"chat_id":"c1","sender_open_id":"s1"},{"chat_id":"c1","sender_open_id":"s2"},{"chat_id":"c2","sender_open_id":"s1"}]}}`, false},
		{"empty id", `{"bot_inbound":{"rules":[{"chat_id":"","sender_open_id":"s"}]}}`, true},
		{"wildcard", `{"bot_inbound":{"rules":[{"chat_id":"c*","sender_open_id":"s"}]}}`, true},
		{"whitespace", `{"bot_inbound":{"rules":[{"chat_id":"c","sender_open_id":" s"}]}}`, true},
		{"duplicate", `{"bot_inbound":{"rules":[{"chat_id":"c","sender_open_id":"s"},{"chat_id":"c","sender_open_id":"s"}]}}`, true},
		{"unknown field", `{"bot_inbound":{"rules":[{"chat_id":"c","sender_open_id":"s","extra":1}]}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got FeishuSettings
			err := json.Unmarshal([]byte(tc.raw), &got)
			if (err != nil) != tc.invalid {
				t.Fatalf("unmarshal error = %v", err)
			}
			if err != nil {
				return
			}
			encoded, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			var roundtrip FeishuSettings
			if err := json.Unmarshal(encoded, &roundtrip); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.BotInbound, roundtrip.BotInbound) {
				t.Fatalf("roundtrip = %+v, want %+v", roundtrip.BotInbound, got.BotInbound)
			}
		})
	}
}
