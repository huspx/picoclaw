package slack

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/slack-go/slack"
	"github.com/slack-go/slack/slackevents"
	"github.com/slack-go/slack/socketmode"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/identity"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/media"
	"github.com/sipeed/picoclaw/pkg/utils"
)

const (
	slackReplyLookupTimeout = 5 * time.Second
	slackReplyCacheTTL      = 30 * time.Second
	slackReplyCacheMaxSize  = 1024
	slackReplyMaxImageBytes = 20 << 20
	slackReplyMaxRedirects  = 5
)

var errSlackReplyNotFound = errors.New("slack replied message not found")

type slackCachedReplyMessage struct {
	msg    *slack.Msg
	expiry time.Time
}

type SlackChannel struct {
	*channels.BaseChannel
	config          *config.SlackSettings
	api             *slack.Client
	socketClient    *socketmode.Client
	botUserID       string
	teamID          string
	ctx             context.Context
	cancel          context.CancelFunc
	pendingAcks     sync.Map
	replyCache      sync.Map
	uploadFileFn    func(context.Context, slack.UploadFileParameters) error
	postTextFn      func(context.Context, string, string, string) error
	replyHTTPClient *http.Client
	replyHostAllow  func(host string) bool
}

type slackMessageRef struct {
	ChannelID string
	Timestamp string
}

func NewSlackChannel(
	bc *config.Channel,
	cfg *config.SlackSettings,
	messageBus *bus.MessageBus,
) (*SlackChannel, error) {
	if cfg.BotToken.String() == "" || cfg.AppToken.String() == "" {
		return nil, fmt.Errorf("slack bot_token and app_token are required")
	}

	api := slack.New(
		cfg.BotToken.String(),
		slack.OptionAppLevelToken(cfg.AppToken.String()),
	)

	socketClient := socketmode.New(api)

	base := channels.NewBaseChannel("slack", cfg, messageBus, bc.AllowFrom,
		channels.WithMaxMessageLength(40000),
		channels.WithGroupTrigger(bc.GroupTrigger),
		channels.WithReasoningChannelID(bc.ReasoningChannelID),
	)

	ch := &SlackChannel{
		BaseChannel:  base,
		config:       cfg,
		api:          api,
		socketClient: socketClient,
		uploadFileFn: func(ctx context.Context, params slack.UploadFileParameters) error {
			_, err := api.UploadFileContext(ctx, params)
			return err
		},
		postTextFn: func(ctx context.Context, channelID, threadTS, text string) error {
			opts := []slack.MsgOption{slack.MsgOptionText(text, false)}
			if threadTS != "" {
				opts = append(opts, slack.MsgOptionTS(threadTS))
			}
			_, _, err := api.PostMessageContext(ctx, channelID, opts...)
			return err
		},
	}
	ch.SetOwner(ch)
	return ch, nil
}

func (c *SlackChannel) Start(ctx context.Context) error {
	logger.InfoC("slack", "Starting Slack channel (Socket Mode)")

	c.ctx, c.cancel = context.WithCancel(ctx)

	authResp, err := c.api.AuthTest()
	if err != nil {
		return fmt.Errorf("slack auth test failed: %w", err)
	}
	c.botUserID = authResp.UserID
	c.teamID = authResp.TeamID

	logger.InfoCF("slack", "Slack bot connected", map[string]any{
		"bot_user_id": c.botUserID,
		"team":        authResp.Team,
	})

	go c.eventLoop()

	go func() {
		if err := c.socketClient.RunContext(c.ctx); err != nil {
			if c.ctx.Err() == nil {
				logger.ErrorCF("slack", "Socket Mode connection error", map[string]any{
					"error": err.Error(),
				})
			}
		}
	}()

	c.SetRunning(true)
	logger.InfoC("slack", "Slack channel started (Socket Mode)")
	return nil
}

func (c *SlackChannel) Stop(ctx context.Context) error {
	logger.InfoC("slack", "Stopping Slack channel")

	if c.cancel != nil {
		c.cancel()
	}

	c.SetRunning(false)
	logger.InfoC("slack", "Slack channel stopped")
	return nil
}

func (c *SlackChannel) Send(ctx context.Context, msg bus.OutboundMessage) ([]string, error) {
	if !c.IsRunning() {
		return nil, channels.ErrNotRunning
	}

	deliveryChatID, channelID, threadTS := resolveSlackOutboundTarget(msg.ChatID, &msg.Context)
	if channelID == "" {
		return nil, fmt.Errorf("invalid slack chat ID: %s", msg.ChatID)
	}

	opts := []slack.MsgOption{
		slack.MsgOptionText(msg.Content, false),
	}

	if msg.ReplyToMessageID != "" && threadTS == "" {
		// Answer to the message by creating a Thread under it
		opts = append(opts, slack.MsgOptionTS(msg.ReplyToMessageID))
	} else if threadTS != "" {
		// If we are already in a thread, continue in the thread
		opts = append(opts, slack.MsgOptionTS(threadTS))
	}

	_, ts, err := c.api.PostMessageContext(ctx, channelID, opts...)
	if err != nil {
		return nil, fmt.Errorf("slack send: %w", channels.ErrTemporary)
	}

	if ref, ok := c.pendingAcks.LoadAndDelete(deliveryChatID); ok {
		msgRef, ok := ref.(slackMessageRef)
		if !ok {
			return []string{ts}, nil
		}
		c.api.AddReaction("white_check_mark", slack.ItemRef{
			Channel:   msgRef.ChannelID,
			Timestamp: msgRef.Timestamp,
		})
	}

	logger.DebugCF("slack", "Message sent", map[string]any{
		"channel_id": channelID,
		"thread_ts":  threadTS,
	})

	return []string{ts}, nil
}

