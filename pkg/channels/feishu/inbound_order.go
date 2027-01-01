//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"sync"
	"time"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/commands"
	"github.com/sipeed/picoclaw/pkg/logger"
)

const feishuInboundDedupLimit = 4096

type feishuOrderKey struct {
	tenant, chat, sender string
}

type feishuOrderSlot struct {
	key        feishuOrderKey
	topic      string
	received   time.Time
	done       chan struct{}
	cancel     context.CancelFunc
	canceled   bool
	publishing bool
	afterStop  <-chan struct{}
}

type feishuInboundOrder struct {
	mu              sync.Mutex
	seen            map[string]struct{}
	seenFIFO        []string
	tails           map[feishuOrderKey]*feishuOrderSlot
	stops           map[feishuOrderKey]*feishuOrderSlot
	pending         map[*feishuOrderSlot]struct{}
	stopping        bool
	downloads       chan struct{}
	downloadTimeout time.Duration
}

// admit atomically deduplicates and registers a receipt before resource work.
func (o *feishuInboundOrder) admit(
	tenant, chat, sender, topic, id string,
	ordered, stop bool,
) (*feishuOrderSlot, <-chan struct{}, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.stopping {
		return nil, nil, false
	}
	if id != "" {
		if o.seen == nil {
			o.seen = make(map[string]struct{})
		}
		key := chat + "\x00" + id
		if _, exists := o.seen[key]; exists {
			return nil, nil, false
		}
		if len(o.seenFIFO) == feishuInboundDedupLimit {
			delete(o.seen, o.seenFIFO[0])
			o.seenFIFO = o.seenFIFO[1:]
		}
		o.seen[key] = struct{}{}
		o.seenFIFO = append(o.seenFIFO, key)
	}
	key := feishuOrderKey{tenant: tenant, chat: chat, sender: sender}
	var previous <-chan struct{}
	if stop {
		for slot := range o.pending {
			if slot.key == key && slot.topic == topic && slot != o.stops[key] {
				// Only the head can be publishing. Let that already-committed
				// event enter the bus before its stop, never wait on a download.
				if slot.publishing {
					previous = slot.done
					continue
				}
				slot.canceled = true
				if slot.cancel != nil {
					slot.cancel()
				}
			}
		}
	}
	if !ordered && !stop {
		return nil, previous, true
	}
	if o.downloads == nil {
		o.downloads = make(chan struct{}, 8)
	}
	if o.tails == nil {
		o.tails = make(map[feishuOrderKey]*feishuOrderSlot)
	}
	if o.pending == nil {
		o.pending = make(map[*feishuOrderSlot]struct{})
	}
	slot := &feishuOrderSlot{key: key, topic: topic, received: time.Now(), done: make(chan struct{})}
	if prior := o.stops[key]; prior != nil {
		slot.afterStop = prior.done
	}
	if stop {
		// Later receipts can start downloading, but cannot overtake this
		// stop while it is being published to the Agent inbox.
		if o.stops == nil {
			o.stops = make(map[feishuOrderKey]*feishuOrderSlot)
		}
		o.stops[key] = slot
	} else {
		if tail := o.tails[key]; tail != nil {
			previous = tail.done
		}
		o.tails[key] = slot
	}
	o.pending[slot] = struct{}{}
	return slot, previous, true
}

func (o *feishuInboundOrder) setCancel(slot *feishuOrderSlot, cancel context.CancelFunc) {
	o.mu.Lock()
	defer o.mu.Unlock()
	slot.cancel = cancel
	if slot.canceled || o.stopping {
		cancel()
	}
}

func (o *feishuInboundOrder) finish(slot *feishuOrderSlot) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.pending, slot)
	if o.stops[slot.key] == slot {
		delete(o.stops, slot.key)
	}
	if o.tails[slot.key] == slot {
		delete(o.tails, slot.key)
	}
	close(slot.done)
}

func (o *feishuInboundOrder) start() {
	o.mu.Lock()
	o.stopping = false
	o.mu.Unlock()
}

