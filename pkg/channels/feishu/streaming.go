//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"errors"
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
	if target.ChatType == "group" && (c.config.ReplyInThread ||
		(c.config.AutoTopicOnMention && (target.Mentioned || target.TopicID != "" || target.Raw["thread_id"] != ""))) {
		return nil, fmt.Errorf("feishu thread requires ordinary reply")
	}
	stream := &feishuTurnStream{}
	if isLivePushMode(c.config.StepPushMode) {
		stream.TurnStreamer = newLiveCotStreamer(c, chatID)
		if !isMessagesOnlyPushMode(c.config.LiveFallback) {
			stream.cardFallback = func() bus.TurnStreamer {
				return newCardKitStream(c, chatID, feishuSendOptions{})
			}
		}
	} else {
		stream.TurnStreamer = newCardKitStream(c, chatID, feishuSendOptions{})
	}
	return stream, nil
}

func isMessagesOnlyPushMode(mode string) bool {
	return strings.EqualFold(strings.TrimSpace(mode), "messages")
}

type feishuTurnStream struct {
	bus.TurnStreamer
	cardFallback func() bus.TurnStreamer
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
	text := cardBody(content, true)
	err := s.TurnStreamer.Finalize(ctx, text)
	if s.cardFallback == nil || !errors.Is(err, bus.ErrStreamFallback) || ctx.Err() != nil {
		return err
	}
	// Only an explicit COT creation rejection permits a second transport.
	s.TurnStreamer = s.cardFallback()
	s.cardFallback = nil
	return s.TurnStreamer.Finalize(ctx, text)
}
