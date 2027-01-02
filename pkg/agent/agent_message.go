// PicoClaw - Ultra-lightweight personal AI agent

package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/constants"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/routing"
	"github.com/sipeed/picoclaw/pkg/session"
	"github.com/sipeed/picoclaw/pkg/utils"
)

// Resolve once before reserving the session. A /workspace or /session command
// can change the binding during this turn, but only for subsequent messages.
type messageTarget struct {
	agent          *AgentInstance
	route          routing.ResolvedRoute
	allocation     session.Allocation
	baseSessionKey string
	sessionKey     string
}

func (al *AgentLoop) resolveMessageTarget(msg bus.InboundMessage) (*messageTarget, error) {
	route, agent, err := al.resolveMessageRoute(msg)
	if err != nil {
		return nil, err
	}
	binding := al.getChatBinding(msg)
	boundID := binding.AgentID
	if boundID == "" {
		boundID = al.channelAgentID(msg.Channel)
	}
	if boundID != "" && boundID != agent.ID {
		if bound, ok := al.GetRegistry().GetAgent(boundID); ok {
			agent = bound
		}
	}
	route.AgentID = agent.ID
	allocation := al.allocateRouteSession(route, msg)
	base := resolveScopeKey(allocation.SessionKey, msg.SessionKey)
	return &messageTarget{
		agent: agent, route: route, allocation: allocation,
		baseSessionKey: base, sessionKey: binding.sessionKey(base),
	}, nil
}

func (al *AgentLoop) ProcessDirect(
	ctx context.Context,
	content, sessionKey string,
) (string, error) {
	return al.ProcessDirectWithChannel(ctx, content, sessionKey, "cli", "direct")
}

func (al *AgentLoop) ProcessDirectWithChannel(
	ctx context.Context,
	content, sessionKey, channel, chatID string,
) (string, error) {
	return al.ProcessDirectWithChannelType(ctx, content, sessionKey, channel, chatID, "direct")
}

// ProcessDirectWithChannelType runs a synthetic turn with an explicit chat
// type. Cron jobs created from group chats must keep that type so prompt
// assembly, memory visibility and outbound routing use group semantics.
func (al *AgentLoop) ProcessDirectWithChannelType(
	ctx context.Context,
	content, sessionKey, channel, chatID, chatType string,
) (string, error) {
	if err := al.ensureHooksInitialized(ctx); err != nil {
		return "", err
	}
	if err := al.ensureMCPInitialized(ctx); err != nil {
		return "", err
	}

	msg := bus.InboundMessage{
		Context: bus.InboundContext{
			Channel:  channel,
			ChatID:   chatID,
			ChatType: normalizeDirectChatType(chatType),
			SenderID: "cron",
		},
		Content:    content,
		SessionKey: sessionKey,
	}

	if constants.IsInternalChannel(channel) {
		return al.processMessage(ctx, msg)
	}
	// External direct callers (cron) publish the returned text themselves.
	var delivery turnDelivery
	response, err := al.processRoutedMessage(ctx, msg, nil, &delivery)
	if delivery.handled {
		return "", err
	}
	return response, err
}

func normalizeDirectChatType(chatType string) string {
	switch strings.ToLower(strings.TrimSpace(chatType)) {
	case "group":
		return "group"
	case "channel", "public":
		return "channel"
	default:
		return "direct"
	}
}

func (al *AgentLoop) ProcessHeartbeat(
	ctx context.Context,
	content, channel, chatID string,
) (string, error) {
	return al.ProcessHeartbeatWithDestination(ctx, content, channel, chatID, "")
}

// ProcessHeartbeatWithDestination runs a heartbeat turn using the real
// destination chat type. Heartbeat sessions never write back the last inbound
// target, and an unknown or shared chat type is never upgraded to direct.
func (al *AgentLoop) ProcessHeartbeatWithDestination(
	ctx context.Context,
	content, channel, chatID, chatType string,
) (string, error) {
	if err := al.ensureHooksInitialized(ctx); err != nil {
		return "", err
	}
	if err := al.ensureMCPInitialized(ctx); err != nil {
		return "", err
	}

	agent := al.GetRegistry().GetDefaultAgent()
	if agent == nil {
		return "", fmt.Errorf("no default agent for heartbeat")
	}
	dispatch := DispatchRequest{
		SessionKey:  "heartbeat",
		UserMessage: content,
	}
	if channel != "" || chatID != "" {
		dispatch.InboundContext = &bus.InboundContext{
			Channel:  channel,
			ChatID:   chatID,
			ChatType: strings.ToLower(strings.TrimSpace(chatType)),
			SenderID: "heartbeat",
		}
	}
	return al.runAgentLoop(ctx, agent, processOptions{
		Dispatch:             dispatch,
		DefaultResponse:      defaultResponse,
		EnableSummary:        false,
		SendResponse:         false,
		SuppressToolFeedback: true,
		NoHistory:            true, // Don't load session history for heartbeat
	})
}

