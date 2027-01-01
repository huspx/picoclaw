package agent

import (
	"context"
	"time"

	"github.com/sipeed/picoclaw/pkg/bottext"
	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/commands"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/logger"
)

const mergePendingFeedback = "merge_pending_feedback"

func (al *AgentLoop) startMergeFeedback(ctx context.Context, msg bus.InboundMessage) {
	if al.channelManager == nil ||
		(msg.Context.ReceivedAt.IsZero() && msg.Context.Raw[mergePendingFeedback] != "true") {
		return
	}
	ch, ok := al.channelManager.GetChannel(msg.Channel)
	if !ok {
		return
	}
	if starter, supported := ch.(interface {
		StartInboundFeedback(ctx context.Context, msg bus.InboundMessage)
	}); supported {
		starter.StartInboundFeedback(ctx, msg)
	}
}

func (al *AgentLoop) resolveMergedQuote(ctx context.Context, msg *bus.InboundMessage) {
	in := &msg.Context
	if in.Raw["merge_pending_quote"] != "true" || in.ReplyReference != nil || in.ReplyToMessageID == "" {
		return
	}
	if al.channelManager != nil {
		ch, _ := al.channelManager.GetChannel(msg.Channel)
		if resolver, ok := ch.(interface {
			ResolveMergedQuote(ctx context.Context, in bus.InboundContext, scope string) *bus.ReplyReference
		}); ok {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			// A timed-out download may still be registering files. Its eventual
			// ReleaseAll owns the original scope, never the anchor's new quote.
			if in.Raw["merge_download_timeout"] == "true" {
				msg.MediaScope = channels.BuildMediaScope(in.Channel, in.ChatID, "")
			}
			in.ReplyReference = resolver.ResolveMergedQuote(ctx, *in, msg.MediaScope)
		}
	}
	if in.ReplyReference == nil {
		in.ReplyReference = &bus.ReplyReference{MessageID: in.ReplyToMessageID, UnavailableReason: "unavailable"}
	}
}

// A queue receipt is the immediate feedback. Start the channel's reaction
// and placeholder in the worker that actually takes the message, once.
func (al *AgentLoop) enqueueBusyInbound(key string, msg bus.InboundMessage) bool {
	if !msg.Context.ReceivedAt.IsZero() {
		msg.Context.Raw = cloneStringMap(msg.Context.Raw)
		if msg.Context.Raw == nil {
			msg.Context.Raw = make(map[string]string)
		}
		msg.Context.Raw[mergePendingFeedback] = "true"
	}
	if !al.enqueuePendingInbound(key, msg) {
		return false
	}
	al.wakePendingInbound(key)
	return true
}

func (al *AgentLoop) wakePendingInbound(key string) {
	// The departing worker might already have drained the queue before
	// our write. Claims serialize this wakeup with the worker's own drain.
	if _, busy := al.activeTurnStates.Load(key); !busy && !al.isWorkerStopping() {
		al.goTracked(trackedAuxWorker, func() { al.drainPendingInbound(key) })
	}
}

func (al *AgentLoop) queueBusyInput(ctx context.Context, msg bus.InboundMessage, key string) bool {
	if !al.enqueueBusyInbound(key, msg) {
		if channelTypeForTurn(al.GetConfig(), msg.Channel) != config.ChannelFeishu {
			return false
		}
		al.publishInboundResponse(ctx, &msg, key, bottext.T(al.botLanguage(), "unavailable"))
		return true
	}
	if msg.Context.Raw["queue_id"] == "" && !isSilentStopRequest(msg) {
		al.publishInboundResponse(ctx, &msg, key, bottext.T(al.botLanguage(), "queue.receipt"))
	}
	return true
}

func (al *AgentLoop) dispatchBusyCommand(ctx context.Context, msg bus.InboundMessage, target *messageTarget) {
	key := target.sessionKey
	cmd, _ := commands.CommandName(msg.Content)
	switch cmd {
	case "status", "version", "help", "whoami", "menu", "m":
		al.goTracked(trackedAuxWorker, func() {
			opts := processOptions{BaseSessionKey: target.baseSessionKey, Dispatch: DispatchRequest{
				SessionKey:     key,
				InboundContext: &msg.Context,
				SessionScope:   &target.allocation.Scope,
				UserMessage:    msg.Content,
			}}
			text, handled := al.handleCommand(ctx, msg, target.agent, &opts)
			if !handled {
				text = bottext.T(al.botLanguage(), "unavailable")
			}
			al.publishInboundResponse(ctx, &msg, key, text)
		})
	default:
		// Replayed state changes keep their command semantics even when a
		// preceding item has already reserved the session. Never steer them.
		if !al.enqueueBusyInbound(key, msg) {
			al.publishInboundResponse(ctx, &msg, key, bottext.T(al.botLanguage(), "unavailable"))
		}
	}
}

