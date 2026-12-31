package agent

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/tools"
	toolshared "github.com/sipeed/picoclaw/pkg/tools/shared"
	"github.com/sipeed/picoclaw/pkg/utils"
)

// Ordinary progress must work even when no streaming provider is available.
type taskProgressChannel interface {
	BeginTaskProgress(ctx context.Context, started time.Time) bus.TurnProgress
}

func (p *Pipeline) beginTaskProgress(ctx context.Context, ts *turnState) bus.TurnProgress {
	in := ts.opts.Dispatch.InboundContext
	if p.al.channelManager == nil || in == nil || in.MessageID == "" || ts.turnID == "" ||
		(!ts.opts.SendResponse && !ts.opts.AllowInterimPicoPublish) ||
		channelTypeForTurn(p.Cfg, ts.channel) != config.ChannelFeishu {
		return nil
	}
	ch, _ := p.al.channelManager.GetChannel(ts.channel)
	if owner, ok := ch.(taskProgressChannel); ok {
		target := bus.WithStreamTarget(bus.WithStreamTurnID(ctx, ts.turnID), in)
		return owner.BeginTaskProgress(target, ts.startedAt)
	}
	return nil
}

func (p *Pipeline) isProgressCall(ts *turnState, name string, args map[string]any) bool {
	if name != "message" || args["purpose"] != "progress" ||
		channelTypeForTurn(p.Cfg, ts.channel) != config.ChannelFeishu {
		return false
	}
	media, _ := args["media"].([]any)
	return len(media) == 0 && strings.TrimSpace(stringArg(args, "reply_to_message_id")) == ""
}

func (p *Pipeline) publishToolStart(
	ctx context.Context,
	ts *turnState,
	exec *turnExecution,
	name string,
	args map[string]any,
) bool {
	if name == "message" && args["purpose"] == "inline" {
		return false
	}
	// Previewing the message arguments would send a separate copy of the
	// summary before the tool has even validated its recipient.
	return !p.isProgressCall(ts, name, args) && !p.streamToolStage(ctx, ts, exec, name, false, false) &&
		shouldPublishToolFeedback(p.Cfg, ts) && ts.channel != "pico"
}

func (p *Pipeline) withMessageProgress(ctx context.Context, ts *turnState, exec *turnExecution) context.Context {
	return toolshared.WithMessageProgress(ctx, func(call context.Context, channel, chatID, text string) (bool, error) {
		if err := call.Err(); err != nil {
			return false, err
		}
		if turnStateFromContext(call) != ts || ts.hardAbortRequested() || channel != ts.channel ||
			chatID != ts.chatID ||
			tools.ToolAgentID(call) != ts.agentID ||
			tools.ToolSessionKey(call) != ts.sessionKey {
			return false, errors.New("progress does not target the active turn")
		}
		text = GuardAssistantText(text, p.al.botLanguage())
		if p.Cfg.Tools.IsFilterSensitiveDataEnabled() {
			text = p.Cfg.FilterSensitiveData(text)
		}
		text = strings.TrimSpace(strings.ReplaceAll(text, channels.MessageSplitMarker, " "))
		if text == "" {
			return false, errors.New("empty public progress summary")
		}
		exec.progressRecorded = true
		if exec.turnStream == nil {
			// A later model round may acquire a display. Keep one bounded
			// summary without registering an outbound receipt or a final reply.
			exec.pendingProgress = utils.Truncate(text, 160)
			return false, nil
		}
		exec.turnStream.Stage(call, bus.StreamStage{Progress: text, Round: ts.currentIteration()})
		return true, nil
	})
}
