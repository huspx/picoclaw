package agent

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/media"
	"github.com/sipeed/picoclaw/pkg/providers"
	toolshared "github.com/sipeed/picoclaw/pkg/tools/shared"
)

func inlineTestImage(t *testing.T, path string, useJPEG bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var err error
	if useJPEG {
		err = jpeg.Encode(&buf, img, nil)
	} else {
		err = png.Encode(&buf, img)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestInlineSnapshotsAreTurnLocal(t *testing.T) {
	workspace := t.TempDir()
	r := newTurnInlineImages(workspace, inlineFileLimit)
	dir, record := toolshared.InlineOutput(r.withOutput(t.Context()))
	if dir == "" || record == nil {
		t.Fatal("missing output directory")
	}
	path := filepath.Join(dir, "chart.png")
	data := inlineTestImage(t, path, false)
	other := filepath.Join(workspace, "old.png")
	inlineTestImage(t, other, false)
	record(other)
	record(path)
	if _, err := r.register([]string{path, other}); err == nil || len(r.registered) != 0 {
		t.Fatal("partial or unproven registration")
	}
	markers, err := r.register([]string{path, path})
	if err != nil || markers[0] != markers[1] {
		t.Fatalf("duplicate registration: %v %v", markers, err)
	}
	inlineTestImage(t, path, true)
	parts := inlineParts(markers[0], r.registered)
	if len(parts) != 1 || !bytes.Equal(parts[0].Data, data) {
		t.Fatal("replacement changed the image")
	}
	otherTurn := newTurnInlineImages(workspace, inlineFileLimit)
	if _, err := otherTurn.register(
		[]string{path},
	); err == nil ||
		inlineParts(markers[0], otherTurn.registered)[0].Data != nil {
		t.Fatal("image crossed turns")
	}
	r.close()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("temporary output retained")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal(err)
	}
}

func TestInlineMediaProvenanceAndLimits(t *testing.T) {
	workspace := t.TempDir()
	store := media.NewFileMediaStore()
	r := newTurnInlineImages(workspace, inlineFileLimit)
	defer r.close()
	path := filepath.Join(workspace, "plot.jpg")
	data := inlineTestImage(t, path, true)
	ref, err := store.Store(path, media.MediaMeta{Source: "tool:plot"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	refs := []string{ref}
	r.recordMedia(store, "other", refs, nil)
	r.recordMedia(store, "plot", refs, refs)
	if _, err := r.register(refs); err == nil {
		t.Fatal("accepted inbound or unrelated image")
	}
	r.recordMedia(store, "plot", refs, nil)
	markers, err := r.register(refs)
	if err != nil || !bytes.Equal(inlineParts(markers[0], r.registered)[0].Data, data) {
		t.Fatal("eligible tool image rejected")
	}
	for i := range inlineImageLimit {
		file := filepath.Join(workspace, fmt.Sprintf("%d.png", i))
		inlineTestImage(t, file, false)
		r.record(file, "")
	}
	if len(r.snapshots) != 5 || r.sources["4.png"] != "" {
		t.Fatal("wrong per-turn count")
	}
	limited := newTurnInlineImages(workspace, len(data)-1)
	defer limited.close()
	limited.record(path, "")
	limited.maxBytes = inlineFileLimit
	limited.bytes = inlineByteLimit - int64(len(data)) + 1
	limited.record(path, "")
	if len(limited.snapshots) != 0 {
		t.Fatal("accepted oversized image")
	}
}

func TestInlineRejectsInvalidFiles(t *testing.T) {
	workspace := t.TempDir()
	r := newTurnInlineImages(workspace, inlineFileLimit)
	defer r.close()
	file := filepath.Join(workspace, "image.png")
	data := inlineTestImage(t, file, false)
	link := filepath.Join(workspace, "link.png")
	if err := os.Symlink(file, link); err == nil {
		r.record(link, "")
	}
	for _, bad := range [][]byte{data[:len(data)/2], []byte("GIF89a"), []byte("<svg/>"), bytes.Replace(data, []byte("IDAT"), []byte("acTL"), 1)} {
		if err := os.WriteFile(file, bad, 0o600); err != nil {
			t.Fatal(err)
		}
		r.record(file, "")
	}
	if len(r.snapshots) != 0 {
		t.Fatal("invalid image captured")
	}
}

type inlineTestStream struct {
	recordedTurnStream
	parts []bus.InlinePart
}

func (s *inlineTestStream) SupportsInlineImages() bool { return true }
func (s *inlineTestStream) FinalizeInline(_ context.Context, parts []bus.InlinePart) error {
	s.parts = append(s.parts, parts...)
	return nil
}

type inlineTestProvider struct{ configuredStreamingProvider }

func (p *inlineTestProvider) ChatStreamEvents(
	_ context.Context,
	messages []providers.Message,
	_ []providers.ToolDefinition,
	_ string,
	_ map[string]any,
	onChunk func(providers.StreamChunk),
) (*providers.LLMResponse, error) {
	p.eventCalls++
	var result string
	for _, msg := range messages {
		if msg.Role == "tool" {
			result = msg.Content
		}
	}
	call := providers.ToolCall{Type: "function"}
	switch p.eventCalls {
	case 1:
		call.ID, call.Name = "render", "exec"
		call.Arguments = map[string]any{"action": "run", "command": `cp source.png "$PICOCLAW_INLINE_DIR/chart.png"`}
	case 2:
		path := regexp.MustCompile(`media/inline-[a-zA-Z0-9]+/chart\.png`).FindString(result)
		if path == "" {
			return &providers.LLMResponse{Content: "missing chart: " + result}, nil
		}
		call.ID, call.Name = "register", "message"
		call.Arguments = map[string]any{
			"purpose": "inline",
			"media":   []any{map[string]any{"path": path, "type": "image"}},
		}
	default:
		marker := regexp.MustCompile(`!\[Image\]\(pico-inline:img[a-zA-Z0-9]+\)`).FindString(result)
		if marker == "" {
			return &providers.LLMResponse{Content: "missing marker: " + result}, nil
		}
		text := "before " + strings.Replace(marker, "Image", "chart", 1) + " after"
		onChunk(providers.StreamChunk{Content: text[:len(text)-10]})
		onChunk(providers.StreamChunk{Content: text})
		return &providers.LLMResponse{Content: text}, nil
	}
	return &providers.LLMResponse{ToolCalls: []providers.ToolCall{call}}, nil
}

func TestInlineScriptToFinalCard(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	cfg := taskProgressConfig(t)
	cfg.Tools.Message.MediaEnabled = true
	cfg.Tools.Exec.AllowRemote = true
	for _, name := range []string{"exec", "message"} {
		if err := cfg.Tools.SetToolChatScope(name, true, false); err != nil {
			t.Fatal(err)
		}
	}
	cfg.Channels["office"] = &config.Channel{
		Type:     config.ChannelFeishu,
		Enabled:  true,
		Settings: config.RawNode(`{"streaming":{"enabled":true},"step_push_mode":"card","inline_images":true}`),
	}
	if err := config.InitChannelList(cfg.Channels); err != nil {
		t.Fatal(err)
	}
	b := bus.NewMessageBus()
	stream := &inlineTestStream{}
	b.SetStreamDelegate(configuredStreamingDelegate{streamer: stream})
	al := NewAgentLoop(cfg, b, &inlineTestProvider{})
	t.Cleanup(al.Close)
	cm := &recordingChannelManager{}
	al.channelManager = cm
	agent := al.GetRegistry().GetDefaultAgent()
	data := inlineTestImage(t, filepath.Join(agent.Workspace, "source.png"), false)
	opts := configuredStreamingProcessOptions("office")
	opts.NoHistory, opts.SendResponse = false, true
	opts.Dispatch.InboundContext = &bus.InboundContext{
		Channel:   "office",
		ChatID:    opts.ChatID,
		ChatType:  "private",
		MessageID: "om_inline",
	}
	answer, err := al.runAgentLoop(t.Context(), agent, opts)
	if err != nil || len(stream.parts) != 3 || !bytes.Equal(stream.parts[1].Data, data) ||
		stream.parts[1].Caption != "chart" {
		t.Fatalf("answer=%q err=%v parts=%d", answer, err, len(stream.parts))
	}
	if len(cm.confirmed) != 0 || len(b.OutboundChan()) != 0 || len(stream.finalized) != 0 {
		t.Fatal("duplicate message or ordinary final")
	}
	if len(stream.updates) == 0 || strings.Contains(strings.Join(stream.updates, ""), "pico-inline") {
		t.Fatalf("bad preview: %v", stream.updates)
	}
	history := agent.Sessions.GetHistory(opts.SessionKey)
	if len(history) == 0 || history[len(history)-1].Content != "before chart after" {
		t.Fatalf("bad final answer: %q", answer)
	}
	for _, msg := range history {
		if strings.Contains(msg.Content, "pico-inline:") {
			t.Fatal("temporary marker persisted")
		}
	}
}
