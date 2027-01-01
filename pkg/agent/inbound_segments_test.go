package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/audio/asr"
	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/media"
	"github.com/sipeed/picoclaw/pkg/providers"
)

type mergeCountingTranscriber struct{ calls int }

func (t *mergeCountingTranscriber) Name() string { return "merge-test" }
func (t *mergeCountingTranscriber) Transcribe(_ context.Context, _ string) (*asr.TranscriptionResponse, error) {
	t.calls++
	return &asr.TranscriptionResponse{Text: "spoken"}, nil
}

func TestInboundMergeSegmentMediaAndTranscription(t *testing.T) {
	al, cleanup := newMultiAgentLoop(t, &mockProvider{})
	defer cleanup()
	store := media.NewFileMediaStore()
	path := filepath.Join(t.TempDir(), "voice.ogg")
	if err := os.WriteFile(path, []byte("audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	voice, err := store.Store(
		path,
		media.MediaMeta{Filename: "voice.ogg", ContentType: "audio/ogg", CleanupPolicy: media.CleanupPolicyForgetOnly},
		"second",
	)
	if err != nil {
		t.Fatal(err)
	}
	transcriber := &mergeCountingTranscriber{}
	al.SetMediaStore(store)
	al.SetTranscriber(transcriber)
	msg := bus.InboundMessage{
		Context: bus.InboundContext{Segments: []bus.InboundSegment{
			{MessageID: "one", Content: "first", MediaStart: 0, MediaCount: 1},
			{MessageID: "two", Content: "[voice] second", MediaStart: 1, MediaCount: 2},
		}},
		Media: []string{"image-one", voice, "image-two"},
	}
	got, hadAudio := al.prepareInboundSegments(context.Background(), msg)
	if !hadAudio || transcriber.calls != 1 {
		t.Fatalf("audio=%v calls=%d", hadAudio, transcriber.calls)
	}
	if got.Content != "first\n[Attachments: 1]\n[voice] second\n[voice: spoken]\n[Attachments: 2]" {
		t.Fatalf("content = %q", got.Content)
	}
	if len(got.Media) != 2 || got.Media[0] != "image-one" || got.Media[1] != "image-two" {
		t.Fatalf("media = %#v", got.Media)
	}
	if got.Context.Segments[1].Content != "[voice] second" {
		t.Fatalf("source text changed: %#v", got.Context.Segments)
	}
}

func TestInboundMergeReachesModelWithoutCommandInterpretation(t *testing.T) {
	var received []providers.Message
	provider := &funcMockProvider{
		chat: func(_ context.Context, messages []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]any) (*providers.LLMResponse, error) {
			received = append([]providers.Message(nil), messages...)
			return &providers.LLMResponse{Content: "done"}, nil
		},
	}
	al, cleanup := newMultiAgentLoop(t, provider)
	defer cleanup()
	store := media.NewFileMediaStore()
	path := filepath.Join(t.TempDir(), "details.txt")
	if err := os.WriteFile(path, []byte("document"), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := store.Store(
		path,
		media.MediaMeta{
			Filename:      "details.txt",
			ContentType:   "text/plain",
			CleanupPolicy: media.CleanupPolicyForgetOnly,
		},
		"second",
	)
	if err != nil {
		t.Fatal(err)
	}
	al.SetMediaStore(store)
	msg := bus.InboundMessage{
		Context: bus.InboundContext{
			Channel:   "test",
			ChatID:    "chat",
			ChatType:  "direct",
			SenderID:  "user",
			MessageID: "one",
			Segments: []bus.InboundSegment{
				{MessageID: "one", Content: "/status", MediaStart: 0, MediaCount: 1},
				{MessageID: "two", Content: "additional details", MediaStart: 1, MediaCount: 1},
			},
		},
		Content: "/status\nadditional details",
		Media:   []string{"data:image/png;base64,YQ==", file},
	}
	if _, err := al.processMessage(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	for _, message := range received {
		if message.Role == "user" &&
			strings.Contains(message.Content, "/status\n[Attachments: 1]\nadditional details\n[Attachments: 2]") &&
			strings.Contains(message.Content, "[Attachment 1: media item 1]") &&
			strings.Contains(message.Content, "[Attachment 2] [file:"+path+"]") &&
			len(message.Media) == 1 &&
			message.Media[0] == "data:image/png;base64,YQ==" {
			return
		}
	}
	t.Fatalf("merged input did not reach model: %#v", received)
}

func TestInboundMergeCollectedSingleMessageBypassesCommands(t *testing.T) {
	var received []providers.Message
	provider := &funcMockProvider{
		chat: func(_ context.Context, messages []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]any) (*providers.LLMResponse, error) {
			received = append([]providers.Message(nil), messages...)
			return &providers.LLMResponse{Content: "done"}, nil
		},
	}
	al, cleanup := newMultiAgentLoop(t, provider)
	defer cleanup()
	msg := bus.InboundMessage{
		Context: bus.InboundContext{
			Channel:   "test",
			ChatID:    "chat",
			ChatType:  "direct",
			SenderID:  "user",
			MessageID: "one",
			Collected: true,
		},
		Content: "/status",
	}
	if _, err := al.processMessage(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	for _, message := range received {
		if message.Role == "user" && message.Content == "/status" {
			return
		}
	}
	t.Fatalf("collected input did not reach model: %#v", received)
}

func TestInboundMergeRejectsInvalidMediaRanges(t *testing.T) {
	al, cleanup := newMultiAgentLoop(t, &mockProvider{})
	defer cleanup()
	msg := bus.InboundMessage{Context: bus.InboundContext{Segments: []bus.InboundSegment{
		{MediaStart: 0, MediaCount: 2}, {MediaStart: 2},
	}}, Media: []string{"only-one"}}
	if _, err := al.processMessage(context.Background(), msg); err == nil {
		t.Fatal("invalid persisted ranges were accepted")
	}
}

func TestInboundMergeContextCloneAndOutbound(t *testing.T) {
	original := &bus.InboundContext{
		MessageID: "one",
		Segments:  []bus.InboundSegment{{MessageID: "one", Content: "private"}, {MessageID: "two"}},
	}
	clone := cloneInboundContext(original)
	clone.Segments[0].Content = "changed"
	if original.Segments[0].Content != "private" {
		t.Fatal("clone shares segment storage")
	}
	if out := outboundContextFromInbound(
		original,
		"test",
		"chat",
		"",
	); len(out.Segments) != 0 ||
		out.MessageID != "one" {
		t.Fatalf("outbound context = %#v", out)
	}
}
