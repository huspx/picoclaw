package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/media"
)

func TestInboundRecoveryDegradesExpiredSegmentsIndividually(t *testing.T) {
	al, cleanup := newMultiAgentLoop(t, &mockProvider{})
	defer cleanup()
	al.cfg.Channels = config.ChannelsConfig{"feishu": &config.Channel{Enabled: true, Type: config.ChannelFeishu}}
	store := media.NewFileMediaStore()
	path := filepath.Join(t.TempDir(), "live.log")
	if err := os.WriteFile(path, []byte("live"), 0o600); err != nil {
		t.Fatal(err)
	}
	live, err := store.Store(path, media.MediaMeta{Filename: "live.log"}, "scope")
	if err != nil {
		t.Fatal(err)
	}
	al.SetMediaStore(store)
	msg := bus.InboundMessage{
		Context: bus.InboundContext{Channel: "feishu", SenderID: "sender", Segments: []bus.InboundSegment{
			{MessageID: "one", SenderID: "sender", Content: "first", MediaCount: 2},
			{MessageID: "two", SenderID: "sender", Content: "second", MediaStart: 2, MediaCount: 2},
		}},
		Media: []string{live, "media://expired-one", "https://example.test/image.png", "media://expired-two"},
	}
	got := al.recoverInboundMedia(context.Background(), msg)
	if len(got.Media) != 2 || got.Media[0] != live || got.Media[1] != "https://example.test/image.png" {
		t.Fatalf("media = %#v", got.Media)
	}
	if got.Context.Segments[0].MediaStart != 0 || got.Context.Segments[0].MediaCount != 1 ||
		got.Context.Segments[1].MediaStart != 1 ||
		got.Context.Segments[1].MediaCount != 1 {
		t.Fatalf("segments = %#v", got.Context.Segments)
	}
	for _, s := range got.Context.Segments {
		if !strings.Contains(s.Content, "[Attachment 2 unavailable: unavailable]") {
			t.Fatalf("missing degradation: %q", s.Content)
		}
	}
	if msg.Context.Segments[0].Content != "first" {
		t.Fatal("original segment mutated")
	}
}

func TestInboundRecoveryCollectedSingleDegrades(t *testing.T) {
	al, cleanup := newMultiAgentLoop(t, &mockProvider{})
	defer cleanup()
	al.cfg.Channels = config.ChannelsConfig{"feishu": &config.Channel{Enabled: true, Type: config.ChannelFeishu}}
	al.SetMediaStore(media.NewFileMediaStore())
	msg := bus.InboundMessage{
		Context: bus.InboundContext{Channel: "feishu", SenderID: "sender", MessageID: "one", Collected: true},
		Content: "[audio]",
		Media:   []string{"media://old"},
	}
	got := al.recoverInboundMedia(context.Background(), msg)
	if len(got.Media) != 0 || !strings.Contains(got.Content, "[Attachment 1 unavailable: unavailable]") {
		t.Fatalf("result: %+v", got)
	}
}
