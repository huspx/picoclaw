package bus

import (
	"cmp"
	"strings"
)

// RouteChatType supports receipts that only carry the original channel metadata.
func (in *InboundContext) RouteChatType() string {
	return cmp.Or(strings.TrimSpace(in.ChatType), in.Raw["chat_type"])
}

// ThreadID prefers the normalized topic. Keep the raw fallback intact for
// callers comparing source identities, including inbound collection.
func (in *InboundContext) ThreadID() string {
	return cmp.Or(strings.TrimSpace(in.TopicID), in.Raw["thread_id"])
}

// CopyReplyRouteTo pins an implicit reply without retaining quoted content,
// attachments or other inbound metadata. The caller owns the destination chat.
func (in *InboundContext) CopyReplyRouteTo(out *InboundContext) {
	if in.ChatType != "" {
		out.ChatType = in.ChatType
	}
	out.MessageID = in.MessageID
	out.TopicID = in.TopicID
	out.Mentioned = in.Mentioned
	out.BotSender = in.BotSender
	if in.BotSender {
		out.SenderID = in.SenderID
	}
	out.ReplyToMessageID = in.ReplyToMessageID
	if thread, root := in.Raw["thread_id"], in.Raw["root_id"]; thread != "" || root != "" {
		out.Raw = map[string]string{"thread_id": thread, "root_id": root}
	}
}

// NormalizeInboundMessage ensures the inbound context is normalized and keeps
// convenience mirrors in sync for runtime consumers.
func NormalizeInboundMessage(msg InboundMessage) InboundMessage {
	if msg.Context.Channel == "" {
		msg.Context.Channel = msg.Channel
	}
	if msg.Context.ChatID == "" {
		msg.Context.ChatID = msg.ChatID
	}
	if msg.Context.SenderID == "" {
		msg.Context.SenderID = msg.SenderID
	}
	if msg.Context.MessageID == "" {
		msg.Context.MessageID = msg.MessageID
	}
	msg.Context = normalizeInboundContext(msg.Context)
	msg.Channel = msg.Context.Channel
	msg.SenderID = msg.Context.SenderID
	msg.ChatID = msg.Context.ChatID
	if msg.MessageID == "" {
		msg.MessageID = msg.Context.MessageID
	}
	if msg.Context.MessageID == "" {
		msg.Context.MessageID = msg.MessageID
	}
	return msg
}

func (ctx InboundContext) isZero() bool {
	return ctx.Channel == "" &&
		ctx.Account == "" &&
		ctx.ChatID == "" &&
		ctx.ChatType == "" &&
		ctx.TopicID == "" &&
		ctx.SpaceID == "" &&
		ctx.SpaceType == "" &&
		ctx.SenderID == "" &&
		ctx.MessageID == "" &&
		!ctx.Mentioned &&
		ctx.ReplyToMessageID == "" &&
		ctx.ReplyToSenderID == "" &&
		len(ctx.ReplyHandles) == 0 &&
		len(ctx.Raw) == 0 &&
		ctx.ReplyReference == nil
}

func normalizeInboundContext(ctx InboundContext) InboundContext {
	ctx.Channel = strings.TrimSpace(ctx.Channel)
	ctx.Account = strings.TrimSpace(ctx.Account)
	ctx.ChatID = strings.TrimSpace(ctx.ChatID)
	ctx.ChatType = normalizeKind(ctx.ChatType)
	ctx.TopicID = strings.TrimSpace(ctx.TopicID)
	ctx.SpaceID = strings.TrimSpace(ctx.SpaceID)
	ctx.SpaceType = normalizeKind(ctx.SpaceType)
	ctx.SenderID = strings.TrimSpace(ctx.SenderID)
	ctx.MessageID = strings.TrimSpace(ctx.MessageID)
	ctx.ReplyToMessageID = strings.TrimSpace(ctx.ReplyToMessageID)
	ctx.ReplyToSenderID = strings.TrimSpace(ctx.ReplyToSenderID)
	ctx.ReplyHandles = cloneStringMap(ctx.ReplyHandles)
	ctx.Raw = cloneStringMap(ctx.Raw)
	ctx.ReplyReference = normalizeReplyReference(ctx.ReplyReference)
	return ctx
}

func normalizeReplyReference(ref *ReplyReference) *ReplyReference {
	if ref == nil {
		return nil
	}
	cloned := *ref
	cloned.MessageID = strings.TrimSpace(cloned.MessageID)
	cloned.AuthorID = strings.TrimSpace(cloned.AuthorID)
	cloned.AuthorName = strings.TrimSpace(cloned.AuthorName)
	cloned.Images = append([]string(nil), ref.Images...)
	if len(ref.Attachments) > 0 {
		cloned.Attachments = make([]ReplyAttachment, len(ref.Attachments))
		for i, attachment := range ref.Attachments {
			attachment.Kind = strings.ToLower(strings.TrimSpace(attachment.Kind))
			attachment.Name = strings.TrimSpace(attachment.Name)
			cloned.Attachments[i] = attachment
		}
	} else {
		cloned.Attachments = nil
	}
	return &cloned
}

func cloneStringMap(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}

	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func normalizeKind(kind string) string {
	return strings.ToLower(strings.TrimSpace(kind))
}
