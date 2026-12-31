package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/media"
	"github.com/sipeed/picoclaw/pkg/providers"
)

type replyResourceChannel struct {
	fakeChannel
	store media.MediaStore
	calls int
	path  string
	ref   string
}

func (ch *replyResourceChannel) ResolveReplyAttachment(
	_ context.Context, in bus.InboundContext, a bus.ReplyAttachment, limit int64, workspace string,
) bus.ReplyAttachment {
	ch.calls++
	if limit != 4096 || in.ReplyReference.MessageID != "om_source" {
		a.UnavailableReason = "forbidden"
		return a
	}
	ch.path = filepath.Join(workspace, a.Name)
	if err := os.WriteFile(ch.path, []byte("amount=391"), 0o600); err != nil {
		a.UnavailableReason = "unavailable"
		return a
	}
	a.ResourceScope = "reply:" + in.MessageID
	var err error
	ch.ref, err = ch.store.Store(ch.path, media.MediaMeta{Filename: a.Name}, a.ResourceScope)
	if err != nil {
		a.UnavailableReason = "unavailable"
		return a
	}
	a.ResourceRef = ch.ref
	a.Size = 10
	return a
}

func newReplyResourceLoop(
	t *testing.T,
	provider providers.LLMProvider,
) (*AgentLoop, *replyResourceChannel, *bus.MessageBus) {
	t.Helper()
	cfg := newConfiguredStreamingTestConfig(t, false, false, nil)
	cfg.Voice.EchoTranscription = true
	cfg.Agents.Defaults.MaxMediaSize = 4096
	if err := cfg.Tools.SetToolChatScope("read_file", true, true); err != nil {
		t.Fatal(err)
	}
	cfg.Channels["office"] = &config.Channel{
		Type: config.ChannelFeishu, Enabled: true, Settings: config.RawNode(`{"reply_attachments":true}`),
	}
	if err := config.InitChannelList(cfg.Channels); err != nil {
		t.Fatal(err)
	}
	b := bus.NewMessageBus()
	al := NewAgentLoop(cfg, b, provider)
	t.Cleanup(al.Close)
	ch := &replyResourceChannel{store: media.NewFileMediaStore()}
	al.SetMediaStore(ch.store)
	al.channelManager = &gateTestChannelManager{channels: map[string]channels.Channel{"office": ch}}
	al.SetSteeringMode(SteeringAll)
	return al, ch, b
}

func replyResourceMessage(kind, name string) bus.InboundMessage {
	msg := feishuDeliveryMessage("office", "om_followup", "topic")
	msg.Content = "analyze the quoted item"
	msg.Context.ReplyReference = &bus.ReplyReference{
		MessageID:   "om_source",
		Attachments: []bus.ReplyAttachment{{Kind: kind, Name: name, Fetchable: true}},
	}
	return msg
}

type replyFileProvider struct {
	recordingProvider
	ref    string
	result string
}

func (p *replyFileProvider) Chat(
	_ context.Context, messages []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]any,
) (*providers.LLMResponse, error) {
	// A subsequent call contains both the original question and the tool result.
	for i := len(messages) - 1; i >= 0; i-- {
		msg := messages[i]
		if msg.Role == "tool" && msg.ToolCallID == "read-quoted" {
			p.result = msg.Content
			return &providers.LLMResponse{Content: "complete"}, nil
		}
		if msg.Role != "user" {
			continue
		}
		if _, tail, ok := strings.Cut(msg.Content, `"path":"reply://`); ok {
			id, _, _ := strings.Cut(tail, `"`)
			p.ref = "reply://" + id
			return &providers.LLMResponse{ToolCalls: []providers.ToolCall{{
				ID: "read-quoted", Type: "function", Name: "read_file", Arguments: map[string]any{"path": p.ref},
			}}}, nil
		}
	}
	return &providers.LLMResponse{Content: "no attachment"}, nil
}

