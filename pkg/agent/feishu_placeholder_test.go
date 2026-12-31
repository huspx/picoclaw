package agent

import (
	"context"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/providers"
)

type deferredPlaceholderManager struct {
	recordingChannelManager
	targets []bus.InboundContext
}

func (m *deferredPlaceholderManager) SendPlaceholder(ctx context.Context, _, _ string) bool {
	m.targets = append(m.targets, bus.StreamTarget(ctx))
	return true
}

func TestFeishuOrdinaryReplyPlaceholder(t *testing.T) {
	for _, tc := range []struct {
		name                                      string
		modelStreaming, chatOnly, wantPlaceholder bool
	}{
		{"model streaming disabled", false, false, true},
		{"provider has no streaming", true, true, true},
		{"turn card owns progress", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := newConfiguredStreamingTestConfig(t, true, tc.modelStreaming, nil)
			cfg.Channels["office"] = &config.Channel{
				Type: config.ChannelFeishu, Enabled: true, Placeholder: config.PlaceholderConfig{Enabled: true},
				Settings: config.RawNode(`{"streaming":{"enabled":true},"step_push_mode":"card"}`),
			}
			if err := config.InitChannelList(cfg.Channels); err != nil {
				t.Fatal(err)
			}
			b := bus.NewMessageBus()
			recorder := &turnStreamRecorder{}
			b.SetStreamDelegate(recorder)
			var provider providers.LLMProvider = &configuredStreamingProvider{}
			if tc.chatOnly {
				provider = &configuredStreamingChatOnlyProvider{}
			}
			al := NewAgentLoop(cfg, b, provider)
			t.Cleanup(al.Close)
			manager := &deferredPlaceholderManager{}
			al.channelManager = manager
			opts := configuredStreamingProcessOptions("office")
			opts.MessageID = "om_inbound"
			answer, err := al.runAgentLoop(t.Context(), al.GetRegistry().GetDefaultAgent(), opts)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.wantPlaceholder {
				if len(manager.targets) != 0 || len(recorder.opens) != 1 {
					t.Fatal("streaming reply should use only the turn card")
				}
				return
			}
			if answer == "" || len(recorder.opens) != 0 || len(manager.targets) != 1 {
				t.Fatalf(
					"ordinary answer=%q, cards=%d, placeholders=%d",
					answer,
					len(recorder.opens),
					len(manager.targets),
				)
			}
			target := manager.targets[0]
			if target.Channel != opts.Channel || target.ChatID != opts.ChatID || target.MessageID != opts.MessageID {
				t.Fatalf("wrong placeholder target: %+v", target)
			}
		})
	}
}