func (al *AgentLoop) feedbackForSteering(ctx context.Context, msg bus.InboundMessage, key string) {
	if al.channelManager == nil || msg.Context.ReceivedAt.IsZero() {
		return
	}
	// A steering update has no independent final reply to own a placeholder.
	// Limit it to a reaction scoped to the active turn.
	ch, _ := al.channelManager.GetChannel(msg.Channel)
	reactor, ok := ch.(channels.ReactionCapable)
	if !ok {
		return
	}
	owner := al.getActiveTurnState(key)
	if owner == nil {
		return
	}
	owner.mu.Lock()
	if al.getActiveTurnState(key) != owner {
		owner.mu.Unlock()
		return
	}
	if owner.steeringFeedbackDone == nil {
		owner.steeringFeedbackDone = make(chan struct{})
	}
	done := owner.steeringFeedbackDone
	owner.mu.Unlock()
	al.goTracked(trackedAuxWorker, func() {
		request, cancel := context.WithTimeout(ctx, 5*time.Second)
		undo, err := reactor.ReactToMessage(request, msg.ChatID, msg.MessageID)
		cancel()
		if err != nil || undo == nil {
			return
		}
		select {
		case <-done:
		case <-ctx.Done():
		}
		undo()
	})
}

func (al *AgentLoop) wakeIdleSteering(ctx context.Context, msg bus.InboundMessage, target *messageTarget) {
	key := target.sessionKey
	if _, active := al.activeTurnStates.Load(
		key,
	); active || ctx.Err() != nil ||
		al.pendingSteeringCountForScope(key) == 0 {
		return
	}
	sem := al.getWorkerSem()
	al.goTracked(trackedTurnWorker, func() {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		case <-ctx.Done():
			return
		}
		al.drainQueuedSteeringContinuations(ctx, target, msg, nil, "")
		if _, busy := al.activeTurnStates.Load(key); !busy && !al.isWorkerStopping() {
			al.drainPendingInbound(key)
		}
	})
}

func (al *AgentLoop) persistUnstartedMerge(key string, msg bus.InboundMessage) {
	if id := msg.Context.Raw["queue_id"]; al.pendingInbound.claimedSession(id) != "" {
		al.pendingInbound.releaseClaim(id)
		return
	}
	if msg.Context.ReceivedAt.IsZero() && msg.Context.Raw[mergePendingFeedback] != "true" {
		return
	}
	msg.Context.Raw = cloneStringMap(msg.Context.Raw)
	if msg.Context.Raw == nil {
		msg.Context.Raw = make(map[string]string)
	}
	msg.Context.Raw[mergePendingFeedback] = "true"
	if !al.enqueuePendingInbound(key, msg) {
		logger.ErrorCF("agent", "Could not retain inbound batch during shutdown", map[string]any{
			"channel": msg.Channel, "message_id": msg.MessageID,
		})
	}
}

func (c *inboundCollector) flushAll(persist bool) {
	for len(c.windows) != 0 {
		var next *inboundWindow
		for _, w := range c.windows {
			if next == nil || w.seq < next.seq {
				next = w
			}
		}
		c.submit(next, persist)
	}
	c.arm()
}

func (c *inboundCollector) shutdown() {
	if c.ctx.Err() == nil && c.loop.isWorkerStopping() {
		c.drainReady()
	}
	c.flushAll(c.ctx.Err() != nil || c.loop.isWorkerStopping())
}

// FlushInboundMerge establishes a barrier in Run before replacing a live
// channel generation. Sessions already claimed keep their original target.
func (al *AgentLoop) FlushInboundMerge(ctx context.Context) error {
	al.runCancelMu.Lock()
	flush, done := al.mergeFlush, al.mergeDone
	al.runCancelMu.Unlock()
	if flush == nil {
		return nil
	}
	ack := make(chan struct{})
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case flush <- ack:
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-ack:
		return nil
	}
}

// Bound the barrier to messages already buffered when requested. New traffic
// must not hold an administrative reload open indefinitely.
func (c *inboundCollector) drainReady() {
	in := c.loop.bus.InboundChan()
	for range len(in) {
		select {
		case msg, ok := <-in:
			if !ok {
				return
			}
			c.receive(msg)
		default:
			return
		}
	}
}

func (al *AgentLoop) waitForInboundDrain(ctx context.Context) {
	al.runCancelMu.Lock()
	done := al.mergeDone
	al.runCancelMu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
		logger.Warn("Inbound batch drain timed out")
	}
}