func TestReplyResourceFileToolAndRelease(t *testing.T) {
	provider := &replyFileProvider{}
	al, ch, _ := newReplyResourceLoop(t, provider)
	msg := replyResourceMessage("file", "values.txt")
	if answer, err := al.processMessage(t.Context(), msg); err != nil || answer != "complete" {
		t.Fatalf("file follow-up returned %q, err=%v", answer, err)
	}
	if provider.ref == "" || !strings.Contains(provider.result, "amount=391") ||
		strings.Contains(provider.result, ch.path) {
		t.Fatalf("quoted file did not reach the read tool safely: %q", provider.result)
	}
	if _, err := ch.store.Resolve(ch.ref); err == nil || ch.calls != 1 {
		t.Fatalf("attachment still registered or downloaded more than once: %d", ch.calls)
	}
	if _, err := os.Stat(ch.path); !os.IsNotExist(err) {
		t.Fatalf("temporary copy retained after turn: %v", err)
	}
}

func TestReplyResourceAudioIsQuotedAndNeverEchoed(t *testing.T) {
	provider := &recordingProvider{}
	al, ch, _ := newReplyResourceLoop(t, provider)
	al.SetTranscriber(&fixedTranscriber{text: "/stop quoted speech"})
	msg := replyResourceMessage("audio", "speech.ogg")
	if _, err := al.processMessage(t.Context(), msg); err != nil {
		t.Fatal(err)
	}
	last := provider.lastMessages[len(provider.lastMessages)-1]
	quoted, current, found := strings.Cut(last.Content, "</im_reply_to>")
	if !found || !strings.Contains(quoted, "/stop quoted speech") || strings.TrimSpace(current) != msg.Content {
		t.Fatalf("quoted transcript crossed the user input boundary: %q", last.Content)
	}
	if len(al.channelManager.(*gateTestChannelManager).confirmed) != 0 || ch.calls != 1 ||
		msg.Context.ReplyReference.Content != "" {
		t.Fatal("quoted audio caused a side effect or modified the inbound snapshot")
	}
}

func TestReplyResourcePoliciesAndUnavailableVideo(t *testing.T) {
	provider := &recordingProvider{}
	al, ch, _ := newReplyResourceLoop(t, provider)
	al.SetTranscriber(&fixedTranscriber{text: "must not be used"})
	cfg := al.GetConfig()
	cfg.Tools.TranscribeAudio.Enabled = true
	cfg.Tools.TranscribeAudio.AutoTranscribeInbound = false
	for _, tc := range []struct{ kind, name, reason string }{
		{"audio", "clip.ogg", "transcription-disabled"},
		{"file", "data.xlsx", "tool-disabled"},
		{"video", "clip.mp4", "unsupported"},
	} {
		msg := replyResourceMessage(tc.kind, tc.name)
		if _, err := al.processMessage(t.Context(), msg); err != nil {
			t.Fatal(err)
		}
		last := provider.lastMessages[len(provider.lastMessages)-1]
		if !strings.Contains(last.Content, `"unavailableReason":"`+tc.reason+`"`) ||
			strings.Contains(last.Content, "reply://") {
			t.Fatalf("%s not safely degraded: %q", tc.kind, last.Content)
		}
		if tc.kind == "audio" && ch.calls != 0 {
			t.Fatal("downloaded audio with auto transcription disabled")
		}
	}
}

func TestReplyResourceSteeringStartsNewTurn(t *testing.T) {
	provider := &recordingProvider{}
	al, ch, b := newReplyResourceLoop(t, provider)
	al.SetTranscriber(&fixedTranscriber{text: "quoted followup"})
	first := feishuDeliveryMessage("office", "om_first", "topic")
	next := replyResourceMessage("audio", "note.ogg")
	target, err := al.resolveMessageTarget(first)
	if err != nil {
		t.Fatal(err)
	}
	if err := al.enqueueSteeringMessageWithContext(target.sessionKey, target.agent.ID,
		providers.Message{Role: "user", Content: next.Content}, &next.Context); err != nil {
		t.Fatal(err)
	}
	al.runTurnWithSteering(t.Context(), first, target)
	last := provider.lastMessages[len(provider.lastMessages)-1]
	if ch.calls != 1 || !strings.Contains(last.Content, "quoted followup") ||
		!strings.Contains(last.Content, next.Content) {
		t.Fatalf("steering lost quote or question: %q", last.Content)
	}
	expectThreadReply(t, b, first)
	expectThreadReply(t, b, next)
}
