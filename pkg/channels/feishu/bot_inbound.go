//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"sync"
	"time"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/commands"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/identity"
	"github.com/sipeed/picoclaw/pkg/logger"
)

// Only exact configured pairs reach this map. Seen events and reply chains
// are separate so a burst of unrelated outbound traffic cannot evict dedup IDs.
type botInboundGate struct {
	mu         sync.Mutex
	rules      map[config.FeishuBotInboundRule]*botRuleState
	seen, sent *channels.BoundedCache[botMessageKey, struct{}]
}

type botMessageKey struct{ chat, id string }

type botRuleState struct {
	active               bool
	lastStart, lastReply time.Time
	echoes               int
}

const botEchoLimit = 3

func newBotMessageCache() *channels.BoundedCache[botMessageKey, struct{}] {
	return channels.NewBoundedCache[botMessageKey, struct{}](4096, 10*time.Minute)
}

func (c *FeishuChannel) botInboundEnabled() bool {
	return c.config != nil && c.config.BotInbound != nil && c.config.BotInbound.Enabled
}

// SetBotPeerCheck is wired before Start. Only the receiving manager can see
// local peers, and their identities become known after bot/v3/info succeeds.
func (c *FeishuChannel) SetBotPeerCheck(check func(string, string, string) bool) {
	c.botPeerCheck = check
}

// AcceptsBotSource checks this instance's configured direction only, without
// asking the peer to evaluate its own reverse rule recursively.
func (c *FeishuChannel) AcceptsBotSource(chat, sender, self string) bool {
	if !c.botInboundEnabled() || self == "" || self == sender || c.botOpenID.Load() != self {
		return false
	}
	for _, rule := range c.config.BotInbound.Rules {
		if rule.ChatID == chat && rule.SenderOpenID == sender {
			return true
		}
	}
	return false
}

func (c *FeishuChannel) allowedBotRule(rule config.FeishuBotInboundRule) bool {
	self, _ := c.botOpenID.Load().(string)
	return c.IsRunning() && c.AcceptsBotSource(rule.ChatID, rule.SenderOpenID, self) &&
		(c.botPeerCheck == nil || c.botPeerCheck(rule.ChatID, rule.SenderOpenID, self))
}

func (c *FeishuChannel) rememberSent(chat, id string) {
	if !c.botInboundEnabled() || id == "" {
		return
	}
	g := &c.botGate
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.sent == nil {
		g.sent = newBotMessageCache()
	}
	g.sent.Put(botMessageKey{chat, id}, struct{}{})
}

// Even an empty or unmentioned reply can become the parent of a later @.
// Track those links without reserving a turn or advancing the cooldown.
func (g *botInboundGate) inheritReplyLocked(in *bus.InboundContext) bool {
	if g.sent == nil {
		return false
	}
	for _, id := range []string{in.MessageID, in.ReplyToMessageID, in.Raw["root_id"]} {
		if id == "" {
			continue
		}
		if _, ok := g.sent.Peek(botMessageKey{in.ChatID, id}); ok {
			g.sent.Put(botMessageKey{in.ChatID, in.MessageID}, struct{}{})
			return true
		}
	}
	return false
}

func (g *botInboundGate) reserve(rule config.FeishuBotInboundRule, in *bus.InboundContext, now time.Time) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.seen == nil {
		g.seen = newBotMessageCache()
		g.rules = make(map[config.FeishuBotInboundRule]*botRuleState)
	}
	key := botMessageKey{in.ChatID, in.MessageID}
	if !g.seen.AddIfAbsent(key, struct{}{}) {
		return "duplicate"
	}
	s := g.rules[rule]
	if s == nil {
		s = &botRuleState{}
		g.rules[rule] = s
	}
	if s.echoes >= botEchoLimit {
		return "paused"
	}
	// Include new messages rejected by the cooldown, never redeliveries.
	if !s.lastReply.IsZero() && now.Sub(s.lastReply) <= 10*time.Second {
		s.echoes++
		if s.echoes == botEchoLimit {
			return "echo_limit"
		}
	} else {
		s.echoes = 0
	}
	if g.inheritReplyLocked(in) {
		return "reply_chain"
	}
	// Spacing starts by at least 30s also bounds any minute to three starts.
	if s.active || (!s.lastStart.IsZero() && now.Sub(s.lastStart) < 30*time.Second) {
		return "busy_or_cooldown"
	}
	s.active, s.lastStart = true, now
	in.BotDone = sync.OnceFunc(func() {
		g.mu.Lock()
		s.active = false
		g.mu.Unlock()
	})
	return ""
}

func (g *botInboundGate) paused(rule config.FeishuBotInboundRule) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.rules[rule]
	return s != nil && s.echoes >= botEchoLimit
}

