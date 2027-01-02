// PicoClaw - Ultra-lightweight personal AI agent

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/utils"
)

type turnStreamError struct{ error }

func (e turnStreamError) Unwrap() error { return e.error }

func (al *AgentLoop) maybePublishError(
	ctx context.Context,
	msg *bus.InboundMessage,
	sessionKey string,
	err error,
) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	// The managed card already carries the failure or has an unknown receipt.
	var streamErr turnStreamError
	if !errors.As(err, &streamErr) {
		al.publishInboundResponse(ctx, msg, sessionKey, formatProcessingError(err))
	}
	return true
}

func (al *AgentLoop) publishInboundResponse(ctx context.Context, msg *bus.InboundMessage, sessionKey, response string) {
	if channelTypeForTurn(al.GetConfig(), msg.Channel) == config.ChannelFeishu {
		target := outboundContextFromInbound(&msg.Context, msg.Channel, msg.ChatID, "")
		al.publishResponseToContext(ctx, target, sessionKey, response)
		return
	}
	al.PublishResponseIfNeeded(ctx, msg.Channel, msg.ChatID, sessionKey, response)
}

type turnDelivery struct {
	msg     bus.OutboundMessage
	handled bool
}

func newTurnDelivery(msg bus.InboundMessage) turnDelivery {
	outbound := bus.InboundContext{Channel: msg.Channel, ChatID: msg.ChatID, ChatType: msg.Context.ChatType}
	if msg.Context.BotSender {
		outbound = outboundContextFromInbound(&msg.Context, msg.Channel, msg.ChatID, "")
	}
	return turnDelivery{msg: bus.OutboundMessage{
		Context:    outbound,
		SessionKey: msg.SessionKey,
	}}
}

func (al *AgentLoop) publishTurnReply(ctx context.Context, delivery turnDelivery, response string) {
	if delivery.handled {
		return
	}
	msg := delivery.msg
	msg.Content = GuardAssistantText(response, al.botLanguage())
	if msg.Content == "" {
		return
	}
	markFinalOutbound(&msg)
	fields := map[string]any{
		"channel": msg.Context.Channel, "agent_id": msg.AgentID, "turn_id": msg.TurnID,
		"session_digest": logSafeDigest(msg.SessionKey),
	}
	if err := al.bus.PublishOutbound(ctx, msg); err != nil {
		logger.WarnCF("agent", "Failed to queue final response", fields)
		return
	}
	logger.InfoCF("agent", "Queued final response", fields)
}

func (al *AgentLoop) PublishResponseIfNeeded(ctx context.Context, channel, chatID, sessionKey, response string) {
	al.PublishResponseIfNeededWithChatType(ctx, channel, chatID, "", sessionKey, response)
}

// PublishResponseIfNeededWithChatType publishes the final response with an
// explicit chat type, so channels without a cached routing entry (for example
// after a gateway restart) still send a cron reply to the right chat kind.
func (al *AgentLoop) PublishResponseIfNeededWithChatType(
	ctx context.Context,
	channel, chatID, chatType, sessionKey, response string,
) {
	if response == "" {
		return
	}
	outboundCtx := bus.NewOutboundContext(channel, chatID, "")
	if normalized := normalizeDirectChatType(chatType); chatType != "" {
		outboundCtx.ChatType = normalized
	}
	al.publishResponseToContext(ctx, outboundCtx, sessionKey, response)
}

func (al *AgentLoop) publishResponseToContext(
	ctx context.Context,
	outboundCtx bus.InboundContext,
	sessionKey, response string,
) {
	msg := bus.OutboundMessage{
		Context:    outboundCtx,
		SessionKey: sessionKey,
	}
	if sessionKey != "" {
		msg.ContextUsage = computeContextUsage(al.agentForSession(sessionKey), sessionKey)
	}
	al.publishTurnReply(ctx, turnDelivery{msg: msg}, response)
}

func (al *AgentLoop) targetReasoningChannelID(channelName string) (chatID string) {
	if al.channelManager == nil {
		return ""
	}
	if ch, ok := al.channelManager.GetChannel(channelName); ok {
		return ch.ReasoningChannelID()
	}
	return ""
}

func (al *AgentLoop) publishPicoReasoning(
	ctx context.Context,
	reasoningContent, chatID, sessionKey, modelName string,
) {
	if reasoningContent == "" || chatID == "" {
		return
	}

	if ctx.Err() != nil {
		return
	}

	pubCtx, pubCancel := context.WithTimeout(ctx, 5*time.Second)
	defer pubCancel()

	raw := map[string]string{metadataKeyMessageKind: messageKindThought}
	if trimmedModelName := strings.TrimSpace(modelName); trimmedModelName != "" {
		raw["model_name"] = trimmedModelName
	}

	var turnID string
	if ts := turnStateFromContext(ctx); ts != nil {
		turnID = ts.turnID
	}
	if err := al.bus.PublishOutbound(pubCtx, bus.OutboundMessage{
		TurnID: turnID,
		Context: bus.InboundContext{
			Channel: "pico",
			ChatID:  chatID,
			Raw:     raw,
		},
		SessionKey: sessionKey,
		Content:    reasoningContent,
	}); err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
			errors.Is(err, bus.ErrBusClosed) {
			logger.DebugCF("agent", "Pico reasoning publish skipped (timeout/cancel)", map[string]any{
				"channel": "pico",
				"error":   err.Error(),
			})
		} else {
			logger.WarnCF("agent", "Failed to publish pico reasoning (best-effort)", map[string]any{
				"channel": "pico",
				"error":   err.Error(),
			})
		}
	}
}