// SendMedia implements the channels.MediaSender interface.
func (c *SlackChannel) SendMedia(ctx context.Context, msg bus.OutboundMediaMessage) ([]string, error) {
	if !c.IsRunning() {
		return nil, channels.ErrNotRunning
	}

	_, channelID, threadTS := resolveSlackMediaOutboundTarget(msg.ChatID, &msg.Context)
	if channelID == "" {
		return nil, fmt.Errorf("invalid slack chat ID: %s", msg.ChatID)
	}

	store := c.GetMediaStore()
	if store == nil {
		return nil, fmt.Errorf("no media store available: %w", channels.ErrSendFailed)
	}

	caption := slackFirstMediaCaption(msg.Parts)
	sentAny := false
	for _, part := range msg.Parts {
		localPath, err := store.Resolve(part.Ref)
		if err != nil {
			logger.ErrorCF("slack", "Failed to resolve media ref", map[string]any{
				"ref":   part.Ref,
				"error": err.Error(),
			})
			continue
		}

		filename := part.Filename
		if filename == "" {
			filename = "file"
		}

		title := part.Caption
		if title == "" {
			title = filename
		}

		err = c.uploadFileFn(ctx, slack.UploadFileParameters{
			Channel:         channelID,
			ThreadTimestamp: threadTS,
			File:            localPath,
			Filename:        filename,
			Title:           title,
		})
		if err != nil {
			logger.ErrorCF("slack", "Failed to upload media", map[string]any{
				"filename": filename,
				"error":    err.Error(),
			})
			return nil, fmt.Errorf("slack send media: %w", channels.ErrTemporary)
		}
		sentAny = true
	}

	if sentAny && caption != "" {
		if err := c.postTextFn(ctx, channelID, threadTS, caption); err != nil {
			return nil, fmt.Errorf("slack send media caption fallback: %w", channels.ErrTemporary)
		}
	}

	// UploadFile does not expose the posted message timestamp in its
	// response; returning nil avoids conflating file IDs with message IDs.
	return nil, nil
}

func slackFirstMediaCaption(parts []bus.MediaPart) string {
	for _, part := range parts {
		if caption := strings.TrimSpace(part.Caption); caption != "" {
			return caption
		}
	}
	return ""
}

// ReactToMessage implements channels.ReactionCapable.
// It adds an "eyes" (👀) reaction to the inbound message and returns an undo function
// that removes the reaction.
func (c *SlackChannel) ReactToMessage(ctx context.Context, chatID, messageID string) (func(), error) {
	channelID, _ := parseSlackChatID(chatID)
	if channelID == "" {
		return func() {}, nil
	}

	c.api.AddReaction("eyes", slack.ItemRef{
		Channel:   channelID,
		Timestamp: messageID,
	})

	return func() {
		c.api.RemoveReaction("eyes", slack.ItemRef{
			Channel:   channelID,
			Timestamp: messageID,
		})
	}, nil
}

func (c *SlackChannel) eventLoop() {
	for {
		select {
		case <-c.ctx.Done():
			return
		case event, ok := <-c.socketClient.Events:
			if !ok {
				return
			}
			switch event.Type {
			case socketmode.EventTypeEventsAPI:
				c.handleEventsAPI(event)
			case socketmode.EventTypeSlashCommand:
				c.handleSlashCommand(event)
			case socketmode.EventTypeInteractive:
				if event.Request != nil {
					c.socketClient.Ack(*event.Request)
				}
			}
		}
	}
}

func (c *SlackChannel) handleEventsAPI(event socketmode.Event) {
	if event.Request != nil {
		c.socketClient.Ack(*event.Request)
	}

	eventsAPIEvent, ok := event.Data.(slackevents.EventsAPIEvent)
	if !ok {
		return
	}

	switch ev := eventsAPIEvent.InnerEvent.Data.(type) {
	case *slackevents.MessageEvent:
		c.handleMessageEvent(ev)
	case *slackevents.AppMentionEvent:
		c.handleAppMention(ev)
	}
}