func (c *FeishuChannel) receiveBotMessage(ctx context.Context, event *larkim.P2MessageReceiveV1) error {
	if !c.botInboundEnabled() || event.EventV2Base == nil || event.EventV2Base.Header == nil {
		return nil
	}
	header := event.EventV2Base.Header
	if header.AppID == "" || header.AppID != c.config.AppID {
		return nil
	}
	m, sender := event.Event.Message, event.Event.Sender
	tenant := stringValue(sender.TenantKey)
	if tenant == "" || tenant != header.TenantKey || sender.SenderId == nil || stringValue(sender.SenderType) != "bot" {
		return nil
	}
	if stringValue(m.ChatType) != "group" || strings.TrimSpace(stringValue(m.MessageId)) == "" {
		return nil
	}
	rule := config.FeishuBotInboundRule{
		ChatID:       stringValue(m.ChatId),
		SenderOpenID: stringValue(sender.SenderId.OpenId),
	}
	if rule.ChatID == "" || rule.SenderOpenID == "" || !c.allowedBotRule(rule) {
		return nil
	}
	from := bus.SenderInfo{
		Platform: c.Name(), PlatformID: rule.SenderOpenID,
		CanonicalID: identity.BuildCanonicalID(c.Name(), rule.SenderOpenID),
	}
	if !c.MatchesAllowList(from) {
		return nil
	}
	in := bus.InboundContext{
		Channel: c.Name(), ChatID: rule.ChatID, ChatType: "group", SpaceType: "tenant", SpaceID: tenant,
		SenderID: rule.SenderOpenID, MessageID: stringValue(m.MessageId), Mentioned: true, BotSender: true,
		TopicID: stringValue(m.ThreadId), ReplyToMessageID: replyTargetID(m), Raw: buildInboundMetadata(m, sender),
	}
	var body string
	if c.isBotMentioned(m) {
		if respond, text := c.ShouldRespondInGroup(true, botRequestText(m)); respond {
			body = text
		}
	}
	if body == "" || commands.HasCommandPrefix(body) {
		c.botGate.mu.Lock()
		c.botGate.inheritReplyLocked(&in)
		c.botGate.mu.Unlock()
		return nil
	}
	in.Raw["sender_type"] = "bot"
	if reason := c.botGate.reserve(rule, &in, time.Now()); reason != "" {
		fields := map[string]any{
			"channel":    c.Name(),
			"chat_id":    rule.ChatID,
			"message_id": in.MessageID,
			"reason":     reason,
		}
		if reason == "echo_limit" {
			logger.WarnCF("feishu", "Bot inbound rule paused", fields)
		} else {
			logger.DebugCF("feishu", "Bot request rejected", fields)
		}
		return nil
	}
	in.BotAllowed = func() bool { return c.allowedBotRule(rule) && !c.botGate.paused(rule) }
	if c.BypassInboundMerge(in, body) {
		in.BotDone()
		return nil
	}
	err := c.PublishDirectInbound(ctx, bus.InboundMessage{Context: in, Sender: from, Content: body})
	if err != nil {
		in.BotDone()
	}
	return err
}

// Only extract visible text. Never follow links, read a quoted message or
// expose the resource keys and mentions embedded in a rich post.
func botRequestText(m *larkim.EventMessage) string {
	raw := []byte(stringValue(m.Content))
	switch stringValue(m.MessageType) {
	case larkim.MsgTypeText:
		var text struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &text) == nil {
			return stripMentionPlaceholders(text.Text, m.Mentions)
		}
	case larkim.MsgTypePost:
		var post struct {
			Title   string `json:"title"`
			Content [][]struct {
				Tag  string `json:"tag"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(raw, &post) != nil {
			return ""
		}
		var b strings.Builder
		b.WriteString(post.Title)
		for _, row := range post.Content {
			b.WriteByte('\n')
			for _, node := range row {
				if node.Tag == "text" || node.Tag == "a" {
					b.WriteString(node.Text)
				}
			}
		}
		return stripMentionPlaceholders(b.String(), m.Mentions)
	}
	return ""
}

var botMentionTag = regexp.MustCompile(`(?i)<\s*/?\s*at\b`)

func (c *FeishuChannel) sendBotReply(
	ctx context.Context,
	msg bus.OutboundMessage,
	opts feishuSendOptions,
) ([]string, error) {
	rule := config.FeishuBotInboundRule{ChatID: msg.ChatID, SenderOpenID: msg.Context.SenderID}
	if msg.Context.ChatType != "group" || msg.Context.MessageID == "" || !c.allowedBotRule(rule) ||
		c.botGate.paused(rule) {
		return nil, channels.ErrSendFailed
	}
	// Feishu interprets <at user_id="…"> even in a plain text message.
	text := botMentionTag.ReplaceAllStringFunc(msg.Content, func(tag string) string { return "＜" + tag[1:] })
	id, err := c.sendTextWithOptions(ctx, msg.ChatID, text, opts)
	if err != nil {
		return nil, err
	}
	g := &c.botGate
	g.mu.Lock()
	if s := g.rules[rule]; s != nil {
		s.lastReply = time.Now()
	}
	g.mu.Unlock()
	return []string{id}, nil
}
