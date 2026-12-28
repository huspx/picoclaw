package telegram

import (
	"context"
	"time"

	"github.com/mymmrac/telego"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/logger"
)

const telegramBotSettingsSyncTimeout = 15 * time.Second

// startBotSettingsSync applies optional Bot API setMySettings fields once at
// startup. Failures are logged and never block channel startup.
func (c *TelegramChannel) startBotSettingsSync(parent context.Context) {
	if c == nil || c.tgCfg == nil || c.tgCfg.BotSettings == nil {
		return
	}
	params := telegramSetMySettingsParams(c.tgCfg.BotSettings)
	if params == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(parent, telegramBotSettingsSyncTimeout)
		defer cancel()
		if err := c.bot.SetMySettings(ctx, params); err != nil {
			logger.WarnCF("telegram", "Failed to sync Telegram bot settings", map[string]any{
				"error": err.Error(),
			})
		}
	}()
}

func telegramSetMySettingsParams(settings *config.TelegramBotSettings) *telego.SetMySettingsParams {
	if settings == nil {
		return nil
	}
	params := &telego.SetMySettingsParams{
		SupportsInlineQueries:      settings.SupportsInlineQueries,
		InlineQueryPlaceholder:     settings.InlineQueryPlaceholder,
		NeedsInlineQueryLocation:   settings.NeedsInlineQueryLocation,
		CanJoinGroups:              settings.CanJoinGroups,
		CanReadAllGroupMessages:    settings.CanReadAllGroupMessages,
		CanConnectToBusiness:       settings.CanConnectToBusiness,
		CanManageBots:              settings.CanManageBots,
		SupportsGuestQueries:       settings.SupportsGuestQueries,
		SupportsJoinRequestQueries: settings.SupportsJoinRequestQueries,
		HasTopicsEnabled:           settings.HasTopicsEnabled,
		AllowsUsersToCreateTopics:  settings.AllowsUsersToCreateTopics,
		HasTopicSidebar:            settings.HasTopicSidebar,
		CanCommunicateWithBots:     settings.CanCommunicateWithBots,
	}
	if settings.CallbackQueryMode != "" {
		mode := settings.CallbackQueryMode
		params.CallbackQueryMode = &mode
	}
	if settings.InlineFeedbackShareDenominator > 0 {
		denominator := settings.InlineFeedbackShareDenominator
		params.InlineFeedbackShareDenominator = &denominator
	}
	return params
}
