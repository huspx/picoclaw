package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/sipeed/picoclaw/pkg/bottext"
)

// Validate aggregates semantic configuration checks and returns a joined error
// if any check fails.
func Validate(cfg *Config) error {
	errs := ValidateAll(cfg)
	if len(errs) == 0 {
		return nil
	}
	joined := make([]error, 0, len(errs))
	for _, msg := range errs {
		joined = append(joined, errors.New(msg))
	}
	return errors.Join(joined...)
}

// NormalizeGroupAutoReply enforces the auto-reply safety invariant without
// rejecting existing config files: once context-aware group auto-reply is
// enabled, unmentioned messages are decided by its confidence gate instead of
// falling through to a normal full turn. Loading a config that predates this
// invariant therefore turns mention_only on for that channel.
func NormalizeGroupAutoReply(channels ChannelsConfig) {
	for _, bc := range channels {
		if bc == nil {
			continue
		}
		if ar := bc.GroupTrigger.AutoReply; ar != nil && ar.Enabled {
			bc.GroupTrigger.MentionOnly = true
		}
	}
}

// ValidateAll checks the config for common errors before saving or starting.
// It returns a list of human-readable error strings; empty means valid.
func ValidateAll(cfg *Config) []string {
	if cfg == nil {
		return []string{"config is nil"}
	}

	var errs []string

	// Validate model_list entries
	if err := cfg.ValidateModelList(); err != nil {
		errs = append(errs, err.Error())
	}

	if err := cfg.ValidateTurnProfile(); err != nil {
		errs = append(errs, err.Error())
	}

	if err := cfg.ValidateExecSecurity(); err != nil {
		errs = append(errs, err.Error())
	}

	// Gateway port range
	if cfg.Gateway.Port != 0 && (cfg.Gateway.Port < 1 || cfg.Gateway.Port > 65535) {
		errs = append(errs, fmt.Sprintf("gateway.port %d is out of valid range (1-65535)", cfg.Gateway.Port))
	}

	if err := cfg.Heartbeat.QuietHours.Validate(); err != nil {
		errs = append(errs, err.Error())
	}

	errs = append(errs, cfg.Backup.Validate()...)

	if !bottext.IsSupported(cfg.Agents.Defaults.BotLanguage) {
		errs = append(errs, fmt.Sprintf(
			"agents.defaults.bot_language %q is not supported (want zh, en, pt-BR, bn-IN or cs)",
			cfg.Agents.Defaults.BotLanguage,
		))
	}

	agentIDs := make(map[string]struct{})
	if len(cfg.Agents.List) == 0 {
		agentIDs["main"] = struct{}{}
	} else {
		seenNorm := make(map[string]string, len(cfg.Agents.List))
		defaultCount := 0
		for i, agentCfg := range cfg.Agents.List {
			if agentCfg.Default {
				defaultCount++
			}
			rawID := strings.TrimSpace(agentCfg.ID)
			if rawID == "" {
				errs = append(errs, fmt.Sprintf("agents.list[%d].id is required", i))
				continue
			}
			normID := normalizeAgentID(rawID)
			if prev, exists := seenNorm[normID]; exists {
				errs = append(errs, fmt.Sprintf(
					"agents.list[%d].id %q duplicates %q (normalized %q)",
					i, rawID, prev, normID,
				))
			} else {
				seenNorm[normID] = rawID
			}
			agentIDs[strings.ToLower(rawID)] = struct{}{}
			agentIDs[normID] = struct{}{}
		}
		if defaultCount > 1 {
			errs = append(errs, "agents.list has multiple default agents")
		}
		for i, agentCfg := range cfg.Agents.List {
			if agentCfg.Subagents == nil {
				continue
			}
			for _, allow := range agentCfg.Subagents.AllowAgents {
				target := strings.TrimSpace(allow)
				if target == "" || target == "*" {
					continue
				}
				if _, ok := agentIDs[normalizeAgentID(target)]; !ok {
					if _, rawOK := agentIDs[strings.ToLower(target)]; !rawOK {
						errs = append(errs, fmt.Sprintf(
							"agents.list[%d].subagents.allow_agents references unknown agent %q",
							i, target,
						))
					}
				}
			}
		}
	}
	if cfg.Agents.Dispatch != nil {
		for i, rule := range cfg.Agents.Dispatch.Rules {
			target := strings.TrimSpace(rule.Agent)
			if target == "" {
				errs = append(errs, fmt.Sprintf("agents.dispatch.rules[%d].agent is required", i))
			} else {
				normTarget := normalizeAgentID(target)
				if _, ok := agentIDs[normTarget]; !ok {
					if _, rawOK := agentIDs[strings.ToLower(target)]; !rawOK {
						errs = append(errs, fmt.Sprintf(
							"agents.dispatch.rules[%d].agent %q does not match a configured agent",
							i, target,
						))
					}
				}
			}
			if !dispatchSelectorHasConstraint(rule.When) {
				errs = append(errs, fmt.Sprintf(
					"agents.dispatch.rules[%d].when must specify at least one condition",
					i,
				))
			}
		}
	}
	for name, bc := range cfg.Channels {
		if bc == nil {
			continue
		}
		if agentID := strings.TrimSpace(bc.AgentID); agentID != "" {
			normID := normalizeAgentID(agentID)
			if _, ok := agentIDs[strings.ToLower(agentID)]; !ok {
				if _, normOK := agentIDs[normID]; !normOK {
					errs = append(errs, fmt.Sprintf(
						"channel %q agent_id %q does not match a configured agent",
						name,
						agentID,
					))
				}
			}
		}
		if alias := bc.DisplayName; len([]rune(alias)) > 64 {
			errs = append(errs, fmt.Sprintf("channel %q alias must be 64 characters or fewer", name))
		}
		if err := ValidateDMPolicy(bc.DMPolicy); err != nil {
			errs = append(errs, fmt.Sprintf("channel %q: %v", name, err))
		}
		if bc.Type == ChannelFeishu || (bc.Type == "" && name == ChannelFeishu) {
			channel := bc
			if bc.Type == "" {
				// Match InitChannelList's map-key inference without changing the
				// configuration being validated.
				inferred := *bc
				inferred.Type = name
				inferred.extend = nil
				channel = &inferred
			}
			decoded, err := channel.GetDecoded()
			if err != nil {
				errs = append(errs, err.Error())
			} else if settings, ok := decoded.(*FeishuSettings); ok {
				if err := validateFeishuFallback(name, settings); err != nil {
					errs = append(errs, err.Error())
				}
			}
		}
		if ar := bc.GroupTrigger.AutoReply; ar != nil {
			if ar.ConfidenceThreshold != 0 && (ar.ConfidenceThreshold < 0.5 || ar.ConfidenceThreshold > 1.0) {
				errs = append(errs, fmt.Sprintf(
					"channel %q group_trigger.auto_reply.confidence_threshold must be in [0.5, 1.0]",
					name,
				))
			}
			if ar.CooldownSeconds < 0 || (ar.Enabled && ar.CooldownSeconds > 0 && ar.CooldownSeconds < 10) {
				errs = append(errs, fmt.Sprintf(
					"channel %q group_trigger.auto_reply.cooldown_seconds must be >= 10 when enabled",
					name,
				))
			}
			if ar.MaxRepliesPerHour < 0 || ar.MaxRepliesPerHour > 60 {
				errs = append(errs, fmt.Sprintf(
					"channel %q group_trigger.auto_reply.max_replies_per_hour must be in [1, 60]",
					name,
				))
			}
			if ar.MinMessagesBetweenReplies < 0 || ar.MinMessagesBetweenReplies > 200 {
				errs = append(errs, fmt.Sprintf(
					"channel %q group_trigger.auto_reply.min_messages_between_replies must be in [0, 200]",
					name,
				))
			}
			if ar.MinMessageChars < 0 || ar.MinMessageChars > 500 {
				errs = append(errs, fmt.Sprintf(
					"channel %q group_trigger.auto_reply.min_message_chars must be in [0, 500]",
					name,
				))
			}
			if ar.ContextMessages < 0 || ar.ContextMessages > 30 {
				errs = append(errs, fmt.Sprintf(
					"channel %q group_trigger.auto_reply.context_messages must be in [1, 30]",
					name,
				))
			}
			if judgeModel := strings.TrimSpace(ar.JudgeModel); judgeModel != "" {
				found := false
				for _, m := range cfg.ModelList {
					if m != nil && (strings.EqualFold(strings.TrimSpace(m.ModelName), judgeModel) ||
						strings.EqualFold(strings.TrimSpace(m.Model), judgeModel)) {
						found = true
						break
					}
				}
				if !found {
					errs = append(errs, fmt.Sprintf(
						"channel %q group_trigger.auto_reply.judge_model %q does not match model_list",
						name, judgeModel,
					))
				}
			}
		}
	}

	switch strings.ToLower(strings.TrimSpace(cfg.Session.DmScope)) {
	case "", "per-channel-peer", "per-channel", "per-peer", "global":
	default:
		errs = append(errs, fmt.Sprintf(
			"session.dm_scope %q is not supported (want per-channel-peer, per-channel, per-peer or global)",
			cfg.Session.DmScope,
		))
	}

	switch strings.ToLower(strings.TrimSpace(cfg.Memory.SensitivityCapture)) {
	case "", "off", "explicit_only", "on":
	default:
		errs = append(errs, fmt.Sprintf(
			"memory.sensitivity_capture %q is not supported (want off, explicit_only or on)",
			cfg.Memory.SensitivityCapture,
		))
	}

	switch strings.ToLower(strings.TrimSpace(cfg.Memory.ActorBindingMode)) {
	case "", "off", "audit", "enforced":
	default:
		errs = append(errs, fmt.Sprintf(
			"memory.actor_binding_mode %q is not supported (want off, audit or enforced)",
			cfg.Memory.ActorBindingMode,
		))
	}

	switch strings.ToLower(strings.TrimSpace(cfg.Memory.ProcessingGrantsMode)) {
	case "", "off", "audit", "enforced":
	default:
		errs = append(errs, fmt.Sprintf(
			"memory.processing_grants_mode %q is not supported (want off, audit or enforced)",
			cfg.Memory.ProcessingGrantsMode,
		))
	}

	switch strings.ToLower(strings.TrimSpace(cfg.Evolution.Mode)) {
	case "", "observe", "draft", "apply":
	default:
		errs = append(errs, fmt.Sprintf(
			"evolution.mode %q is not supported (want observe, draft or apply)",
			cfg.Evolution.Mode,
		))
	}

	switch strings.ToLower(strings.TrimSpace(cfg.Evolution.ColdPathTrigger)) {
	case "", "after_turn", "scheduled", "manual", "none", "off":
	default:
		errs = append(errs, fmt.Sprintf(
			"evolution.cold_path_trigger %q is not supported (want after_turn, scheduled, manual, none or off)",
			cfg.Evolution.ColdPathTrigger,
		))
	}

	for i, rawTime := range cfg.Evolution.ColdPathTimes {
		trimmed := strings.TrimSpace(rawTime)
		if trimmed == "" {
			continue
		}
		if !isStrictHHMM(trimmed) {
			errs = append(errs, fmt.Sprintf(
				"evolution.cold_path_times[%d] %q must use HH:MM format (00:00-23:59)",
				i, rawTime,
			))
		}
	}

	// Max parallel turns: 0 and 1 both mean sequential processing.
	if cfg.Agents.Defaults.MaxParallelTurns < 0 || cfg.Agents.Defaults.MaxParallelTurns > 8 {
		errs = append(errs, fmt.Sprintf(
			"agents.defaults.max_parallel_turns %d is out of valid range (0-8)",
			cfg.Agents.Defaults.MaxParallelTurns,
		))
	}

	for name, bc := range cfg.Channels {
		streaming, ok := extractChannelStreamingConfig(bc)
		if !ok {
			continue
		}
		if streaming.ThrottleSeconds < 0 {
			errs = append(errs, fmt.Sprintf("channel %q streaming.throttle_seconds must be >= 0", name))
		}
		if streaming.MinGrowthChars < 0 {
			errs = append(errs, fmt.Sprintf("channel %q streaming.min_growth_chars must be >= 0", name))
		}
	}

	for name, bc := range cfg.Channels {
		if bc == nil || bc.Type != ChannelDingTalk {
			continue
		}
		var ding struct {
			ReplyFormat string `json:"reply_format"`
		}
		if err := json.Unmarshal(bc.Settings, &ding); err != nil {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(ding.ReplyFormat)) {
		case "", "card", "text":
		default:
			errs = append(errs, fmt.Sprintf(
				"channel %q reply_format %q is invalid (want card or text)",
				name,
				ding.ReplyFormat,
			))
		}
	}

	channelNames := make([]string, 0, len(cfg.Channels))
	for name := range cfg.Channels {
		channelNames = append(channelNames, name)
	}
	slices.Sort(channelNames)
	for _, name := range channelNames {
		bc := cfg.Channels[name]
		if bc == nil || !bc.Enabled {
			continue
		}
		decoded, err := bc.GetDecoded()
		if err != nil || decoded == nil {
			continue
		}
		switch bc.Type {
		case ChannelPico:
			if c, ok := decoded.(*PicoSettings); ok && c.Token.String() == "" {
				errs = append(errs, "channels.pico.token is required when pico channel is enabled")
			}
		case ChannelTelegram:
			if c, ok := decoded.(*TelegramSettings); ok {
				if c.Token.String() == "" {
					errs = append(errs, "channels.telegram.token is required when telegram channel is enabled")
				}
				if err := c.ValidateBotSettings(); err != nil {
					errs = append(errs, err.Error())
				}
			}
		case ChannelDiscord:
			if c, ok := decoded.(*DiscordSettings); ok && c.Token.String() == "" {
				errs = append(errs, "channels.discord.token is required when discord channel is enabled")
			}
		case ChannelWeCom:
			if c, ok := decoded.(*WeComSettings); ok {
				if c.BotID == "" {
					errs = append(errs, "channels.wecom.bot_id is required when wecom channel is enabled")
				}
				if c.Secret.String() == "" {
					errs = append(errs, "channels.wecom.secret is required when wecom channel is enabled")
				}
			}
		}
	}

	if cfg.Tools.Exec.Enabled {
		if cfg.Tools.Exec.EnableDenyPatterns {
			errs = append(
				errs,
				validateRegexPatterns("tools.exec.custom_deny_patterns", cfg.Tools.Exec.CustomDenyPatterns)...)
		}
		errs = append(
			errs,
			validateRegexPatterns("tools.exec.custom_allow_patterns", cfg.Tools.Exec.CustomAllowPatterns)...)
	}

	return errs
}