func (c *SlackChannel) handleMessageEvent(ev *slackevents.MessageEvent) {
	if ev.User != "" && ev.User == c.botUserID {
		return
	}

	// Bot/app messages are dropped by default. They are only published when the
	// channel and sender both appear in the configured two-key allowlists.
	isBotMessage := isSlackBotMessageEvent(ev)
	if isBotMessage {
		if !c.botMessageAllowed(ev) {
			logger.DebugCF("slack", "Bot message rejected by allowlist", map[string]any{
				"bot_id":  ev.BotID,
				"channel": ev.Channel,
			})
			return
		}
	} else {
		if ev.User == "" {
			return
		}
		if ev.SubType != "" && ev.SubType != "file_share" {
			return
		}
	}

	senderID := ev.User
	if isBotMessage {
		if botSenderID := slackBotMessageSenderID(ev); botSenderID != "" {
			senderID = botSenderID
		}
	}
	if senderID == "" {
		senderID = slackBotMessageSenderID(ev)
	}

	// Human messages go through the owner allowlist; bot messages are gated by
	// the explicit bot allowlist above.
	sender := bus.SenderInfo{
		Platform:    "slack",
		PlatformID:  senderID,
		CanonicalID: identity.BuildCanonicalID("slack", senderID),
	}
	if !isBotMessage {
		if strings.HasPrefix(ev.Channel, "D") {
			if !c.AuthorizeDM(c.ctx, sender, func(replyCtx context.Context, text string) error {
				if c.postTextFn != nil {
					return c.postTextFn(replyCtx, ev.Channel, ev.ThreadTimeStamp, text)
				}
				opts := []slack.MsgOption{slack.MsgOptionText(text, false)}
				if ev.ThreadTimeStamp != "" {
					opts = append(opts, slack.MsgOptionTS(ev.ThreadTimeStamp))
				}
				_, _, err := c.api.PostMessageContext(replyCtx, ev.Channel, opts...)
				return err
			}) {
				logger.DebugCF("slack", "Message rejected by allowlist", map[string]any{
					"user_id": ev.User,
				})
				return
			}
		} else if !c.IsAllowedSender(sender) {
			logger.DebugCF("slack", "Message rejected by allowlist", map[string]any{
				"user_id": ev.User,
			})
			return
		}
	}

	channelID := ev.Channel
	threadTS := ev.ThreadTimeStamp
	messageTS := ev.TimeStamp

	chatID := channelID
	if threadTS != "" {
		chatID = channelID + "/" + threadTS
	}

	c.storePendingAck(chatID, slackMessageRef{
		ChannelID: channelID,
		Timestamp: messageTS,
	})

	content := ev.Text
	if content == "" && ev.Message != nil {
		content = ev.Message.Text
	}
	explicitMention := c.botUserID != "" && strings.Contains(content, fmt.Sprintf("<@%s>", c.botUserID))
	content = c.stripBotMention(content)

	// In non-DM channels, apply group trigger filtering. Explicitly allowlisted
	// bot messages are treated as intentional mentions.
	if !strings.HasPrefix(channelID, "D") {
		mentioned := isBotMessage || explicitMention
		respond, cleaned := c.ShouldRespondInGroup(mentioned, content)
		if !respond {
			inboundCtx := c.buildInboundContext(channelID, threadTS, messageTS, senderID, "channel")
			if historyContent := slackHistoryContent(content, ev); historyContent != "" {
				c.CaptureGroupHistory(chatID, historyContent, nil, inboundCtx, sender)
			}
			c.PublishGroupAutoReplyCandidate(context.Background(), chatID, content, inboundCtx, sender)
			return
		}
		content = cleaned
	}

	ctx := c.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	peerKind := "channel"
	if strings.HasPrefix(channelID, "D") {
		peerKind = "direct"
	}

	scope := channels.BuildMediaScope("slack", chatID, messageTS)
	inboundCtx := c.buildInboundContext(channelID, threadTS, messageTS, senderID, peerKind)
	if threadTS != "" && threadTS != messageTS {
		inboundCtx.ReplyToMessageID = threadTS
		inboundCtx.ReplyReference = c.buildReplyReference(ctx, channelID, threadTS, scope)
	}

	var mediaPaths []string

	// Helper to register a local file with the media store
	storeMedia := func(localPath, filename string) string {
		if store := c.GetMediaStore(); store != nil {
			ref, err := store.Store(localPath, media.MediaMeta{
				Filename:      filename,
				Source:        "slack",
				CleanupPolicy: media.CleanupPolicyDeleteOnCleanup,
			}, scope)
			if err == nil {
				return ref
			}
		}
		return localPath // fallback
	}

	if ev.Message != nil && len(ev.Message.Files) > 0 {
		for _, file := range ev.Message.Files {
			localPath := c.downloadSlackFile(file)
			if localPath == "" {
				continue
			}
			mediaPaths = append(mediaPaths, storeMedia(localPath, file.Name))
			content += fmt.Sprintf("\n[file: %s]", file.Name)
		}
	}

	if strings.TrimSpace(content) == "" && inboundCtx.ReplyReference == nil {
		return
	}

	logger.DebugCF("slack", "Received message", map[string]any{
		"sender_id":  senderID,
		"chat_id":    chatID,
		"preview":    utils.Truncate(content, 50),
		"has_thread": threadTS != "",
	})

	c.HandleInboundContext(ctx, chatID, content, mediaPaths, inboundCtx, sender)
}

