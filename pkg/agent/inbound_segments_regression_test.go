package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/media"
	"github.com/sipeed/picoclaw/pkg/memory"
	"github.com/sipeed/picoclaw/pkg/memstore"
	"github.com/sipeed/picoclaw/pkg/providers"
)

func TestNumberedMediaSurvivesJSONLAndRepeatedResolution(t *testing.T) {
	ctx := context.Background()
	mediaStore := media.NewFileMediaStore()
	path := filepath.Join(t.TempDir(), "image.png")
	if err := os.WriteFile(path, testValidPNGBytes(t), 0o600); err != nil {
		t.Fatal(err)
	}
	ref, err := mediaStore.Store(path, media.MediaMeta{ContentType: "image/png"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	resolvedPath, _, err := mediaStore.ResolveWithMeta(ref)
	if err != nil {
		t.Fatal(err)
	}
	content := "rich [image]\n[Attachments: 1]\nplain\n[Attachments: 2]"
	original := providers.Message{
		Role:          "user",
		Content:       content,
		Media:         []string{ref, "https://example.org/b.png"},
		NumberedMedia: true,
	}
	first := resolveMediaRefs([]providers.Message{original}, mediaStore, config.DefaultMaxMediaSize, 0)
	want := content + "\n[Attachment 1] [image:" + resolvedPath + "]\n[Attachment 2: media item 1]"
	if first[0].Content != want {
		t.Fatalf("first resolution = %q, want %q", first[0].Content, want)
	}
	second := resolveMediaRefs(first, mediaStore, config.DefaultMaxMediaSize, 0)
	if second[0].Content != want || len(second[0].Media) != 1 || second[0].Media[0] != "https://example.org/b.png" {
		t.Fatalf("repeated resolution changed association: %+v", second[0])
	}

	dir := t.TempDir()
	store, err := memory.NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddFullMessage(ctx, "session", original); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = memory.NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	history, err := store.GetHistory(ctx, "session")
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 || !history[0].NumberedMedia {
		t.Fatalf("reloaded history = %+v", history)
	}
	later := append(history, providers.Message{Role: "user", Content: "next"})
	got := resolveMediaRefs(later, mediaStore, config.DefaultMaxMediaSize, 1)
	if got[0].Content != want {
		t.Fatalf("historical resolution = %q, want %q", got[0].Content, want)
	}

	// User-supplied label text must not opt an ordinary message into numbering.
	ordinary := providers.Message{Role: "user", Content: "[Attachments: 1] [image]", Media: []string{ref}}
	got = resolveMediaRefs([]providers.Message{ordinary}, mediaStore, config.DefaultMaxMediaSize, 0)
	if strings.Contains(got[0].Content, "[Attachment 1]") ||
		!strings.Contains(got[0].Content, "[image:"+resolvedPath+"]") {
		t.Fatalf("ordinary message was treated as numbered: %q", got[0].Content)
	}
}

func TestPreparedSegmentEvidenceRunsExtractionJobs(t *testing.T) {
	ctx := context.Background()
	workspace := t.TempDir()
	cfg := &config.Config{}
	cfg.Agents.Defaults.Workspace = workspace
	cfg.Memory.Enabled = true
	cfg.Memory.AutoExtract = true
	al := NewAgentLoop(cfg, bus.NewMessageBus(), &mockProvider{})
	defer al.Close()
	mediaStore := media.NewFileMediaStore()
	path := filepath.Join(t.TempDir(), "voice.ogg")
	if err := os.WriteFile(path, []byte("audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	ref, err := mediaStore.Store(path, media.MediaMeta{Filename: "voice.ogg", ContentType: "audio/ogg"}, "voice")
	if err != nil {
		t.Fatal(err)
	}
	al.SetMediaStore(mediaStore)
	al.SetTranscriber(&mergeCountingTranscriber{})
	msg := bus.InboundMessage{
		Media: []string{ref, "https://example.org/image.png"},
		Context: bus.InboundContext{Segments: []bus.InboundSegment{
			{MessageID: "one", Content: "以后叫我小舟", MediaStart: 0},
			{MessageID: "two", Content: "以后叫我小舟", MediaStart: 0, MediaCount: 2},
		}},
	}
	prepared, _ := al.prepareInboundSegments(ctx, msg)
	parent := "以后叫我小舟\n<context>\n" + prepared.Content
	const sessionKey = "prepared-segment-extraction"
	sessions := al.registry.GetDefaultAgent().Sessions
	sessions.AddMessage(sessionKey, "user", parent)
	if err := sessions.Save(sessionKey); err != nil {
		t.Fatal(err)
	}
	store, err := memstore.OpenForWorkspace(workspace, memstore.Config{Enabled: true, DBPath: "memory/memory.db"})
	if err != nil {
		t.Fatal(err)
	}
	for _, segment := range prepared.Context.Segments {
		start, end := len(parent)-segment.EvidenceStartFromEnd, len(parent)-segment.EvidenceEndFromEnd
		source := memstore.ExtractSource{
			EventID:    memstore.BuildOriginEventID("pico", sessionKey, segment.MessageID, "user"),
			SessionKey: sessionKey,
			MessageID:  segment.MessageID,
			Role:       "user",
			DomainID:   memstore.DomainLegacyUnassigned,
		}
		if _, err := store.EnqueueExtractionSegmentJob(ctx, source, parent, start, end); err != nil {
			t.Fatal(err)
		}
	}
	jobs, err := store.ListJobs(ctx, memstore.JobPending, 10)
	if err != nil || len(jobs) != 2 {
		t.Fatalf("pending jobs = %+v, err = %v", jobs, err)
	}
	want := map[string]string{"one": "以后叫我小舟", "two": "以后叫我小舟\n[voice: spoken]"}
	for _, job := range jobs {
		var payload memstore.ExtractionJobPayload
		if err := json.Unmarshal([]byte(job.Payload), &payload); err != nil {
			t.Fatal(err)
		}
		if got := store.ExtractionSourceFromMessage(payload, parent); got != want[payload.MessageID] {
			t.Fatalf("job %s evidence = %q, want %q", payload.MessageID, got, want[payload.MessageID])
		}
	}
	al.runExtractionJobs(ctx)
	jobs, err = store.ListJobs(ctx, memstore.JobDone, 10)
	if err != nil || len(jobs) != 2 {
		t.Fatalf("done jobs = %+v, err = %v", jobs, err)
	}
}

func TestInboundSegmentEvidenceOffsetsIncludeTranscription(t *testing.T) {
	al, cleanup := newMultiAgentLoop(t, &mockProvider{})
	defer cleanup()
	store := media.NewFileMediaStore()
	path := filepath.Join(t.TempDir(), "voice.ogg")
	if err := os.WriteFile(path, []byte("audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	ref, err := store.Store(path, media.MediaMeta{Filename: "voice.ogg", ContentType: "audio/ogg"}, "voice")
	if err != nil {
		t.Fatal(err)
	}
	al.SetMediaStore(store)
	al.SetTranscriber(&mergeCountingTranscriber{})
	original := bus.InboundMessage{
		Media: []string{ref, "https://example.org/image.png"},
		Context: bus.InboundContext{Segments: []bus.InboundSegment{
			{MessageID: "one", Content: "repeat", MediaStart: 0, MediaCount: 0},
			{MessageID: "two", Content: "repeat", MediaStart: 0, MediaCount: 2},
		}},
	}
	prepared, _ := al.prepareInboundSegments(context.Background(), original)
	parent := "repeat\n[context prefix]\n" + prepared.Content
	want := []string{"repeat", "repeat\n[voice: spoken]"}
	for i, segment := range prepared.Context.Segments {
		start, end := len(parent)-segment.EvidenceStartFromEnd, len(parent)-segment.EvidenceEndFromEnd
		if start < 0 || end > len(parent) || start >= end {
			t.Fatalf("invalid evidence bounds: %d:%d", start, end)
		}
		if got := parent[start:end]; got != want[i] {
			t.Fatalf("segment %d evidence = %q, want %q", i, got, want[i])
		}
	}
	if original.Context.Segments[1].EvidenceStartFromEnd != 0 || original.Context.Segments[1].Content != "repeat" {
		t.Fatalf("original segments changed: %+v", original.Context.Segments)
	}
}