func (al *AgentLoop) prepareInboundMessageForAgent(
	ctx context.Context,
	msg bus.InboundMessage,
) bus.InboundMessage {
	msg = bus.NormalizeInboundMessage(msg)
	msg = al.recoverInboundMedia(ctx, msg)
	al.resolveMergedQuote(ctx, &msg)

	var hadAudio bool
	if len(msg.Context.Segments) > 1 {
		msg, hadAudio = al.prepareInboundSegments(ctx, msg)
	} else {
		msg, hadAudio = al.transcribeAudioInMessage(ctx, msg)
	}

	// For audio messages the placeholder was deferred by the channel.
	// Now that transcription (and optional feedback) is done, send it.
	if hadAudio && al.channelManager != nil {
		al.channelManager.SendPlaceholder(ctx, msg.Channel, msg.ChatID)
	}

	// Optional, bounded group-history context injection. Off by default and
	// independent from the archive/query tools.
	msg = al.injectGroupHistoryContext(ctx, msg)
	msg = al.applyContextEnhancement(msg)

	return msg
}

func (al *AgentLoop) processMessage(ctx context.Context, msg bus.InboundMessage) (string, error) {
	return al.processRoutedMessage(ctx, msg, nil, nil)
}

func (al *AgentLoop) processRoutedMessage(
	ctx context.Context, msg bus.InboundMessage, target *messageTarget, delivery *turnDelivery,
) (string, error) {
	if len(msg.Context.Segments) > 1 && !validInboundSegmentMedia(msg) {
		return "", fmt.Errorf("invalid inbound segment media ranges")
	}
	msg = al.prepareInboundMessageForAgent(ctx, msg)

	// Add message preview to log (show full content for error messages)
	var logContent string
	if msg.Context.BotSender {
		logContent = "[bot request]"
	} else if len(msg.Context.Segments) > 1 {
		logContent = "[merged input]"
	} else if strings.Contains(msg.Content, "Error:") || strings.Contains(msg.Content, "error") {
		logContent = msg.Content // Full content for errors
	} else {
		logContent = utils.Truncate(msg.Content, 80)
	}
	logger.InfoCF(
		"agent",
		fmt.Sprintf("Processing message from %s:%s: %s", msg.Channel, msg.SenderID, logContent),
		map[string]any{
			"channel":     msg.Channel,
			"chat_id":     msg.ChatID,
			"sender_id":   msg.SenderID,
			"session_key": msg.SessionKey,
		},
	)

	// Route system messages to processSystemMessage
	if msg.Channel == "system" {
		return al.processSystemMessage(ctx, msg)
	}

	if target == nil {
		var err error
		target, err = al.resolveMessageTarget(msg)
		if err != nil {
			return "", err
		}
	}
	agent, route, allocation := target.agent, target.route, target.allocation
	baseSessionKey, sessionKey := target.baseSessionKey, target.sessionKey
	if delivery != nil {
		delivery.msg.AgentID = agent.ID
		delivery.msg.SessionKey = sessionKey
	}
	msg.SessionKey = sessionKey
	if !msg.Context.BotSender && !msg.Context.Collected && len(msg.Context.Segments) <= 1 {
		msg = al.applyPendingQuestionAnswer(msg, sessionKey)
	}

	// Local commands return before runAgentLoop can populate the delivery target.
	localReply := func(text string) (string, error) {
		if text != "" && delivery != nil && channelTypeForTurn(al.GetConfig(), msg.Channel) == config.ChannelFeishu {
			delivery.msg.Context = outboundContextFromInbound(&msg.Context, msg.Channel, msg.ChatID, "")
		}
		return text, nil
	}

	// Batch input (/batch, /send, /cancel) is handled before ordinary command
	// dispatch; /send rewrites Content and falls through as a normal turn.
	if !msg.Context.BotSender && !msg.Context.Collected && len(msg.Context.Segments) <= 1 {
		if handled, reply := al.handleBatchInput(&msg, sessionKey); handled {
			return localReply(reply)
		}
	}
	if !msg.Context.BotSender && !al.isIncognitoSession(sessionKey) {
		al.mirrorProactiveUser(sessionKey, msg.Channel, msg.ChatID, msg.Content)
	}

	logger.InfoCF("agent", "Routed message",
		map[string]any{
			"agent_id":           agent.ID,
			"scope_key":          baseSessionKey,
			"session_key":        sessionKey,
			"matched_by":         route.MatchedBy,
			"route_agent":        route.AgentID,
			"route_channel":      route.Channel,
			"route_main_session": allocation.MainSessionKey,
		})

	opts := processOptions{
		Dispatch: DispatchRequest{
			SessionKey:     sessionKey,
			SessionAliases: buildSessionAliases(sessionKey, append(allocation.SessionAliases, msg.SessionKey)...),
			InboundContext: cloneInboundContext(&msg.Context),
			RouteResult:    cloneResolvedRoute(&route),
			SessionScope:   session.CloneScope(&allocation.Scope),
			UserMessage:    msg.Content,
			Media:          append([]string(nil), msg.Media...),
		},
		delivery:                delivery,
		BaseSessionKey:          baseSessionKey,
		SenderID:                msg.SenderID,
		SenderDisplayName:       msg.Sender.DisplayName,
		DefaultResponse:         defaultResponse,
		EnableSummary:           true,
		SendResponse:            false,
		AllowInterimPicoPublish: true,
	}
	if msg.Context.BotSender {
		// Do not let a bot prompt become user-authored history on a later turn.
		opts.NoHistory = true
		opts.EnableSummary = false
		opts.AllowInterimPicoPublish = false
		opts.SuppressToolFeedback = true
	}
	var err error
	opts, err = resolveTurnProfileOptions(al.GetConfig(), opts)
	if err != nil {
		return "", err
	}

	// context-dependent commands check their own Runtime fields and report
	// "unavailable" when the required capability is nil.
	if !msg.Context.BotSender && !msg.Context.Collected && len(msg.Context.Segments) <= 1 {
		if response, handled := al.handleCommand(ctx, msg, agent, &opts); handled {
			return localReply(response)
		}
	}

	if pending := func() []string {
		if msg.Context.BotSender {
			return nil
		}
		return al.takePendingSkills(opts.Dispatch.SessionKey)
	}(); len(pending) > 0 {
		opts.ForcedSkills = append(opts.ForcedSkills, pending...)
		logger.InfoCF("agent", "Applying pending skill override",
			map[string]any{
				"session_key": opts.Dispatch.SessionKey,
				"skills":      strings.Join(pending, ","),
			})
	}

	return al.runAgentLoop(ctx, agent, opts)
}

