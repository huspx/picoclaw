//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"fmt"
	"strings"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
)

const (
	defaultStreamThrottleSeconds = 1
	defaultStreamMinGrowthChars  = 20
)

// BeginStream is lazy: the first model request may contain only tool calls.
func (c *FeishuChannel) BeginStream(ctx context.Context, chatID string) (channels.Streamer, error) {
	if c == nil || c.config == nil || !c.config.Streaming.Enabled || isMessagesOnlyPushMode(c.config.StepPushMode) {
		return nil, fmt.Errorf("feishu streaming disabled")
	}
	if !c.IsRunning() {
		return nil, channels.ErrNotRunning
	}
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return nil, fmt.Errorf("feishu streaming unavailable: empty chat id")
	}
	target := bus.StreamTarget(ctx)
	if target.ChatID != "" && target.ChatID != chatID {
		return nil, fmt.Errorf("feishu stream target does not match chat")
	}
	// Until both streaming protocols can guarantee thread delivery, use the
	// ordinary reply path. Never infer a stream target from lastInbound.
	if c.requiresThreadReply(target) {
		return nil, fmt.Errorf("feishu thread requires ordinary reply")
	}
	var stream bus.TurnStreamer
	if isLivePushMode(c.config.StepPushMode) {
		stream = newLiveCotStreamer(c, chatID)
	} else {
		stream = newCardKitStream(c, chatID, feishuSendOptions{})
	}
	return &feishuTurnStream{TurnStreamer: stream}, nil
}

func (c *FeishuChannel) requiresThreadReply(target bus.InboundContext) bool {
	return target.ChatType == "group" && (c.config.ReplyInThread ||
		(c.config.AutoTopicOnMention && (target.Mentioned || target.TopicID != "" || target.Raw["thread_id"] != "")))
}

func isMessagesOnlyPushMode(mode string) bool {
	return strings.EqualFold(strings.TrimSpace(mode), "messages")
}

type feishuTurnStream struct {
	bus.TurnStreamer
}

// The model emits cumulative strings. Hold back an unfinished marker instead
// of displaying a fragment and later deleting it from the card.
func cardBody(content string, final bool) string {
	const marker = channels.MessageSplitMarker
	if !final {
		if i := strings.LastIndexByte(
			content,
			marker[0],
		); i >= 0 && len(content)-i < len(marker) &&
			strings.HasPrefix(marker, content[i:]) {
			content = content[:i]
		}
	}
	return strings.ReplaceAll(content, marker, "\n\n")
}

func (s *feishuTurnStream) Update(ctx context.Context, content string) error {
	text := cardBody(content, false)
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return s.TurnStreamer.Update(ctx, text)
}

func (s *feishuTurnStream) Finalize(ctx context.Context, content string) error {
	return s.TurnStreamer.Finalize(ctx, cardBody(content, true))
}
