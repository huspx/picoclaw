package api

import (
	"reflect"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

func TestFeishuInlineImagesInstanceRestartSignature(t *testing.T) {
	channels := config.ChannelsConfig{
		"work": &config.Channel{Type: config.ChannelFeishu, Settings: config.RawNode(`{"inline_images":true}`)},
		"team": &config.Channel{Type: config.ChannelFeishu, Settings: config.RawNode(`{"inline_images":true}`)},
	}
	before := computeChannelSignatures(channels)
	channels["work"].Settings = config.RawNode(`{"inline_images":false}`)
	after := computeChannelSignatures(channels)
	if len(before) != 2 || len(after) != 2 {
		t.Fatalf("expected signatures for two instances: before=%v after=%v", before, after)
	}
	// The signatures are sorted by instance name.
	if before[0] != after[0] || before[1] == after[1] {
		t.Fatalf("changing work must only change its signature: before=%v after=%v", before, after)
	}
}

func TestFeishuStreamingSettingsAffectRestartSignature(t *testing.T) {
	makeChannels := func(settings string) config.ChannelsConfig {
		return config.ChannelsConfig{
			"work": &config.Channel{Type: config.ChannelFeishu, Enabled: true, Settings: config.RawNode(settings)},
		}
	}
	base := computeChannelSignatures(makeChannels(`{"step_push_mode":"live","streaming":{"enabled":true}}`))
	for _, settings := range []string{
		`{"step_push_mode":"card","streaming":{"enabled":true}}`,
		`{"step_push_mode":"live","streaming":{"enabled":true},"live_fallback":"messages"}`,
		`{"step_push_mode":"live","streaming":{"enabled":false}}`,
		`{"step_push_mode":"live","streaming":{"enabled":true},"reply_attachments":true}`,
		`{"step_push_mode":"live","streaming":{"enabled":true},"inline_images":true}`,
	} {
		if reflect.DeepEqual(base, computeChannelSignatures(makeChannels(settings))) {
			t.Errorf("signature unchanged for %s", settings)
		}
	}
}
