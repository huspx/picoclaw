package api

import (
	"reflect"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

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
		`{"step_push_mode":"live","streaming":{"enabled":true},"inbound_merge":{"enabled":true}}`,
	} {
		if reflect.DeepEqual(base, computeChannelSignatures(makeChannels(settings))) {
			t.Errorf("signature unchanged for %s", settings)
		}
	}
}