func (o *feishuInboundOrder) stop(ctx context.Context) error {
	o.mu.Lock()
	o.stopping = true
	pending := make([]<-chan struct{}, 0, len(o.pending))
	for slot := range o.pending {
		if slot.cancel != nil {
			slot.cancel()
		}
		pending = append(pending, slot.done)
	}
	o.seen = nil
	o.seenFIFO = nil
	o.mu.Unlock()
	for _, done := range pending {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

type feishuPreparedInbound struct {
	media    []string
	replyID  string
	timedOut bool
}

// State changes must not overtake an earlier attachment. Queries, approvals
// and stop remain independent of the download queue.
func orderedControl(cmd string) bool {
	switch cmd {
	case "new", "reset", "session", "sessions", "sessionlist", "workspace", "workspaces", "ws", "wsl",
		"switch", "model", "models", "clear", "incognito", "use", "batch", "send", "cancel":
		return true
	}
	return false
}

// handleMergeInbound performs early group admission before taking a sequence
// number. Rejected groups and control messages keep the existing path.
func (c *FeishuChannel) handleMergeInbound(
	ctx context.Context, message *larkim.EventMessage, sender *larkim.EventSender,
	senderInfo bus.SenderInfo,
) bool {
	chatID, messageID := stringValue(message.ChatId), stringValue(message.MessageId)
	messageType, raw := stringValue(message.MessageType), stringValue(message.Content)
	content := extractContent(messageType, raw)
	in := bus.InboundContext{
		Channel: c.Name(), ChatID: chatID, SenderID: senderInfo.PlatformID,
		MessageID: messageID, TopicID: stringValue(message.ThreadId),
		ReplyToMessageID: replyTargetID(message), Raw: buildInboundMetadata(message, sender),
	}
	if sender != nil && stringValue(sender.TenantKey) != "" {
		in.SpaceType, in.SpaceID = "tenant", stringValue(sender.TenantKey)
	}
	if stringValue(message.ChatType) == "p2p" {
		in.ChatType = "direct"
	} else {
		in.ChatType = "group"
		in.Mentioned = c.isBotMentioned(message) || c.autoTopicMention(message)
		if len(message.Mentions) > 0 {
			content = stripMentionPlaceholders(content, message.Mentions)
		}
		respond, cleaned := c.ShouldRespondInGroup(in.Mentioned, content)
		if !respond {
			return false
		}
		content = cleaned
	}
	cmd, _ := commands.CommandName(content)
	// An attachment answering a pending question must keep its place ahead
	// of /new even though the answer itself bypasses collection.
	bypass := c.BypassInboundMerge(in, content)
	control := messageType == larkim.MsgTypeText && !orderedControl(cmd) &&
		(commands.HasCommandPrefix(content) || (c.config.CardMenu && isMenuCommand(content)) || bypass)
	stop := cmd == "stop"
	topic := in.TopicID
	if thread, _ := c.threadPolicy(&in); thread && topic == "" {
		topic = messageID
	}
	slot, previous, accepted := c.inboundOrder.admit(
		in.SpaceID,
		chatID,
		senderInfo.PlatformID,
		topic,
		messageID,
		!control,
		stop,
	)
	if !accepted {
		return true
	}
	if control && !stop {
		return false
	}
	defer c.inboundOrder.finish(slot)
	if slot.afterStop != nil {
		<-slot.afterStop
	}
	if stop {
		if previous != nil {
			<-previous
		}
		if err := c.HandleInboundContext(ctx, chatID, content, nil, in, senderInfo); err != nil {
			logger.Warn("Failed to publish Feishu stop request")
		}
		return true
	}
	if messageID != "" && senderInfo.PlatformID != "unknown" && cmd == "" && !bypass {
		in.ReceivedAt = slot.received
	}

	store := c.GetMediaStore()
	scope := channels.BuildMediaScope(c.Name(), chatID, messageID)
	var prepared feishuPreparedInbound
	if messageType != larkim.MsgTypeText || (in.ReplyToMessageID == "" && in.TopicID != "" && cmd == "") {
		prepared = c.prepareOrderedMedia(ctx, slot, message, scope)
	}
	recordInboundSource(in.Raw, sender, messageType, raw, len(prepared.media) > 0)
	if previous != nil {
		<-previous
	}

	c.inboundOrder.mu.Lock()
	canceled := slot.canceled
	slot.publishing = !canceled
	c.inboundOrder.mu.Unlock()
	if messageType == larkim.MsgTypeInteractive {
		_, urls := extractCardImageKeys(raw)
		prepared.media = append(prepared.media, urls...)
	}
	content = appendMediaTags(content, messageType, prepared.media)
	if len(prepared.media) == 0 &&
		(messageType == larkim.MsgTypeFile || messageType == larkim.MsgTypeImage || messageType == larkim.MsgTypeAudio || messageType == larkim.MsgTypeMedia) {
		if content != "" {
			content += " "
		}
		content += "[attachment unavailable]"
	}
	if content == "" {
		content = "[empty message]"
	}
	if prepared.replyID != "" {
		in.ReplyToMessageID = prepared.replyID
	}
	if in.ReplyToMessageID != "" && cmd == "" {
		in.Raw["merge_pending_quote"] = "true"
		if prepared.timedOut {
			in.Raw["merge_download_timeout"] = "true"
		}
	}
	if canceled {
		if in.ChatType == "group" {
			c.CaptureGroupHistory(chatID, content, prepared.media, in, senderInfo)
		}
		if store != nil && messageID != "" {
			releaseOrderedMedia(store, scope)
		}
		return true
	}
	storeBoundedSyncMap(&c.lastInbound, chatID, bus.InboundContext{ChatType: in.ChatType}, 1024)
	if err := c.HandleInboundContext(
		context.WithoutCancel(ctx),
		chatID,
		content,
		prepared.media,
		in,
		senderInfo,
	); err != nil {
		if store != nil && messageID != "" {
			releaseOrderedMedia(store, scope)
		}
	} else if c.config.AssistantCenterCard && isNewSessionCommand(content) {
		c.sendAssistantCenterCard(ctx, chatID, in.ChatType)
	}
	return true
}

func recordInboundSource(metadata map[string]string, sender *larkim.EventSender, kind, raw string, hasMedia bool) {
	if hasMedia {
		metadata["inbound_media_fingerprint"] = inboundMediaFingerprint(kind, raw)
	}
	if sender == nil || sender.SenderId == nil {
		return
	}
	idType := "open_id"
	if stringValue(sender.SenderId.UserId) != "" {
		idType = "user_id"
	} else if stringValue(sender.SenderId.OpenId) == "" && stringValue(sender.SenderId.UnionId) != "" {
		idType = "union_id"
	}
	metadata["reply_sender_id_type"] = idType
}

func releaseOrderedMedia(store interface{ ReleaseAll(scope string) error }, scope string) {
	if err := store.ReleaseAll(scope); err != nil {
		logger.Warn("Failed to release discarded Feishu attachment")
	}
}

func (c *FeishuChannel) prepareOrderedMedia(
	ctx context.Context,
	slot *feishuOrderSlot,
	message *larkim.EventMessage,
	scope string,
) feishuPreparedInbound {
	// The download budget is independent from the quiet period. A small
	// collection window must not make normal file downloads impossible.
	timeout := c.inboundOrder.downloadTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	workCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	c.inboundOrder.setCancel(slot, cancel)
	store := c.GetMediaStore()
	id := stringValue(message.MessageId)
	select {
	case c.inboundOrder.downloads <- struct{}{}:
	case <-workCtx.Done():
		return feishuPreparedInbound{}
	}
	results := make(chan feishuPreparedInbound)
	go func() {
		defer func() { <-c.inboundOrder.downloads }()
		var result feishuPreparedInbound
		if store != nil && id != "" {
			result.media = c.downloadInboundMediaInScope(
				workCtx,
				id,
				stringValue(message.MessageType),
				stringValue(message.Content),
				store,
				scope,
			)
		}
		// Only the parent ID is needed to separate batches. The winning
		// anchor resolves its quote once, after admission to a turn.
		if replyTargetID(message) == "" && stringValue(message.ThreadId) != "" {
			result.replyID = c.resolveReplyTargetMessageID(workCtx, message)
		}
		select {
		case results <- result:
		case <-workCtx.Done():
			if store != nil && id != "" {
				releaseOrderedMedia(store, scope)
			}
		}
	}()
	select {
	case result := <-results:
		return result
	case <-workCtx.Done():
		return feishuPreparedInbound{timedOut: true}
	}
}
