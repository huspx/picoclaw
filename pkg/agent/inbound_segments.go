package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/sipeed/picoclaw/pkg/bus"
)

func validInboundSegmentMedia(msg bus.InboundMessage) bool {
	next := 0
	for _, segment := range msg.Context.Segments {
		if segment.MediaStart != next || segment.MediaCount < 0 || segment.MediaCount > len(msg.Media)-next {
			return false
		}
		next += segment.MediaCount
	}
	return next == len(msg.Media)
}

// prepareInboundSegments keeps each segment's text next to its own media
// ordinals while preserving the original segment descriptors as source evidence.
func (al *AgentLoop) prepareInboundSegments(ctx context.Context, msg bus.InboundMessage) (bus.InboundMessage, bool) {
	content := make([]string, 0, len(msg.Context.Segments))
	var media []string
	var transcripts []string
	hadAudio := false
	for _, segment := range msg.Context.Segments {
		part := msg
		part.Content = segment.Content
		part.Media = msg.Media[segment.MediaStart : segment.MediaStart+segment.MediaCount]
		part.MediaScope = segment.MediaScope
		var transcribed bool
		part, transcribed = al.transcribeAudioInSegment(ctx, part, &transcripts)
		hadAudio = hadAudio || transcribed
		text := part.Content
		if len(part.Media) > 0 {
			var ordinals []string
			for i := range part.Media {
				ordinals = append(ordinals, fmt.Sprint(len(media)+i+1))
			}
			if text != "" {
				text += "\n"
			}
			text += "[Attachments: " + strings.Join(ordinals, ", ") + "]"
		}
		content = append(content, text)
		media = append(media, part.Media...)
	}
	msg.Content = strings.Join(content, "\n")
	msg.Media = media
	if hadAudio {
		al.sendTranscriptionFeedback(ctx, &msg, transcripts)
	}
	return msg, hadAudio
}
