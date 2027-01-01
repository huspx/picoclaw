package agent

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
)

type inboundMediaRecoverer interface {
	RecoverInboundMedia(
		ctx context.Context,
		in bus.InboundContext,
		refs []string,
		missing []bool,
		scope string,
		maxBytes int64,
	) ([]string, []string)
}

// recoverInboundMedia resolves only expired Feishu references, keeping each
// segment's attachment ordinals and lifecycle scope together.
func (al *AgentLoop) recoverInboundMedia(ctx context.Context, msg bus.InboundMessage) bus.InboundMessage {
	cfg := al.GetConfig()
	if cfg == nil || channelTypeForTurn(cfg, msg.Context.Channel) != config.ChannelFeishu || len(msg.Media) == 0 {
		return msg
	}
	if len(msg.Context.Segments) > 0 && !validInboundSegmentMedia(msg) {
		return msg
	}
	stale := false
	for _, ref := range msg.Media {
		if strings.HasPrefix(ref, "media://") && !inboundMediaUsable(al, ref) {
			stale = true
			break
		}
	}
	if !stale {
		return msg
	}
	var recoverer inboundMediaRecoverer
	if al.channelManager != nil {
		if ch, ok := al.channelManager.GetChannel(msg.Context.Channel); ok {
			recoverer, _ = ch.(inboundMediaRecoverer)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	original := msg.Media
	msg.Media = make([]string, 0, len(original))
	segments := append([]bus.InboundSegment(nil), msg.Context.Segments...)
	multi := len(segments) > 0
	if !multi {
		segments = []bus.InboundSegment{
			{
				MessageID:  msg.Context.MessageID,
				SenderID:   msg.Context.SenderID,
				Content:    msg.Content,
				MediaScope: msg.MediaScope,
				MediaCount: len(original),
			},
		}
	}
	for i := range segments {
		segment := &segments[i]
		refs := original[segment.MediaStart : segment.MediaStart+segment.MediaCount]
		missing := make([]bool, len(refs))
		needs := false
		for j, ref := range refs {
			if !strings.HasPrefix(ref, "media://") {
				continue
			}
			missing[j] = !inboundMediaUsable(al, ref)
			needs = needs || missing[j]
		}
		var replacements, reasons []string
		if needs && recoverer != nil && segment.SenderID == msg.Context.SenderID {
			in := msg.Context
			in.MessageID, in.SenderID = segment.MessageID, segment.SenderID
			if multi {
				in.Raw = make(map[string]string, len(msg.Context.Raw)+1)
				for key, value := range msg.Context.Raw {
					in.Raw[key] = value
				}
				in.Raw["inbound_media_fingerprint"] = segment.MediaFingerprint
			}
			replacements, reasons = recoverer.RecoverInboundMedia(
				ctx,
				in,
				refs,
				missing,
				segment.MediaScope,
				int64(cfg.Agents.Defaults.GetMaxMediaSize()),
			)
		}
		segment.MediaStart = len(msg.Media)
		for j, ref := range refs {
			if missing[j] {
				if j < len(replacements) && replacements[j] != "" && inboundMediaUsable(al, replacements[j]) {
					ref = replacements[j]
				} else {
					reason := "unavailable"
					if j < len(reasons) && reasons[j] != "" {
						reason = reasons[j]
					}
					segment.Content += fmt.Sprintf("\n[Unavailable attachment in this message: %s]", reason)
					continue
				}
			}
			msg.Media = append(msg.Media, ref)
		}
		segment.MediaCount = len(msg.Media) - segment.MediaStart
	}
	if multi {
		msg.Context.Segments = segments
		if len(segments) == 1 {
			msg.Content = segments[0].Content
		}
	} else {
		msg.Content = segments[0].Content
	}
	return msg
}

func inboundMediaUsable(al *AgentLoop, ref string) bool {
	if al.mediaStore == nil {
		return false
	}
	path, err := al.mediaStore.Resolve(ref)
	if err != nil {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
