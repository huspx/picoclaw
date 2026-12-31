//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"cmp"
	"fmt"
	"strings"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/logger"
)

type topicRoot struct {
	chatID string
	rootID string
}

func (c *FeishuChannel) autoTopicMention(message *larkim.EventMessage) bool {
	if c == nil || c.config == nil || !c.config.AutoTopicOnMention || message == nil ||
		stringValue(message.ThreadId) == "" {
		return false
	}
	root := cmp.Or(stringValue(message.RootId), stringValue(message.ParentId))
	_, ok := c.autoTopicRoots.Load(topicRoot{stringValue(message.ChatId), root})
	return ok
}

func (c *FeishuChannel) threadPolicy(in *bus.InboundContext) (thread, auto bool) {
	if c.config == nil || in == nil {
		return false, false
	}
	kind := cmp.Or(strings.TrimSpace(in.ChatType), strings.TrimSpace(in.Raw["chat_type"]))
	if !strings.EqualFold(kind, "group") {
		return false, false
	}
	auto = c.config.AutoTopicOnMention && (in.Mentioned || strings.TrimSpace(in.TopicID) != "" ||
		strings.TrimSpace(in.Raw["thread_id"]) != "")
	return c.config.ReplyInThread || auto, auto
}

// Reply to this turn's message even inside an existing thread. Feishu resolves
// its root. A thread ID is not a valid IM message ID.
func threadReplyTarget(in *bus.InboundContext) string {
	return cmp.Or(strings.TrimSpace(in.MessageID), strings.TrimSpace(in.Raw["root_id"]),
		strings.TrimSpace(in.ReplyToMessageID))
}

func (c *FeishuChannel) outboundSendOptions(msg bus.OutboundMessage) (feishuSendOptions, error) {
	in := &msg.Context
	if (in.ChatID != "" && in.ChatID != msg.ChatID) || (in.Channel != "" && in.Channel != c.Name()) {
		return feishuSendOptions{}, c.threadRouteError(msg, "target_mismatch")
	}
	thread, auto := c.threadPolicy(in)
	if !thread {
		return feishuSendOptions{}, nil
	}
	target := cmp.Or(threadReplyTarget(in), strings.TrimSpace(msg.ReplyToMessageID))
	if target == "" {
		return feishuSendOptions{}, c.threadRouteError(msg, "missing_reply_target")
	}
	opts := feishuSendOptions{replyInThread: true, replyToMessageID: target}
	if auto {
		opts.autoTopicRoot = cmp.Or(strings.TrimSpace(in.Raw["root_id"]), target)
	}
	return opts, nil
}

func (c *FeishuChannel) threadRouteError(msg bus.OutboundMessage, reason string) error {
	logger.WarnCF("feishu", "Reply route rejected", map[string]any{
		"channel": c.Name(), "chat_id": msg.ChatID, "turn_id": msg.TurnID, "reason": reason,
		"message_id": msg.Context.MessageID, "root_id": msg.Context.Raw["root_id"],
		"thread_id": cmp.Or(msg.Context.TopicID, msg.Context.Raw["thread_id"]),
	})
	return fmt.Errorf("feishu: %s: %w", reason, channels.ErrSendFailed)
}

// ToolFeedbackMessageChatID gives Manager and Send the same tracking key so
// another thread cannot edit or dismiss this turn's feedback card.
func (c *FeishuChannel) ToolFeedbackMessageChatID(chatID string, in *bus.InboundContext) string {
	if thread, _ := c.threadPolicy(in); thread {
		return chatID + "\x00" + threadReplyTarget(in)
	}
	return chatID
}
