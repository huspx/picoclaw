//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/logger"
)

const (
	defaultStreamThrottleSeconds = 1
	defaultStreamMinGrowthChars  = 20
)

// Finalization and explicit Cancel need their own cleanup budget. CloseTurn
// already receives a bounded context from the agent and must keep its deadline.
func streamCleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
}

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
	if target.BotSender {
		return nil, fmt.Errorf("feishu: bot requests use a plain text reply")
	}
	turnID := bus.StreamTurnID(ctx)
	opts, err := c.outboundSendOptions(bus.OutboundMessage{ChatID: chatID, Context: target, TurnID: turnID})
	if err != nil {
		return nil, err
	}
	var stream bus.TurnStreamer
	// Native COT accepts a chat ID only. Select the fallback before its first
	// request so even the initial progress bubble stays in the thread.
	live := isLivePushMode(c.config.StepPushMode)
	if opts.replyInThread {
		ordinary := live && isMessagesOnlyPushMode(c.config.LiveFallback)
		logger.DebugCF("feishu", "Thread reply selected", map[string]any{
			"channel": c.Name(), "turn_id": turnID, "chat_id": chatID, "live_fallback": live,
			"reply_to": opts.replyToMessageID, "root_id": target.Raw["root_id"], "ordinary": ordinary,
			"thread_id": target.ThreadID(),
		})
		if ordinary {
			return nil, fmt.Errorf("feishu: using ordinary thread reply")
		}
	}
	if live && !opts.replyInThread {
		stream = newLiveCotStreamer(c, chatID)
	} else {
		stream = newCardKitStream(c, chatID, opts)
	}
	return &feishuTurnStream{TurnStreamer: stream}, nil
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

func (s *feishuTurnStream) SupportsInlineImages() bool {
	stream, ok := s.TurnStreamer.(bus.InlineStreamer)
	return ok && stream.SupportsInlineImages()
}

func (s *feishuTurnStream) FinalizeInline(ctx context.Context, parts []bus.InlinePart) error {
	stream, ok := s.TurnStreamer.(bus.InlineStreamer)
	if !ok || !stream.SupportsInlineImages() {
		return fmt.Errorf("feishu: inline images unavailable")
	}
	converted := make([]bus.InlinePart, len(parts))
	copy(converted, parts)
	for i := range converted {
		if converted[i].ID == "" {
			converted[i].Markdown = cardBody(converted[i].Markdown, true)
		}
	}
	return stream.FinalizeInline(ctx, converted)
}