func (c *SlackChannel) buildInboundContext(
	channelID, threadTS, messageTS, senderID, peerKind string,
) bus.InboundContext {
	metadata := map[string]string{
		"message_ts": messageTS,
		"channel_id": channelID,
		"thread_ts":  threadTS,
		"platform":   "slack",
		"team_id":    c.teamID,
	}
	inboundCtx := bus.InboundContext{
		Channel:   c.Name(),
		Account:   c.teamID,
		ChatID:    channelID,
		ChatType:  peerKind,
		SenderID:  senderID,
		MessageID: messageTS,
		SpaceID:   c.teamID,
		SpaceType: "workspace",
		Raw:       metadata,
	}
	if threadTS != "" {
		inboundCtx.TopicID = threadTS
	}
	return inboundCtx
}

func slackHistoryContent(content string, ev *slackevents.MessageEvent) string {
	historyContent := content
	if ev != nil && ev.Message != nil && len(ev.Message.Files) > 0 {
		for _, file := range ev.Message.Files {
			name := strings.TrimSpace(file.Name)
			if name == "" {
				name = "file"
			}
			placeholder := fmt.Sprintf("[file: %s]", name)
			if strings.TrimSpace(historyContent) == "" {
				historyContent = placeholder
			} else {
				historyContent += "\n" + placeholder
			}
		}
	}
	return strings.TrimSpace(historyContent)
}

func isSlackBotMessageEvent(ev *slackevents.MessageEvent) bool {
	if ev == nil {
		return false
	}
	if ev.SubType == "bot_message" || ev.BotID != "" {
		return true
	}
	if ev.Message != nil {
		if ev.Message.SubType == "bot_message" || ev.Message.BotID != "" {
			return true
		}
		if ev.Message.BotProfile != nil && ev.Message.BotProfile.AppID != "" {
			return true
		}
	}
	return false
}

func slackBotMessageSenderID(ev *slackevents.MessageEvent) string {
	if ev == nil {
		return ""
	}
	if ev.BotID != "" {
		return ev.BotID
	}
	if ev.Message != nil {
		if ev.Message.BotID != "" {
			return ev.Message.BotID
		}
		if ev.Message.BotProfile != nil {
			return ev.Message.BotProfile.AppID
		}
	}
	return ""
}

func slackListContains(values []string, want string) bool {
	want = strings.TrimSpace(want)
	if want == "" {
		return false
	}
	for _, value := range values {
		if strings.EqualFold(strings.TrimSpace(value), want) {
			return true
		}
	}
	return false
}

// slackBotMessageAllowed reports whether a bot/app message matches both the
// channel and sender allowlists. Empty lists keep the historical default drop.
func slackBotMessageAllowed(
	ev *slackevents.MessageEvent,
	channelID string,
	channels []string,
	senders []string,
) bool {
	if len(channels) == 0 || len(senders) == 0 {
		return false
	}
	if !slackListContains(channels, channelID) {
		return false
	}
	sender := slackBotMessageSenderID(ev)
	return slackListContains(senders, sender)
}

func (c *SlackChannel) botMessageAllowed(ev *slackevents.MessageEvent) bool {
	if c.config == nil {
		return false
	}
	return slackBotMessageAllowed(
		ev,
		ev.Channel,
		[]string(c.config.BotMessageChannels),
		[]string(c.config.BotMessageSenders),
	)
}

func (c *SlackChannel) handleAppMention(ev *slackevents.AppMentionEvent) {
	if ev.User == c.botUserID || ev.BotID != "" {
		return
	}

	if !c.IsAllowedSender(bus.SenderInfo{
		Platform:    "slack",
		PlatformID:  ev.User,
		CanonicalID: identity.BuildCanonicalID("slack", ev.User),
	}) {
		logger.DebugCF("slack", "Mention rejected by allowlist", map[string]any{
			"user_id": ev.User,
		})
		return
	}

	senderID := ev.User
	mentionSender := bus.SenderInfo{
		Platform:    "slack",
		PlatformID:  senderID,
		CanonicalID: identity.BuildCanonicalID("slack", senderID),
	}
	channelID := ev.Channel
	threadTS := ev.ThreadTimeStamp
	messageTS := ev.TimeStamp

	var chatID string
	if threadTS != "" {
		chatID = channelID + "/" + threadTS
	} else {
		chatID = channelID + "/" + messageTS
	}

	c.storePendingAck(chatID, slackMessageRef{
		ChannelID: channelID,
		Timestamp: messageTS,
	})

	ctx := c.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	content := c.stripBotMention(ev.Text)

	var (
		replyToMessageID string
		replyReference   *bus.ReplyReference
	)
	if threadTS != "" && threadTS != messageTS {
		scope := channels.BuildMediaScope("slack", chatID, messageTS)
		replyToMessageID = threadTS
		replyReference = c.buildReplyReference(ctx, channelID, threadTS, scope)
	}

	if strings.TrimSpace(content) == "" && replyReference == nil {
		return
	}

	mentionPeerKind := "channel"
	if strings.HasPrefix(channelID, "D") {
		mentionPeerKind = "direct"
	}

	metadata := map[string]string{
		"message_ts": messageTS,
		"channel_id": channelID,
		"thread_ts":  threadTS,
		"platform":   "slack",
		"is_mention": "true",
		"team_id":    c.teamID,
	}
	inboundCtx := bus.InboundContext{
		Channel:          c.Name(),
		Account:          c.teamID,
		ChatID:           channelID,
		ChatType:         mentionPeerKind,
		TopicID:          threadTS,
		SenderID:         senderID,
		MessageID:        messageTS,
		SpaceID:          c.teamID,
		SpaceType:        "workspace",
		Mentioned:        true,
		ReplyToMessageID: replyToMessageID,
		ReplyReference:   replyReference,
		Raw:              metadata,
	}

	c.HandleInboundContext(ctx, chatID, content, nil, inboundCtx, mentionSender)
}

