package agent

import (
	"context"
	"crypto/rand"
	"path/filepath"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/media"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/utils"
)

const (
	quotedReadReceipt         = "[Quoted attachment read for this turn only. Contents omitted.]"
	inlineRegistrationReceipt = "[Images registered for this turn only. Not sent separately.]"
)

// A context-window retry rebuilds the active tail from persisted receipts.
// Only the matching live turn can supply their temporary contents.
func restoreTurnToolResults(tail, live []providers.Message) {
	for i, msg := range tail {
		if msg.Role != "tool" || (msg.Content != quotedReadReceipt && msg.Content != inlineRegistrationReceipt) ||
			msg.ToolCallID == "" {
			continue
		}
		for _, result := range live {
			if result.Role == "tool" && result.ToolCallID == msg.ToolCallID {
				tail[i].Content = result.Content
				break
			}
		}
	}
}

// Only the originating channel can verify the parent message and fetch its resource.
type replyAttachmentResolver interface {
	ResolveReplyAttachment(
		ctx context.Context, in bus.InboundContext, attachment bus.ReplyAttachment, maxBytes int64, workspace string,
	) bus.ReplyAttachment
}

type turnReplyResources struct {
	reference *bus.ReplyReference
	paths     map[string]string
	scopes    []string
}

func (r *turnReplyResources) release(store media.MediaStore) {
	for _, scope := range r.scopes {
		if err := store.ReleaseAll(scope); err != nil {
			logger.WarnCF("agent", "Failed to release quoted attachment", map[string]any{"reason": "cleanup_failed"})
		}
	}
}

func needsReplyAttachment(in *bus.InboundContext) bool {
	if in == nil || in.ReplyReference == nil {
		return false
	}
	for _, a := range in.ReplyReference.Attachments {
		if a.Fetchable {
			return true
		}
	}
	return false
}

func replyFileTool(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".docx", ".xlsx", ".pptx":
		return "read_office"
	case ".pdf", ".zip", ".rar", ".7z", ".xls", ".doc", ".ppt":
		return ""
	default:
		return "read_file"
	}
}

func (al *AgentLoop) replyResolver(in *bus.InboundContext, cfg *config.Config) replyAttachmentResolver {
	if al.channelManager == nil || al.mediaStore == nil || in.MessageID == "" || in.ChatID == "" ||
		in.SenderID == "" || in.SenderID == "unknown" || in.ReplyReference.MessageID == "" {
		return nil
	}
	instance := cfg.Channels.Get(in.Channel)
	if instance == nil || !instance.Enabled || channelTypeForTurn(cfg, in.Channel) != config.ChannelFeishu {
		return nil
	}
	decoded, err := instance.GetDecoded()
	settings, ok := decoded.(*config.FeishuSettings)
	if err != nil || !ok || !settings.ReplyAttachments {
		return nil
	}
	ch, ok := al.channelManager.GetChannel(in.Channel)
	if !ok {
		return nil
	}
	resolver, _ := ch.(replyAttachmentResolver)
	return resolver
}

// Resolve only after command handling and admission to a turn. The inbound
// snapshot stays unchanged for history, queue replay and delivery routing.
func (al *AgentLoop) prepareReplyResources(ctx context.Context, ts *turnState) *turnReplyResources {
	in := ts.opts.Dispatch.InboundContext
	resources := &turnReplyResources{reference: cloneReplyReference(in.ReplyReference)}
	cfg := al.GetConfig()
	resolver := al.replyResolver(in, cfg)
	remaining := int64(min(20<<20, cfg.Agents.Defaults.GetMaxMediaSize()))
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	// A Feishu file, audio or video message has a single resource. Keep the
	// aggregate budget even when a replayed snapshot contains more entries.
	for i := range resources.reference.Attachments {
		a := &resources.reference.Attachments[i]
		if !a.Fetchable {
			continue
		}
		if resolver == nil {
			a.UnavailableReason = "unavailable"
			continue
		}
		if i >= 4 || remaining <= 0 {
			a.UnavailableReason = "too-large"
			continue
		}
		if ctx.Err() != nil {
			a.UnavailableReason = "timeout"
			continue
		}
		if a.Kind == "audio" &&
			(al.transcriber == nil || !al.autoTranscriptionAllowed(bus.InboundMessage{Context: *in})) {
			a.UnavailableReason = "transcription-disabled"
			continue
		}
		resolved := resolver.ResolveReplyAttachment(ctx, *in, *a, remaining, ts.workspace)
		if resolved.ResourceScope != "" {
			resources.scopes = append(resources.scopes, resolved.ResourceScope)
		}
		if resolved.UnavailableReason != "" {
			a.UnavailableReason = resolved.UnavailableReason
			continue
		}
		remaining -= resolved.Size
		if remaining < 0 || resolved.Kind != a.Kind {
			a.UnavailableReason = "unavailable"
			continue
		}
		a.Name = resolved.Name
		a.UnavailableReason = al.consumeReplyAttachment(ctx, ts, resources, a, resolved.ResourceRef)
	}
	return resources
}

func (al *AgentLoop) consumeReplyAttachment(
	ctx context.Context, ts *turnState, resources *turnReplyResources, a *bus.ReplyAttachment, ref string,
) string {
	path, meta, err := al.mediaStore.ResolveWithMeta(ref)
	if err != nil {
		return "unavailable"
	}
	switch a.Kind {
	case "file":
		tool := replyFileTool(a.Name)
		if tool == "" {
			return "unsupported"
		}
		if !agentHasTool(ts.agent, tool) || !turnProfileToolAllowed(ts.profile, tool) ||
			!al.GetConfig().Tools.ToolAllowsChat(tool, chatKindFromType(ts.opts.Dispatch.InboundContext)) {
			return "tool-disabled"
		}
		if resources.paths == nil {
			resources.paths = make(map[string]string)
		}
		a.ResourceRef = "reply://" + rand.Text()
		resources.paths[a.ResourceRef] = path
	case "audio":
		if !utils.IsAudioFile(meta.Filename, meta.ContentType) {
			return "unsupported"
		}
		result, transcribeErr := al.transcriber.Transcribe(ctx, path)
		if ctx.Err() != nil {
			return "timeout"
		}
		if transcribeErr != nil || result == nil || strings.TrimSpace(result.Text) == "" {
			return "transcription-failed"
		}
		resources.reference.Content = strings.TrimSpace(result.Text)
	default:
		// Current providers cannot consume a video without exposing its local path.
		return "unsupported"
	}
	return ""
}
