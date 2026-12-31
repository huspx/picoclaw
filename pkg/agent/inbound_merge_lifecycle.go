package agent

import (
	"context"

	"github.com/sipeed/picoclaw/pkg/bus"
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

func (al *AgentLoop) persistUnstartedMerge(key string, msg bus.InboundMessage) {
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