func (c *SlackChannel) handleSlashCommand(event socketmode.Event) {
	cmd, ok := event.Data.(slack.SlashCommand)
	if !ok {
		return
	}

	if event.Request != nil {
		c.socketClient.Ack(*event.Request)
	}

	cmdSender := bus.SenderInfo{
		Platform:    "slack",
		PlatformID:  cmd.UserID,
		CanonicalID: identity.BuildCanonicalID("slack", cmd.UserID),
	}
	if !c.IsAllowedSender(cmdSender) {
		logger.DebugCF("slack", "Slash command rejected by allowlist", map[string]any{
			"user_id": cmd.UserID,
		})
		return
	}

	senderID := cmd.UserID
	channelID := cmd.ChannelID
	chatID := channelID
	content := cmd.Text

	if strings.TrimSpace(content) == "" {
		content = "help"
	}

	metadata := map[string]string{
		"channel_id": channelID,
		"platform":   "slack",
		"is_command": "true",
		"trigger_id": cmd.TriggerID,
		"team_id":    c.teamID,
	}

	logger.DebugCF("slack", "Slash command received", map[string]any{
		"sender_id": senderID,
		"command":   cmd.Command,
		"text":      utils.Truncate(content, 50),
	})
	peerKind := "channel"
	if strings.HasPrefix(channelID, "D") {
		peerKind = "direct"
	}
	inboundCtx := bus.InboundContext{
		Channel:   c.Name(),
		Account:   c.teamID,
		ChatID:    channelID,
		ChatType:  peerKind,
		SenderID:  senderID,
		SpaceID:   c.teamID,
		SpaceType: "workspace",
		Raw:       metadata,
	}

	c.HandleInboundContext(c.ctx, chatID, content, nil, inboundCtx, cmdSender)
}

func (c *SlackChannel) downloadSlackFile(file slack.File) string {
	downloadURL := file.URLPrivateDownload
	if downloadURL == "" {
		downloadURL = file.URLPrivate
	}
	if downloadURL == "" {
		logger.ErrorCF("slack", "No download URL for file", map[string]any{"file_id": file.ID})
		return ""
	}

	return utils.DownloadFile(downloadURL, file.Name, utils.DownloadOptions{
		LoggerPrefix: "slack",
		ExtraHeaders: map[string]string{
			"Authorization": "Bearer " + c.config.BotToken.String(),
		},
	})
}

// storePendingAck bounds pendingAcks so messages that never produce a reply
// cannot grow the map indefinitely.
func (c *SlackChannel) storePendingAck(chatID string, ref slackMessageRef) {
	if _, exists := c.pendingAcks.Load(chatID); !exists {
		const maxPendingAcks = 1024
		count := 0
		c.pendingAcks.Range(func(_, _ any) bool {
			count++
			return count < maxPendingAcks
		})
		if count >= maxPendingAcks {
			evict := maxPendingAcks / 4
			c.pendingAcks.Range(func(k, _ any) bool {
				c.pendingAcks.Delete(k)
				evict--
				return evict > 0
			})
		}
	}
	c.pendingAcks.Store(chatID, ref)
}

func (c *SlackChannel) stripBotMention(text string) string {
	mention := fmt.Sprintf("<@%s>", c.botUserID)
	text = strings.ReplaceAll(text, mention, "")
	return strings.TrimSpace(text)
}

func parseSlackChatID(chatID string) (channelID, threadTS string) {
	parts := strings.SplitN(chatID, "/", 2)
	channelID = parts[0]
	if len(parts) > 1 {
		threadTS = parts[1]
	}
	return channelID, threadTS
}

func resolveSlackOutboundTarget(chatID string, outboundCtx *bus.InboundContext) (string, string, string) {
	deliveryChatID := strings.TrimSpace(chatID)
	if deliveryChatID == "" && outboundCtx != nil {
		deliveryChatID = strings.TrimSpace(outboundCtx.ChatID)
	}
	channelID, threadTS := parseSlackChatID(deliveryChatID)
	if threadTS == "" && outboundCtx != nil {
		threadTS = strings.TrimSpace(outboundCtx.TopicID)
		if threadTS != "" && channelID != "" {
			deliveryChatID = channelID + "/" + threadTS
		}
	}
	return deliveryChatID, channelID, threadTS
}