func validateRegexPatterns(field string, patterns []string) []string {
	var errs []string
	for index, pattern := range patterns {
		if _, err := regexp.Compile(pattern); err != nil {
			errs = append(errs, fmt.Sprintf("%s[%d] is not a valid regular expression: %v", field, index, err))
		}
	}
	return errs
}

func extractChannelStreamingConfig(bc *Channel) (StreamingConfig, bool) {
	if bc == nil {
		return StreamingConfig{}, false
	}

	decoded, err := bc.GetDecoded()
	if err != nil || decoded == nil {
		return StreamingConfig{}, false
	}

	value := reflect.ValueOf(decoded)
	if value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return StreamingConfig{}, false
		}
		value = value.Elem()
	}
	if value.Kind() != reflect.Struct {
		return StreamingConfig{}, false
	}

	field := value.FieldByName("Streaming")
	if !field.IsValid() || !field.CanInterface() {
		return StreamingConfig{}, false
	}
	streaming, ok := field.Interface().(StreamingConfig)
	return streaming, ok
}

var (
	strictHHMMRe          = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
	agentIDValidRe        = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	agentIDInvalidCharsRe = regexp.MustCompile(`[^a-z0-9_-]+`)
	agentIDLeadingDashRe  = regexp.MustCompile(`^-+`)
	agentIDTrailingDashRe = regexp.MustCompile(`-+$`)
)

func isStrictHHMM(value string) bool {
	return strictHHMMRe.MatchString(value)
}

// normalizeAgentID mirrors pkg/routing.NormalizeAgentID without introducing a
// package import cycle.
func normalizeAgentID(id string) string {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return "main"
	}
	lower := strings.ToLower(trimmed)
	if agentIDValidRe.MatchString(lower) {
		return lower
	}
	result := agentIDInvalidCharsRe.ReplaceAllString(lower, "-")
	result = agentIDLeadingDashRe.ReplaceAllString(result, "")
	result = agentIDTrailingDashRe.ReplaceAllString(result, "")
	if len(result) > 64 {
		result = result[:64]
	}
	if result == "" {
		return "main"
	}
	return result
}

func dispatchSelectorHasConstraint(s DispatchSelector) bool {
	return strings.TrimSpace(s.Channel) != "" ||
		strings.TrimSpace(s.Account) != "" ||
		strings.TrimSpace(s.Space) != "" ||
		strings.TrimSpace(s.Chat) != "" ||
		strings.TrimSpace(s.Topic) != "" ||
		strings.TrimSpace(s.Sender) != "" ||
		s.Mentioned != nil
}
