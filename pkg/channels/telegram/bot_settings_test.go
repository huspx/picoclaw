package telegram

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sipeed/picoclaw/pkg/config"
)

func TestTelegramSetMySettingsParamsMapping(t *testing.T) {
	require.Nil(t, telegramSetMySettingsParams(nil))

	trueVal := true
	falseVal := false
	params := telegramSetMySettingsParams(&config.TelegramBotSettings{
		SupportsInlineQueries:          &trueVal,
		InlineQueryPlaceholder:         "Search docs",
		NeedsInlineQueryLocation:       &falseVal,
		InlineFeedbackShareDenominator: 100,
		CanJoinGroups:                  &trueVal,
		CanReadAllGroupMessages:        &falseVal,
		CallbackQueryMode:              "inline",
	})
	require.NotNil(t, params)
	require.NotNil(t, params.SupportsInlineQueries)
	assert.True(t, *params.SupportsInlineQueries)
	assert.Equal(t, "Search docs", params.InlineQueryPlaceholder)
	require.NotNil(t, params.NeedsInlineQueryLocation)
	assert.False(t, *params.NeedsInlineQueryLocation)
	require.NotNil(t, params.InlineFeedbackShareDenominator)
	assert.Equal(t, 100, *params.InlineFeedbackShareDenominator)
	require.NotNil(t, params.CallbackQueryMode)
	assert.Equal(t, "inline", *params.CallbackQueryMode)
	assert.Nil(t, params.CanConnectToBusiness)
	assert.Nil(t, params.HasTopicsEnabled)
}

func TestTelegramValidateBotSettings(t *testing.T) {
	cfg := &config.TelegramSettings{}
	assert.NoError(t, cfg.ValidateBotSettings())

	cfg.BotSettings = &config.TelegramBotSettings{InlineFeedbackShareDenominator: 2}
	assert.Error(t, cfg.ValidateBotSettings())

	cfg.BotSettings = &config.TelegramBotSettings{InlineFeedbackShareDenominator: 100}
	assert.NoError(t, cfg.ValidateBotSettings())

	cfg.BotSettings = &config.TelegramBotSettings{CallbackQueryMode: "bogus"}
	assert.Error(t, cfg.ValidateBotSettings())

	cfg.BotSettings = &config.TelegramBotSettings{CallbackQueryMode: "auto"}
	assert.NoError(t, cfg.ValidateBotSettings())
}