func resolveSlackMediaOutboundTarget(chatID string, outboundCtx *bus.InboundContext) (string, string, string) {
	deliveryChatID := strings.TrimSpace(chatID)
	if deliveryChatID == "" && outboundCtx != nil {
		deliveryChatID = strings.TrimSpace(outboundCtx.ChatID)
	}
	channelID, threadTS := parseSlackChatID(deliveryChatID)
	if threadTS == "" && outboundCtx != nil {
		threadTS = strings.TrimSpace(outboundCtx.TopicID)
		if threadTS != "" && channelID != "" {
			deliveryChatID = channelID + "/" + threadTS
		}
	}
	return deliveryChatID, channelID, threadTS
}

func (c *SlackChannel) buildReplyReference(
	ctx context.Context,
	channelID, threadTS, scope string,
) *bus.ReplyReference {
	if channelID == "" || threadTS == "" {
		return nil
	}
	if c.api == nil {
		return &bus.ReplyReference{MessageID: threadTS, UnavailableReason: "not-found"}
	}

	lookupCtx, cancel := context.WithTimeout(ctx, slackReplyLookupTimeout)
	defer cancel()

	msg, err := c.fetchThreadRootMessage(lookupCtx, channelID, threadTS)
	if err != nil {
		logger.DebugCF("slack", "Failed to fetch replied thread root message", map[string]any{
			"channel_id": channelID,
			"thread_ts":  threadTS,
			"error":      err.Error(),
		})
		return &bus.ReplyReference{
			MessageID:         threadTS,
			UnavailableReason: classifySlackReplyError(err),
		}
	}
	if msg.SubType == "tombstone" {
		return &bus.ReplyReference{MessageID: threadTS, UnavailableReason: "deleted"}
	}
	if msg.SubType == slack.MsgSubTypeEkmAccessDenied {
		return &bus.ReplyReference{MessageID: threadTS, UnavailableReason: "permission-denied"}
	}

	ref := &bus.ReplyReference{
		MessageID: threadTS,
		Content:   strings.TrimSpace(msg.Text),
	}
	ref.AuthorID, ref.AuthorName = slackReplyAuthor(msg)

	for _, file := range msg.Files {
		kind := slackFileAttachmentKind(file)
		if kind == "image" {
			if mediaRef := c.downloadSlackReplyImage(lookupCtx, file, scope); mediaRef != "" {
				ref.Images = append(ref.Images, mediaRef)
			}
			continue
		}
		name := strings.TrimSpace(file.Name)
		if name == "" {
			name = strings.TrimSpace(file.Title)
		}
		if name == "" {
			name = kind
		}
		ref.Attachments = append(ref.Attachments, bus.ReplyAttachment{
			Kind: kind,
			Name: name,
		})
	}

	if ref.Content == "" && len(ref.Images) == 0 && len(ref.Attachments) == 0 {
		ref.UnavailableReason = "not-delivered"
	}
	return ref
}

func (c *SlackChannel) fetchThreadRootMessage(
	ctx context.Context,
	channelID, threadTS string,
) (*slack.Msg, error) {
	cacheKey := channelID + "/" + threadTS
	now := time.Now()
	if cached, ok := c.replyCache.Load(cacheKey); ok {
		entry, ok := cached.(*slackCachedReplyMessage)
		if ok && entry != nil && entry.msg != nil && now.Before(entry.expiry) {
			return entry.msg, nil
		}
		c.replyCache.Delete(cacheKey)
	}

	resp, err := c.api.GetConversationHistoryContext(ctx, &slack.GetConversationHistoryParameters{
		ChannelID: channelID,
		Latest:    threadTS,
		Oldest:    threadTS,
		Inclusive: true,
		Limit:     1,
	})
	if err != nil {
		return nil, err
	}
	if resp == nil || len(resp.Messages) == 0 {
		return nil, errSlackReplyNotFound
	}
	// Strictly require an exact timestamp match; otherwise Slack returned a
	// nearby message instead of the thread root.
	if resp.Messages[0].Timestamp != threadTS {
		return nil, errSlackReplyNotFound
	}

	msgCopy := resp.Messages[0].Msg
	c.storeCachedReplyMessage(cacheKey, &msgCopy, now)
	return &msgCopy, nil
}

func (c *SlackChannel) storeCachedReplyMessage(cacheKey string, msg *slack.Msg, now time.Time) {
	if _, exists := c.replyCache.Load(cacheKey); !exists {
		count := 0
		c.replyCache.Range(func(k, v any) bool {
			entry, ok := v.(*slackCachedReplyMessage)
			if !ok || entry == nil || !now.Before(entry.expiry) {
				c.replyCache.Delete(k)
				return true
			}
			count++
			return true
		})
		if count >= slackReplyCacheMaxSize {
			evict := slackReplyCacheMaxSize / 4
			if evict < 1 {
				evict = 1
			}
			c.replyCache.Range(func(k, _ any) bool {
				c.replyCache.Delete(k)
				evict--
				return evict > 0
			})
		}
	}
	c.replyCache.Store(cacheKey, &slackCachedReplyMessage{
		msg:    msg,
		expiry: now.Add(slackReplyCacheTTL),
	})
}