func (al *AgentLoop) publishPicoToolCallInterim(
	ctx context.Context,
	ts *turnState,
	modelName string,
	reasoningContent string,
	content string,
	toolCalls []providers.ToolCall,
) {
	if ts == nil || ts.chatID == "" || al == nil || al.bus == nil {
		return
	}

	if strings.TrimSpace(reasoningContent) != "" {
		pubCtx, pubCancel := context.WithTimeout(ctx, 3*time.Second)
		err := al.bus.PublishOutbound(
			pubCtx,
			outboundMessageForTurnWithOptions(
				ts,
				reasoningContent,
				outboundTurnMessageOptions{
					kind:      messageKindThought,
					modelName: modelName,
				},
			),
		)
		pubCancel()
		if err != nil && !errors.Is(err, context.DeadlineExceeded) &&
			!errors.Is(err, context.Canceled) &&
			!errors.Is(err, bus.ErrBusClosed) {
			logger.WarnCF("agent", "Failed to publish pico reasoning", map[string]any{
				"channel": ts.channel,
				"chat_id": ts.chatID,
				"error":   err.Error(),
			})
		}
	}

	if !ts.opts.AllowInterimPicoPublish {
		return
	}

	visibleToolCalls := utils.BuildVisibleToolCalls(
		toolCalls,
		al.cfg.Agents.Defaults.GetToolFeedbackMaxArgsLength(),
	)
	duplicateToolCallContent := len(visibleToolCalls) > 0 &&
		utils.ToolCallExplanationDuplicatesContent(content, toolCalls)

	if strings.TrimSpace(content) != "" && !duplicateToolCallContent {
		pubCtx, pubCancel := context.WithTimeout(ctx, 3*time.Second)
		err := al.bus.PublishOutbound(
			pubCtx,
			outboundMessageForTurnWithOptions(ts, content, outboundTurnMessageOptions{
				modelName: modelName,
			}),
		)
		pubCancel()
		if err != nil && !errors.Is(err, context.DeadlineExceeded) &&
			!errors.Is(err, context.Canceled) &&
			!errors.Is(err, bus.ErrBusClosed) {
			logger.WarnCF("agent", "Failed to publish pico interim assistant content", map[string]any{
				"channel": ts.channel,
				"chat_id": ts.chatID,
				"error":   err.Error(),
			})
		}
	}

	if len(visibleToolCalls) == 0 {
		return
	}

	rawToolCalls, err := json.Marshal(visibleToolCalls)
	if err != nil {
		logger.WarnCF("agent", "Failed to serialize pico tool calls", map[string]any{
			"channel": ts.channel,
			"chat_id": ts.chatID,
			"error":   err.Error(),
		})
		return
	}

	msg := outboundMessageForTurnWithOptions(ts, "", outboundTurnMessageOptions{
		kind:      messageKindToolCalls,
		modelName: modelName,
		raw: map[string]string{
			metadataKeyToolCalls: string(rawToolCalls),
		},
	})

	pubCtx, pubCancel := context.WithTimeout(ctx, 3*time.Second)
	err = al.bus.PublishOutbound(pubCtx, msg)
	pubCancel()
	if err != nil && !errors.Is(err, context.DeadlineExceeded) &&
		!errors.Is(err, context.Canceled) &&
		!errors.Is(err, bus.ErrBusClosed) {
		logger.WarnCF("agent", "Failed to publish pico tool calls", map[string]any{
			"channel": ts.channel,
			"chat_id": ts.chatID,
			"error":   err.Error(),
		})
	}
}

func (al *AgentLoop) handleReasoning(
	ctx context.Context,
	reasoningContent, channelName, channelID string,
) {
	if reasoningContent == "" || channelName == "" || channelID == "" {
		return
	}

	// Check context cancellation before attempting to publish,
	// since PublishOutbound's select may race between send and ctx.Done().
	if ctx.Err() != nil {
		return
	}

	// Use a short timeout so the goroutine does not block indefinitely when
	// the outbound bus is full.  Reasoning output is best-effort; dropping it
	// is acceptable to avoid goroutine accumulation.
	pubCtx, pubCancel := context.WithTimeout(ctx, 5*time.Second)
	defer pubCancel()

	if err := al.bus.PublishOutbound(pubCtx, bus.OutboundMessage{
		Context: bus.NewOutboundContext(channelName, channelID, ""),
		Content: reasoningContent,
	}); err != nil {
		// Treat context.DeadlineExceeded / context.Canceled as expected
		// (bus full under load, or parent canceled).  Check the error
		// itself rather than ctx.Err(), because pubCtx may time out
		// (5 s) while the parent ctx is still active.
		// Also treat ErrBusClosed as expected — it occurs during normal
		// shutdown when the bus is closed before all goroutines finish.
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
			errors.Is(err, bus.ErrBusClosed) {
			logger.DebugCF("agent", "Reasoning publish skipped (timeout/cancel)", map[string]any{
				"channel": channelName,
				"error":   err.Error(),
			})
		} else {
			logger.WarnCF("agent", "Failed to publish reasoning (best-effort)", map[string]any{
				"channel": channelName,
				"error":   err.Error(),
			})
		}
	}
}