func (al *AgentLoop) resolveMessageRoute(msg bus.InboundMessage) (routing.ResolvedRoute, *AgentInstance, error) {
	registry := al.GetRegistry()
	inboundCtx := normalizedInboundContext(msg)
	route := registry.ResolveRoute(inboundCtx)

	agent, ok := registry.GetAgent(route.AgentID)
	if !ok {
		agent = registry.GetDefaultAgent()
	}
	if agent == nil {
		return routing.ResolvedRoute{}, nil, fmt.Errorf("no agent available for route (agent_id=%s)", route.AgentID)
	}

	return route, agent, nil
}

func (al *AgentLoop) allocateRouteSession(route routing.ResolvedRoute, msg bus.InboundMessage) session.Allocation {
	return session.AllocateRouteSession(session.AllocationInput{
		AgentID:       route.AgentID,
		Context:       normalizedInboundContext(msg),
		SessionPolicy: route.SessionPolicy,
	})
}

func (al *AgentLoop) processSystemMessage(
	ctx context.Context,
	msg bus.InboundMessage,
) (string, error) {
	if msg.Channel != "system" {
		return "", fmt.Errorf(
			"processSystemMessage called with non-system message channel: %s",
			msg.Channel,
		)
	}

	logger.InfoCF("agent", "Processing system message",
		map[string]any{
			"sender_id": msg.SenderID,
			"chat_id":   msg.ChatID,
		})

	// Parse origin channel from chat_id (format: "channel:chat_id")
	var originChannel, originChatID string
	if idx := strings.Index(msg.ChatID, ":"); idx > 0 {
		originChannel = msg.ChatID[:idx]
		originChatID = msg.ChatID[idx+1:]
	} else {
		originChannel = "cli"
		originChatID = msg.ChatID
	}

	// Extract subagent result from message content
	// Format: "Task 'label' completed.\n\nResult:\n<actual content>"
	content := msg.Content
	if idx := strings.Index(content, "Result:\n"); idx >= 0 {
		content = content[idx+8:] // Extract just the result part
	}

	// Skip internal channels - only log, don't send to user
	if constants.IsInternalChannel(originChannel) {
		logger.InfoCF("agent", "Subagent completed (internal channel)",
			map[string]any{
				"sender_id":   msg.SenderID,
				"content_len": len(content),
				"channel":     originChannel,
			})
		return "", nil
	}

	// Use default agent for system messages
	agent := al.GetRegistry().GetDefaultAgent()
	if agent == nil {
		return "", fmt.Errorf("no default agent for system message")
	}

	// Use the origin session for context
	sessionKey := session.BuildMainSessionKey(agent.ID)
	dispatch := DispatchRequest{
		SessionKey:  sessionKey,
		UserMessage: fmt.Sprintf("[System: %s] %s", msg.SenderID, msg.Content),
	}
	if originChannel != "" || originChatID != "" {
		dispatch.InboundContext = &bus.InboundContext{
			Channel:  originChannel,
			ChatID:   originChatID,
			ChatType: "direct",
			SenderID: msg.SenderID,
		}
	}

	return al.runAgentLoop(ctx, agent, processOptions{
		Dispatch:        dispatch,
		DefaultResponse: "Background task completed.",
		EnableSummary:   false,
		SendResponse:    true,
	})
}