func classifySlackReplyError(err error) string {
	if err == nil || errors.Is(err, errSlackReplyNotFound) {
		return "not-found"
	}
	var code string
	var slackErr slack.SlackErrorResponse
	var slackErrPtr *slack.SlackErrorResponse
	switch {
	case errors.As(err, &slackErr):
		code = slackErr.Err
	case errors.As(err, &slackErrPtr) && slackErrPtr != nil:
		code = slackErrPtr.Err
	default:
		code = err.Error()
	}
	code = strings.ToLower(strings.TrimSpace(code))
	switch code {
	case "missing_scope", "not_in_channel", "ekm_access_denied":
		return "permission-denied"
	case "message_not_found", "thread_not_found", "channel_not_found":
		return "not-found"
	}
	if strings.Contains(code, "missing_scope") ||
		strings.Contains(code, "not_in_channel") ||
		strings.Contains(code, "ekm_access_denied") {
		return "permission-denied"
	}
	return "not-found"
}

func slackReplyAuthor(msg *slack.Msg) (authorID, authorName string) {
	if msg == nil {
		return "", ""
	}
	authorID = strings.TrimSpace(msg.User)
	if authorID == "" {
		authorID = strings.TrimSpace(msg.BotID)
	}
	if authorID == "" && msg.BotProfile != nil {
		authorID = strings.TrimSpace(msg.BotProfile.AppID)
	}
	authorName = strings.TrimSpace(msg.Username)
	if authorName == "" && msg.BotProfile != nil {
		authorName = strings.TrimSpace(msg.BotProfile.Name)
	}
	return authorID, authorName
}

func slackFileAttachmentKind(file slack.File) string {
	mimeType := strings.ToLower(strings.TrimSpace(file.Mimetype))
	if strings.HasPrefix(mimeType, "image/") {
		return "image"
	}
	if strings.HasPrefix(mimeType, "audio/") {
		return "audio"
	}
	if strings.HasPrefix(mimeType, "video/") {
		return "video"
	}

	ft := strings.ToLower(strings.TrimSpace(file.Filetype))
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(strings.TrimSpace(file.Name)), "."))
	for _, token := range []string{ft, ext} {
		switch token {
		case "png", "jpg", "jpeg", "gif", "webp", "bmp", "tiff", "tif", "heic", "heif", "svg", "ico":
			return "image"
		case "mp3", "wav", "m4a", "ogg", "flac", "aac", "opus", "wma", "amr", "silk":
			return "audio"
		case "mp4", "mov", "avi", "mkv", "webm", "wmv", "flv", "m4v", "3gp":
			return "video"
		}
	}
	return "file"
}

func isAllowedSlackFileHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if h == "" {
		return false
	}
	for _, domain := range []string{"slack.com", "slack-edge.com", "slack-files.com", "slack-imgs.com"} {
		if h == domain || strings.HasSuffix(h, "."+domain) {
			return true
		}
	}
	return false
}

func validateSlackFileURL(rawURL string, hostAllowed func(string) bool, requireHTTPS bool) error {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("invalid slack file URL: %w", err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if requireHTTPS {
		if scheme != "https" {
			return fmt.Errorf("slack file URL must use https")
		}
	} else if scheme != "http" && scheme != "https" {
		return fmt.Errorf("slack file URL must use http or https")
	}
	if parsed.User != nil {
		return fmt.Errorf("slack file URL must not contain userinfo")
	}
	host := parsed.Hostname()
	if hostAllowed == nil {
		hostAllowed = isAllowedSlackFileHost
	}
	if !hostAllowed(host) {
		return fmt.Errorf("slack file host %q is not allowed", host)
	}
	return nil
}

func (c *SlackChannel) newSlackReplyHTTPClient(hostAllowed func(string) bool, requireHTTPS bool) (*http.Client, error) {
	var client *http.Client
	if c.replyHTTPClient != nil {
		timeout := slackReplyLookupTimeout
		if c.replyHTTPClient.Timeout > 0 && c.replyHTTPClient.Timeout < timeout {
			timeout = c.replyHTTPClient.Timeout
		}
		client = &http.Client{
			Transport:     c.replyHTTPClient.Transport,
			Timeout:       timeout,
			CheckRedirect: c.replyHTTPClient.CheckRedirect,
		}
	} else {
		var err error
		client, err = utils.CreateSafeHTTPClient(utils.SafeHTTPClientOptions{
			Timeout:      slackReplyLookupTimeout,
			MaxRedirects: slackReplyMaxRedirects,
		})
		if err != nil {
			return nil, fmt.Errorf("create safe slack reply client: %w", err)
		}
	}

	origCheckRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= slackReplyMaxRedirects {
			return fmt.Errorf("stopped after %d redirects", slackReplyMaxRedirects)
		}
		// Validate every hop against the Slack host allowlist before sending
		// the request so Bearer tokens can never be forwarded to third parties.
		if err := validateSlackFileURL(req.URL.String(), hostAllowed, requireHTTPS); err != nil {
			return fmt.Errorf("slack reply redirect rejected: %w", err)
		}
		if origCheckRedirect != nil {
			return origCheckRedirect(req, via)
		}
		return nil
	}
	return client, nil
}

