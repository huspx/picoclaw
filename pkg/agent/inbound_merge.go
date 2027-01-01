package agent

import (
	"cmp"
	"context"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/commands"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/logger"
)

const maxInboundWindows = 64

// Only Run owns the windows. A session holds at most one batch, even when
// several senders or topics share the same routing key.
type inboundCollector struct {
	loop    *AgentLoop
	ctx     context.Context
	windows map[string]*inboundWindow
	timer   *time.Timer
	tick    <-chan time.Time
	seq     uint64
}

type inboundWindow struct {
	target   *messageTarget
	items    []bus.InboundMessage
	deadline time.Time
	seq      uint64
}

func mergeTopic(in *bus.InboundContext) string {
	return cmp.Or(in.TopicID, in.Raw["thread_id"])
}

func sameMergeSource(a, b *bus.InboundContext) bool {
	return a.Channel == b.Channel && a.Account == b.Account && a.SpaceID == b.SpaceID &&
		a.ChatType == b.ChatType && a.ChatID == b.ChatID && a.SenderID == b.SenderID && mergeTopic(a) == mergeTopic(b)
}

func mergeReplyID(in *bus.InboundContext) string {
	// Thread membership alone can populate both the reply ID and a fetched
	// root snapshot. Only a distinct parent constitutes a new quote there.
	id := in.ReplyToMessageID
	if id == "" && in.ReplyReference != nil {
		id = in.ReplyReference.MessageID
	}
	if mergeTopic(in) != "" && id == in.Raw["root_id"] {
		return ""
	}
	return id
}

func (w *inboundWindow) compatible(msg bus.InboundMessage, target *messageTarget) bool {
	first, next := &w.items[0].Context, &msg.Context
	return w.target.agent.ID == target.agent.ID && sameMergeSource(first, next) &&
		first.Raw["reply_sender_id_type"] == next.Raw["reply_sender_id_type"] &&
		(mergeReplyID(next) == "" || mergeReplyID(first) == mergeReplyID(next)) && next.ReceivedAt.Before(w.deadline)
}

func (w *inboundWindow) add(msg bus.InboundMessage, cfg *config.FeishuInboundMergeConfig) {
	w.items = append(w.items, msg)
	w.deadline = msg.Context.ReceivedAt.Add(time.Duration(cfg.QuietMS) * time.Millisecond)
	limit := w.items[0].Context.ReceivedAt.Add(time.Duration(cfg.MaxWaitMS) * time.Millisecond)
	if w.deadline.After(limit) {
		w.deadline = limit
	}
}

func (w *inboundWindow) message() bus.InboundMessage {
	msg := w.items[0]
	msg.Context.Collected = true
	if len(w.items) == 1 {
		return msg
	}
	count := 0
	for i := range w.items {
		count += len(w.items[i].Media)
	}
	msg.Media = make([]string, 0, count)
	msg.Context.Segments = make([]bus.InboundSegment, len(w.items))
	var text strings.Builder
	for i, item := range w.items {
		msg.Context.Segments[i] = bus.InboundSegment{
			MessageID: item.MessageID, SenderID: item.SenderID, Content: item.Content,
			MediaScope: item.MediaScope, MediaStart: len(msg.Media), MediaCount: len(item.Media),
			ReceivedAt:       item.Context.ReceivedAt,
			MediaFingerprint: item.Context.Raw["inbound_media_fingerprint"],
		}
		msg.Media = append(msg.Media, item.Media...)
		if i != 0 {
			text.WriteByte('\n')
		}
		text.WriteString(item.Content)
	}
	msg.Content = text.String()
	return msg
}

func (al *AgentLoop) mergeSettings(channel string) *config.FeishuSettings {
	cfg := al.GetConfig()
	if channelTypeForTurn(cfg, channel) != config.ChannelFeishu {
		return nil
	}
	decoded, err := cfg.Channels.Get(channel).GetDecoded()
	settings, ok := decoded.(*config.FeishuSettings)
	if err != nil || !ok || settings.InboundMerge == nil || !settings.InboundMerge.Enabled {
		return nil
	}
	return settings
}

func (al *AgentLoop) collectingManual(key string) bool {
	store := al.batchInput
	if store == nil {
		return false
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.collecting[key]
}

func (al *AgentLoop) awaitingAnswer(key string, in *bus.InboundContext) bool {
	value, _ := al.pendingQuestions.Load(key)
	q, ok := value.(pendingQuestion)
	return ok && q.Channel == in.Channel && q.ChatID == in.ChatID && time.Since(q.CreatedAt) <= pendingQuestionTTL
}

func (al *AgentLoop) isInboundControl(in bus.InboundContext, content string) bool {
	if commands.HasCommandPrefix(content) {
		return true
	}
	if _, ok := approvalTextDecision(content); ok && al.pendingApprovals != nil &&
		len(al.pendingApprovals.listChat(in.Channel, in.ChatID, in.SenderID)) > 0 {
		return true
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(content)), "approval ") {
		return true
	}
	msg := bus.NormalizeInboundMessage(bus.InboundMessage{Context: in})
	target, err := al.resolveMessageTarget(msg)
	return err == nil && (al.awaitingAnswer(target.sessionKey, &in) || al.collectingManual(target.sessionKey))
}

