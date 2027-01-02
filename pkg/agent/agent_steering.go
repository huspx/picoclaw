// PicoClaw - Ultra-lightweight personal AI agent

package agent

import (
	"context"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/logger"
)

func (al *AgentLoop) processMessageSync(ctx context.Context, msg bus.InboundMessage) {
	if al.channelManager != nil {
		defer al.channelManager.InvokeTypingStop(msg.Channel, msg.ChatID)
	}
	msg = bus.NormalizeInboundMessage(msg)
	delivery := newTurnDelivery(msg)
	response, err := al.processRoutedMessage(ctx, msg, nil, &delivery)
	if err != nil {
		al.maybePublishError(ctx, &msg, delivery.msg.SessionKey, err)
		return
	}
	// System tasks publish directly to their origin through SendResponse.
	if msg.Channel == "system" {
		return
	}
	al.finishTurnReply(ctx, delivery, response)
}

func (al *AgentLoop) runTurnWithSteering(ctx context.Context, msg bus.InboundMessage, target *messageTarget) {
	delivery := newTurnDelivery(msg)
	response, err := al.processRoutedMessage(ctx, msg, target, &delivery)
	if err != nil {
		if !al.maybePublishError(ctx, &msg, target.sessionKey, err) {
			return
		}
		response = ""
	}

	al.drainQueuedSteeringContinuations(ctx, target, msg, &delivery, response)
}

func (al *AgentLoop) finishTurnReply(ctx context.Context, delivery turnDelivery, response string) {
	if response == "" {
		return
	}
	if !delivery.msg.Context.BotSender && !al.isIncognitoSession(delivery.msg.SessionKey) {
		al.finishProactiveTurn(delivery.msg.SessionKey, response, true)
	}
	al.publishTurnReply(ctx, delivery, response)
}

func (al *AgentLoop) drainQueuedSteeringContinuations(
	ctx context.Context, target *messageTarget, msg bus.InboundMessage, initial *turnDelivery, response string,
) {
	// A pending /stop skips the initial turn entirely. Legacy steering batches
	// have no inbound context, so keep that request as their error destination.
	var delivery turnDelivery
	if initial != nil {
		delivery = *initial
	}
	current := al.steeringRoute(&msg.Context)
	for ctx.Err() == nil && al.pendingSteeringCountForScope(target.sessionKey) > 0 {
		entries, err := al.claimSteeringBatch(ctx, target.sessionKey, false)
		if err != nil {
			logger.WarnCF(
				"agent",
				"Failed to claim queued steering",
				map[string]any{"channel": msg.Channel, "error": err.Error()},
			)
			break
		}
		if len(entries) == 0 {
			break
		}
		// Only messages for the same destination may supersede an earlier answer.
		route := entries[len(entries)-1].route
		if route.inbound != nil && !current.matches(route) {
			al.finishTurnReply(ctx, delivery, response)
			response = ""
		}
		var next turnDelivery
		continued, err := al.runSteeringBatch(
			ctx,
			target.sessionKey,
			msg.Channel,
			msg.ChatID,
			target.agent,
			entries,
			&next,
		)
		if err != nil {
			if in := route.inbound; in != nil {
				failed := bus.InboundMessage{Channel: in.Channel, ChatID: in.ChatID, Context: *in}
				al.maybePublishError(ctx, &failed, target.sessionKey, err)
			} else if initial == nil {
				al.maybePublishError(ctx, &msg, target.sessionKey, err)
			} else {
				logger.WarnCF(
					"agent",
					"Failed to continue queued steering",
					map[string]any{"channel": msg.Channel, "error": err.Error()},
				)
			}
			continue
		}
		if continued == "" {
			continue
		}
		if al.channelManager != nil && delivery.msg.TurnID != "" {
			al.channelManager.DismissTurnPlaceholder(
				ctx,
				delivery.msg.Channel,
				delivery.msg.ChatID,
				delivery.msg.TurnID,
			)
		}
		response, delivery = continued, next
		if route.inbound != nil {
			current = route
		}
	}
	al.finishTurnReply(ctx, delivery, response)
}

func (al *AgentLoop) resolveSteeringTarget(msg bus.InboundMessage) (string, string, bool) {
	if msg.Channel == "system" {
		return "", "", false
	}
	target, err := al.resolveMessageTarget(msg)
	if err != nil {
		return "", "", false
	}
	return target.sessionKey, target.agent.ID, true
}