func (c *SlackChannel) downloadSlackReplyImage(
	ctx context.Context,
	file slack.File,
	scope string,
) string {
	store := c.GetMediaStore()
	if store == nil {
		return ""
	}
	downloadURL := strings.TrimSpace(file.URLPrivateDownload)
	if downloadURL == "" {
		downloadURL = strings.TrimSpace(file.URLPrivate)
	}
	if downloadURL == "" {
		return ""
	}

	requireHTTPS := c.replyHTTPClient == nil
	hostAllowed := c.replyHostAllow
	if hostAllowed == nil {
		hostAllowed = isAllowedSlackFileHost
	}
	if err := validateSlackFileURL(downloadURL, hostAllowed, requireHTTPS); err != nil {
		logger.WarnCF("slack", "Blocked unsafe quoted image URL", map[string]any{
			"file_id": file.ID,
			"error":   err.Error(),
		})
		return ""
	}
	if c.replyHTTPClient == nil {
		if err := utils.ValidateSafeHTTPURL(downloadURL, nil, nil); err != nil {
			logger.WarnCF("slack", "Blocked private quoted image URL", map[string]any{
				"file_id": file.ID,
				"error":   err.Error(),
			})
			return ""
		}
	}

	client, err := c.newSlackReplyHTTPClient(hostAllowed, requireHTTPS)
	if err != nil {
		logger.WarnCF("slack", "Failed to create quoted image HTTP client", map[string]any{
			"file_id": file.ID,
			"error":   err.Error(),
		})
		return ""
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		logger.WarnCF("slack", "Failed to create quoted image request", map[string]any{
			"file_id": file.ID,
			"error":   utils.SanitizeErrorForLog(err),
		})
		return ""
	}
	if c.config != nil && c.config.BotToken.String() != "" {
		req.Header.Set("Authorization", "Bearer "+c.config.BotToken.String())
	}
	if c.replyHTTPClient == nil {
		utils.AllowConfiguredProxyFirstHop(req, client.Transport)
	}

	resp, err := client.Do(req)
	if err != nil {
		logger.WarnCF("slack", "Failed to download quoted image", map[string]any{
			"file_id": file.ID,
			"error":   utils.SanitizeErrorForLog(err),
			"url":     utils.SanitizeURLForLog(downloadURL),
		})
		return ""
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		logger.WarnCF("slack", "Quoted image download returned non-200 status", map[string]any{
			"file_id": file.ID,
			"status":  resp.StatusCode,
		})
		return ""
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, slackReplyMaxImageBytes+1))
	if err != nil {
		logger.WarnCF("slack", "Failed to read quoted image body", map[string]any{
			"file_id": file.ID,
			"error":   err.Error(),
		})
		return ""
	}
	if len(data) == 0 || len(data) > slackReplyMaxImageBytes {
		logger.WarnCF("slack", "Quoted image size out of bounds", map[string]any{
			"file_id": file.ID,
			"size":    len(data),
		})
		return ""
	}

	mediaDir := media.TempDir()
	if err := os.MkdirAll(mediaDir, 0o700); err != nil {
		logger.WarnCF("slack", "Failed to create media directory for quoted image", map[string]any{
			"file_id": file.ID,
			"error":   err.Error(),
		})
		return ""
	}
	filename := strings.TrimSpace(file.Name)
	if filename == "" {
		filename = "image.png"
	}
	safeName := utils.SanitizeFilename(filename)
	tmpFile, err := os.CreateTemp(mediaDir, "slack_reply_*_"+safeName)
	if err != nil {
		logger.WarnCF("slack", "Failed to create temp file for quoted image", map[string]any{
			"file_id": file.ID,
			"error":   err.Error(),
		})
		return ""
	}
	localPath := tmpFile.Name()
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(localPath)
		logger.WarnCF("slack", "Failed to write quoted image", map[string]any{
			"file_id": file.ID,
			"error":   err.Error(),
		})
		return ""
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(localPath)
		logger.WarnCF("slack", "Failed to close quoted image", map[string]any{
			"file_id": file.ID,
			"error":   err.Error(),
		})
		return ""
	}

	contentType := strings.TrimSpace(file.Mimetype)
	if contentType == "" {
		contentType = strings.TrimSpace(resp.Header.Get("Content-Type"))
	}
	ref, err := store.Store(localPath, media.MediaMeta{
		Filename:      filename,
		ContentType:   contentType,
		Source:        "slack",
		CleanupPolicy: media.CleanupPolicyDeleteOnCleanup,
	}, scope)
	if err != nil {
		_ = os.Remove(localPath)
		logger.WarnCF("slack", "Failed to store quoted image", map[string]any{
			"file_id": file.ID,
			"error":   err.Error(),
		})
		return ""
	}
	return ref
}
