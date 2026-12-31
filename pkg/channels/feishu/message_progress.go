//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/logger"
)

const (
	messageProgressDelay    = 30 * time.Second
	messageProgressInterval = 15 * time.Second
	messageProgressTimeout  = 5 * time.Second
)

// MessageScopedReactions keeps overlapping progress messages independent.
func (c *FeishuChannel) MessageScopedReactions() bool {
	return c.messagesProgressEnabled()
}

func (c *FeishuChannel) messagesProgressEnabled() bool {
	return c.config != nil && c.config.MessagesProgress && isMessagesOnlyPushMode(c.config.StepPushMode)
}

// BeginTaskProgress is independent of BeginStream. Passive fallback from live
// must not start another progress display.
func (c *FeishuChannel) BeginTaskProgress(ctx context.Context, started time.Time) bus.TurnProgress {
	if !c.messagesProgressEnabled() || !c.IsRunning() || ctx.Err() != nil {
		return nil
	}
	in := bus.StreamTarget(ctx)
	turnID := bus.StreamTurnID(ctx)
	if turnID == "" || in.ChatID == "" || in.MessageID == "" || in.ChatType == "" {
		return nil
	}
	opts := c.outboundSendOptions(bus.OutboundMessage{Context: in, ReplyToMessageID: in.ReplyToMessageID})
	if c.requiresThreadReply(in) && !opts.replyInThread {
		return nil
	}
	s := &messageProgress{
		channel: c, chatID: in.ChatID, turnID: turnID, inboundID: in.MessageID, opts: opts, started: started,
		stop: make(chan struct{}), done: make(chan struct{}),
	}
	var placeholder string
	if c.bc != nil && c.bc.Placeholder.Enabled {
		placeholder = c.bc.Placeholder.GetRandomText()
	}
	go s.run(ctx, placeholder)
	return s
}

// Only the worker writes the message ID until done closes. Finalization waits
// for any in-flight write so a late update can never replace the answer.
type messageProgress struct {
	channel                   *FeishuChannel
	chatID, turnID, inboundID string
	opts                      feishuSendOptions
	started                   time.Time
	stop, done                chan struct{}
	messageID                 string
	once                      sync.Once
	result                    error

	mu              sync.Mutex
	round, tools    int
	label, summary  string
	failureRejected bool
}

func (s *messageProgress) Stage(_ context.Context, stage bus.StreamStage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if stage.Progress != "" {
		s.summary = progressText(stage.Progress)
		return
	}
	s.round = max(s.round, stage.Round)
	if stage.Tool == "" {
		s.label = "正在整理回答"
		return
	}
	if !stage.Done {
		s.tools++
	}
	action := "处理任务"
	if stage.ShowTools {
		action = cardKitTool(stage.Tool)
	}
	switch {
	case stage.Failed:
		s.label = "未完成：" + action
	case stage.Done:
		s.label = "已" + action
	default:
		s.label = "正在" + action
	}
}

func (s *messageProgress) status() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	label := s.label
	if label == "" {
		label = "正在处理任务"
	}
	if s.summary != "" {
		label = s.summary + "\n\n" + label
	}
	return fmt.Sprintf("%s · %d 轮 · %d 次操作 · %d 秒", label, s.round, s.tools, int(time.Since(s.started).Seconds()))
}

func (s *messageProgress) run(ctx context.Context, placeholder string) {
	defer close(s.done)
	delay := time.Until(s.started.Add(messageProgressDelay))
	if placeholder != "" {
		if !s.refresh(ctx, placeholder) {
			return
		}
		delay = max(messageProgressInterval, time.Until(s.started.Add(messageProgressDelay)))
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stop:
			return
		case <-timer.C:
			if !s.refresh(ctx, s.status()) {
				return
			}
			timer.Reset(messageProgressInterval)
		}
	}
}

func (s *messageProgress) refresh(ctx context.Context, text string) bool {
	select {
	case <-s.stop:
		return false
	case <-ctx.Done():
		return false
	default:
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), messageProgressTimeout)
	defer cancel()
	var err error
	if s.messageID == "" {
		var card string
		card, err = buildMarkdownCard(text)
		if err == nil {
			s.messageID, err = s.channel.sendCardWithOptions(writeCtx, s.chatID, card, s.opts)
		}
	} else {
		err = s.channel.EditMessage(writeCtx, s.chatID, s.messageID, text)
	}
	if err != nil {
		logger.WarnCF("feishu", "Task progress unavailable", map[string]any{
			"turn_id": s.turnID, "message_id": s.messageID, "unknown": errors.Is(err, channels.ErrOutcomeUnknown),
		})
	}
	return err == nil
}

func (s *messageProgress) Visible() bool {
	select {
	case <-s.done:
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.messageID != "" && !s.failureRejected
	default:
		return false
	}
}

func (s *messageProgress) Finalize(ctx context.Context, content string) error {
	return s.finish(ctx, "done", cardBody(content, true))
}

func (s *messageProgress) CloseTurn(ctx context.Context, reason string) error {
	return s.finish(ctx, reason, "")
}

func (s *messageProgress) finish(ctx context.Context, reason, content string) error {
	s.once.Do(func() {
		close(s.stop)
		<-s.done
		defer s.channel.UndoMessageReaction(s.chatID, s.inboundID)
		if ctx.Err() != nil && reason == "done" {
			reason = "stopped"
			s.result = ctx.Err()
		}
		if s.messageID == "" {
			// Even a lost progress receipt cannot mean an answer was sent.
			if reason == "done" {
				s.result = bus.ErrStreamFallback
			}
			return
		}
		if reason == "done" && content != "" {
			writeCtx, cancel := context.WithTimeout(ctx, messageProgressTimeout)
			err := s.channel.EditMessage(writeCtx, s.chatID, s.messageID, content)
			cancel()
			if err == nil || errors.Is(err, channels.ErrOutcomeUnknown) {
				s.result = err
				return
			}
			s.result = errors.Join(bus.ErrStreamFallback, err)
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), messageProgressTimeout)
		defer cancel()
		var err error
		switch reason {
		case "stopped":
			err = s.channel.EditMessage(cleanup, s.chatID, s.messageID, "任务已停止")
		case "failed":
			err = s.channel.EditMessage(cleanup, s.chatID, s.messageID, "任务未完成")
		default:
			err = s.channel.DeleteMessage(cleanup, s.chatID, s.messageID)
		}
		if err != nil {
			if reason == "failed" && !errors.Is(err, channels.ErrOutcomeUnknown) {
				s.mu.Lock()
				s.failureRejected = true
				s.mu.Unlock()
			}
			logger.WarnCF("feishu", "Task progress cleanup failed", map[string]any{
				"turn_id": s.turnID, "message_id": s.messageID, "reason": reason,
			})
			s.result = errors.Join(s.result, err)
		}
	})
	return s.result
}
