package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadLegacyFeishuWithoutInboundMerge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(
		path,
		[]byte(`{"version":3,"channel_list":{"work":{"type":"feishu","settings":{"app_id":"legacy"}}}}`),
		0o600,
	); err != nil {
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
	if got := decoded.(*FeishuSettings).InboundMerge; got != nil {
		t.Fatalf("legacy inbound_merge = %+v, want nil", got)
	}
}

func TestValidateAllInfersFeishuType(t *testing.T) {
	for _, tc := range []struct {
		name        string
		channelType string
		settings    string
		invalid     bool
	}{
		{"legacy", "", `{}`, false},
		{"defaults", "", `{"inbound_merge":{}}`, false},
		{"zero quiet", "", `{"inbound_merge":{"quiet_ms":0}}`, true},
		{"wait too large", "", `{"inbound_merge":{"max_wait_ms":10001}}`, true},
		{"too many messages", "", `{"inbound_merge":{"max_messages":21}}`, true},
		{"explicit other type", ChannelTelegram, `{"inbound_merge":{"quiet_ms":0}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Channels = ChannelsConfig{ChannelFeishu: {Type: tc.channelType, Settings: RawNode(tc.settings)}}
			errs := ValidateAll(cfg)
			found := false
			for _, err := range errs {
				if strings.Contains(err, "inbound_merge") {
					found = true
				}
			}
			if found != tc.invalid {
				t.Fatalf("validation errors = %v, want inbound_merge error %t", errs, tc.invalid)
			}
			if cfg.Channels[ChannelFeishu].Type != tc.channelType {
				t.Fatal("validation changed channel type")
			}
		})
	}
}

func TestLoadLegacyFeishuWithInferredType(t *testing.T) {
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
	channel := cfg.Channels[ChannelFeishu]
	if channel == nil || channel.Type != ChannelFeishu {
		t.Fatalf("channel = %+v", channel)
	}
	decoded, err := channel.GetDecoded()
	if err != nil {
		t.Fatal(err)
	}
	if decoded.(*FeishuSettings).InboundMerge != nil {
		t.Fatal("legacy inbound_merge should be absent")
	}
	if errs := ValidateAll(cfg); len(errs) != 0 {
		t.Fatalf("legacy validation errors = %v", errs)
	}
}

func TestFeishuInboundMergeDecode(t *testing.T) {
	for _, tc := range []struct {
		name    string
		raw     string
		want    *FeishuInboundMergeConfig
		invalid bool
	}{
		{"legacy", `{}`, nil, false},
		{"defaults", `{"inbound_merge":{}}`, &FeishuInboundMergeConfig{QuietMS: 1500, MaxWaitMS: 5000, MaxMessages: 10}, false},
		{"partial", `{"inbound_merge":{"enabled":true,"quiet_ms":200}}`, &FeishuInboundMergeConfig{Enabled: true, QuietMS: 200, MaxWaitMS: 5000, MaxMessages: 10}, false},
		{"lower bounds", `{"inbound_merge":{"quiet_ms":200,"max_wait_ms":200,"max_messages":2}}`, &FeishuInboundMergeConfig{QuietMS: 200, MaxWaitMS: 200, MaxMessages: 2}, false},
		{"upper bounds", `{"inbound_merge":{"quiet_ms":10000,"max_wait_ms":10000,"max_messages":20}}`, &FeishuInboundMergeConfig{QuietMS: 10000, MaxWaitMS: 10000, MaxMessages: 20}, false},
		{"zero quiet", `{"inbound_merge":{"quiet_ms":0}}`, nil, true},
		{"zero wait", `{"inbound_merge":{"max_wait_ms":0}}`, nil, true},
		{"zero messages", `{"inbound_merge":{"max_messages":0}}`, nil, true},
		{"quiet exceeds wait", `{"inbound_merge":{"quiet_ms":5001}}`, nil, true},
		{"wait exceeds limit", `{"inbound_merge":{"max_wait_ms":10001}}`, nil, true},
		{"too many", `{"inbound_merge":{"max_messages":21}}`, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var settings FeishuSettings
			err := json.Unmarshal([]byte(tc.raw), &settings)
			if tc.invalid {
				if err == nil {
					t.Fatal("expected invalid settings")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == nil {
				if settings.InboundMerge != nil {
					t.Fatalf("got %+v", settings.InboundMerge)
				}
				return
			}
			if settings.InboundMerge == nil || *settings.InboundMerge != *tc.want {
				t.Fatalf("got %+v, want %+v", settings.InboundMerge, tc.want)
			}
			encoded, err := json.Marshal(settings)
			if err != nil {
				t.Fatal(err)
			}
			var roundtrip FeishuSettings
			if err := json.Unmarshal(encoded, &roundtrip); err != nil {
				t.Fatal(err)
			}
			if roundtrip.InboundMerge == nil || *roundtrip.InboundMerge != *tc.want {
				t.Fatalf("roundtrip = %+v", roundtrip.InboundMerge)
			}
		})
	}
}
