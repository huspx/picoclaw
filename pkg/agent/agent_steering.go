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

	continued, continueErr := al.drainQueuedSteeringContinuations(ctx, target, msg, &delivery, &response)
	if continueErr != nil {
		logger.WarnCF("agent", "Failed to continue queued steering", map[string]any{
			"channel": msg.Channel, "error": continueErr.Error(),
		})
	}
	if continued != "" {
		response = continued
	}
	al.finishTurnReply(ctx, delivery, response)
}

func (al *AgentLoop) finishTurnReply(ctx context.Context, delivery turnDelivery, response string) {
	if response == "" {
		return
	}
	if !al.isIncognitoSession(delivery.msg.SessionKey) {
		al.finishProactiveTurn(delivery.msg.SessionKey, response, true)
	}
	al.publishTurnReply(ctx, delivery, response)
}

func (al *AgentLoop) drainQueuedSteeringContinuations(
	ctx context.Context,
	target *messageTarget,
	msg bus.InboundMessage,
	delivery *turnDelivery,
	previousResponse *string,
) (string, error) {
	var response string
	current := &msg.Context
	for al.pendingSteeringCountForScope(target.sessionKey) > 0 {
		if err := ctx.Err(); err != nil {
			return response, err
		}
		inbound := al.steering.nextInbound(target.sessionKey)
		if inbound != nil && !sameSteeringTarget(current, inbound) {
			if response != "" {
				al.finishTurnReply(ctx, *delivery, response)
				response = ""
			} else if *previousResponse != "" {
				al.finishTurnReply(ctx, *delivery, *previousResponse)
				*previousResponse = ""
			}
		}
		var next turnDelivery
		continued, err := al.continueSession(ctx, target.sessionKey, msg.Channel, msg.ChatID, target.agent, &next)
		if err != nil || continued == "" {
			return response, err
		}
		// Never use the previous turn's stream or tool receipt for this answer.
		if al.channelManager != nil && delivery.msg.TurnID != "" {
			al.channelManager.DismissTurnPlaceholder(
				ctx,
				delivery.msg.Channel,
				delivery.msg.ChatID,
				delivery.msg.TurnID,
			)
		}
		response, *delivery = continued, next
		*previousResponse = ""
		if inbound != nil {
			current = inbound
		}
	}
	return response, nil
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