func (al *AgentLoop) canCollect(msg *bus.InboundMessage, target *messageTarget, settings *config.FeishuSettings) bool {
	in := &msg.Context
	if settings == nil || in.ReceivedAt.IsZero() || in.Collected || len(in.Segments) != 0 || in.MessageID == "" ||
		in.SpaceID == "" || in.SenderID == "" || in.ChatID == "" || target.sessionKey == "" || target.agent.ID == "" ||
		(in.ChatType != "group" && in.ChatType != "direct") || in.Raw["sender_type"] == "bot" ||
		in.AutoReplyCandidate || in.Raw[metadataKeyGroupAutoReply] == "true" || in.Raw["queue_id"] != "" ||
		in.Raw["queue_restored"] == "true" || commands.HasCommandPrefix(msg.Content) {
		return false
	}
	thread, _ := settings.ThreadPolicy(in.ChatType, in.Mentioned, in.TopicID, in.Raw["thread_id"])
	if thread && mergeTopic(in) == "" {
		return false
	}
	_, busy := al.activeTurnStates.Load(target.sessionKey)
	return !busy && !al.pendingInbound.hasPending(target.sessionKey) && !al.awaitingAnswer(target.sessionKey, in) &&
		!al.collectingManual(target.sessionKey)
}

func (c *inboundCollector) accept(msg bus.InboundMessage, target *messageTarget, now time.Time) {
	key := target.sessionKey
	old := c.windows[key]
	if old == nil && msg.Context.ReceivedAt.IsZero() &&
		channelTypeForTurn(c.loop.GetConfig(), msg.Channel) != config.ChannelFeishu {
		c.loop.dispatchInbound(c.ctx, msg, target)
		return
	}
	settings := c.loop.mergeSettings(msg.Channel)
	if old != nil {
		name, _ := commands.CommandName(msg.Content)
		if name == "stop" && len(msg.Context.Segments) == 0 {
			if sameMergeSource(&old.items[0].Context, &msg.Context) {
				delete(c.windows, key)
				c.arm()
				c.cancel(old, msg)
			} else if !isSilentStopRequest(msg) {
				text := commands.FormatStopReplyForLanguage(commands.StopResult{}, c.loop.botLanguage())
				c.loop.publishInboundResponse(c.ctx, &msg, key, text)
			}
			return
		}
		if !old.compatible(msg, target) || !c.loop.canCollect(&msg, target, settings) {
			c.submit(old, false)
			c.arm()
			old = nil
		}
	}
	if settings != nil && !msg.Context.Collected && len(msg.Context.Segments) == 0 &&
		(commands.HasCommandPrefix(msg.Content) || (c.loop.collectingManual(key) && !c.loop.awaitingAnswer(key, &msg.Context))) {
		// An earlier auto batch may have just claimed the session. Update manual
		// mode in inbox order, before steering can consume /batch as text.
		cmd, _ := commands.CommandName(msg.Content)
		if handled, reply := c.loop.handleBatchInput(&msg, key); handled {
			c.loop.publishInboundResponse(c.ctx, &msg, key, reply)
			return
		}
		// /send was consumed and replaced by the manual batch above. Its
		// contents must not be collected or interpreted as a second command.
		if cmd == "send" {
			msg.Context.Collected = true
		}
	}
	if !c.loop.canCollect(&msg, target, settings) {
		c.loop.dispatchInbound(c.ctx, msg, target)
		return
	}
	if old == nil {
		if c.windows == nil {
			c.windows = make(map[string]*inboundWindow)
		}
		if first, n := c.first(msg.Channel); n >= maxInboundWindows {
			c.submit(first, false)
		}
		c.seq++
		old = &inboundWindow{target: target, seq: c.seq}
		c.windows[key] = old
	}
	old.add(msg, settings.InboundMerge)
	if len(old.items) >= settings.InboundMerge.MaxMessages || !now.Before(old.deadline) {
		c.submit(old, false)
	}
	c.arm()
}

func (c *inboundCollector) first(channel string) (*inboundWindow, int) {
	var first *inboundWindow
	count := 0
	for _, w := range c.windows {
		if channel != "" && channel != w.items[0].Channel {
			continue
		}
		count++
		if first == nil || w.deadline.Before(first.deadline) ||
			(w.deadline.Equal(first.deadline) && w.seq < first.seq) {
			first = w
		}
	}
	return first, count
}

func (c *inboundCollector) arm() {
	first, _ := c.first("")
	if first == nil {
		if c.timer != nil {
			c.timer.Stop()
		}
		c.tick = nil
		return
	}
	wait := time.Until(first.deadline)
	if c.timer == nil {
		c.timer = time.NewTimer(wait)
	} else {
		c.timer.Reset(wait)
	}
	c.tick = c.timer.C
}

func (c *inboundCollector) expire(now time.Time) {
	for {
		w, _ := c.first("")
		if w == nil || now.Before(w.deadline) {
			break
		}
		c.submit(w, false)
	}
	c.arm()
}

func (c *inboundCollector) submit(w *inboundWindow, persist bool) {
	delete(c.windows, w.target.sessionKey)
	msg := w.message()
	if persist {
		c.loop.persistUnstartedMerge(w.target.sessionKey, msg)
		return
	}
	logger.DebugCF("agent", "Submitting inbound batch", map[string]any{
		"channel": msg.Channel, "message_count": len(w.items), "media_count": len(msg.Media),
		"wait_ms": time.Since(msg.Context.ReceivedAt).Milliseconds(),
	})
	c.loop.dispatchInbound(c.ctx, msg, w.target)
}

func (c *inboundCollector) cancel(w *inboundWindow, stop bus.InboundMessage) {
	al := c.loop
	if al.mediaStore != nil {
		for _, item := range w.items {
			if item.MediaScope != "" {
				if err := al.mediaStore.ReleaseAll(item.MediaScope); err != nil {
					logger.WarnCF(
						"agent",
						"Failed to release canceled inbound media",
						map[string]any{"channel": item.Channel},
					)
				}
			}
		}
	}
	if !isSilentStopRequest(stop) {
		text := commands.FormatStopReplyForLanguage(commands.StopResult{Stopped: true}, al.botLanguage())
		al.publishInboundResponse(c.ctx, &stop, w.target.sessionKey, text)
	}
}
