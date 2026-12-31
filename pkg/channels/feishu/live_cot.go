//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/logger"
)

const (
	feishuCotAPIPath = "/open-apis/im/v1/message_cot"
	// A stop can race creation, the initial PUT, the terminal PUT and complete.
	// All four calls together must stay inside the turn's 10-second cleanup.
	cotRequestTimeout = 2 * time.Second
)

func isLivePushMode(mode string) bool {
	return strings.EqualFold(strings.TrimSpace(mode), "live")
}

type feishuCotHandle struct {
	CotID     string `json:"cot_id"`
	MessageID string `json:"message_id"`
}

type cotResponse struct {
	Code *int            `json:"code"`
	Msg  string          `json:"msg"`
	Data feishuCotHandle `json:"data"`
}

type cotRejectedError struct{ code int }

func (e *cotRejectedError) Error() string {
	return fmt.Sprintf("feishu cot rejected (code=%d)", e.code)
}

func (c *FeishuChannel) cotRequest(ctx context.Context, req *larkcore.ApiReq) (feishuCotHandle, error) {
	ctx, cancel := context.WithTimeout(ctx, cotRequestTimeout)
	defer cancel()
	req.SupportedAccessTokenTypes = []larkcore.AccessTokenType{larkcore.AccessTokenTypeTenant}
	resp, err := c.client.Do(ctx, req)
	if err != nil || resp == nil {
		return feishuCotHandle{}, feishuTransportError("cot request", err)
	}
	code, known := feishuAPIReceipt(resp)
	if !known {
		return feishuCotHandle{}, &cardKitDeliveryError{operation: "cot response", unknown: true}
	}
	var result cotResponse
	if json.Unmarshal(resp.RawBody, &result) != nil {
		return feishuCotHandle{}, &cardKitDeliveryError{operation: "cot response", unknown: true}
	}
	if code != 0 {
		// The client's native stop button may have closed this exact run first.
		if resp.StatusCode >= 200 && resp.StatusCode < 300 &&
			strings.HasPrefix(req.ApiPath, feishuCotAPIPath+"/complete/") && code == 10001 &&
			strings.HasSuffix(result.Msg, "ext=CompleteCOT: already in terminal status") {
			return feishuCotHandle{}, nil
		}
		c.invalidateTokenOnAuthError(code)
		return feishuCotHandle{}, &cotRejectedError{code: code}
	}
	return result.Data, nil
}

// COT is an append-only progress surface. Only locally generated stages may
// enter it. The ordinary outbound path owns the independent guarded answer.
type liveCotStreamer struct {
	channel *FeishuChannel
	chatID  string

	mu                               sync.Mutex
	started, closed, discardFallback bool
	snapshot                         cardKitSnapshot
	pendingProgress, pendingTool     string
	pendingRound                     string
	wake, stop, done                 chan struct{}
	fallback                         bus.TurnStreamer
	finishOnce                       sync.Once
	result                           error

	// Only the progress worker writes these fields. finish waits for it before
	// sending terminal events, even if a tool or a new request took over.
	handle                            feishuCotHandle
	lastTimestamp                     int64
	broken                            bool
	lastProgress, lastTool, lastRound string
}

func newLiveCotStreamer(c *FeishuChannel, chatID string) *liveCotStreamer {
	return &liveCotStreamer{
		channel: c, chatID: chatID, wake: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{}),
	}
}

func (s *liveCotStreamer) event(kind string, content map[string]any) map[string]any {
	s.lastTimestamp = max(time.Now().UnixMilli(), s.lastTimestamp+1)
	encoded, _ := json.Marshal(content)
	return map[string]any{
		"event_type": kind,
		"content":    string(encoded),
		"timestamp":  strconv.FormatInt(s.lastTimestamp, 10),
	}
}

func (s *liveCotStreamer) write(ctx context.Context, events ...map[string]any) error {
	_, err := s.channel.cotRequest(ctx, &larkcore.ApiReq{
		HttpMethod: http.MethodPut, ApiPath: feishuCotAPIPath,
		Body: map[string]any{"events": events, "message_id": s.handle.MessageID, "cot_id": s.handle.CotID},
	})
	return err
}

func (s *liveCotStreamer) Stage(ctx context.Context, stage bus.StreamStage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if s.fallback != nil {
		s.fallback.Stage(ctx, stage)
		return
	}
	if !s.started {
		s.started = true
		go s.run(context.WithoutCancel(ctx))
	}
	p := &s.snapshot
	p.rounds = max(stage.Round, p.rounds)
	changed := false
	if stage.Progress != "" {
		if summary := progressText(stage.Progress); summary != p.progress {
			p.progress = summary
			if summary != "" {
				s.pendingProgress = "进度：" + summary
			} else {
				s.pendingProgress = ""
			}
			changed = true
		}
	}
	if stage.Tool != "" {
		p.recordStep(stage)
		if n := len(p.steps); n > 0 {
			step := p.steps[n-1]
			status := "正在"
			if step.failed {
				status = "未完成："
			} else if step.done {
				status = "已"
			}
			text := status + step.label
			if step.count > 1 {
				text += fmt.Sprintf(" × %d", step.count)
			}
			if text != s.pendingTool {
				s.pendingTool = text
				changed = true
			}
		}
	} else if stage.Progress == "" && !stage.Done && stage.Round > 1 {
		text := fmt.Sprintf("第 %d 轮，正在整理回答…", stage.Round)
		if text != s.pendingRound {
			s.pendingRound = text
			changed = true
		}
	}
	if !changed {
		return
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *liveCotStreamer) Update(ctx context.Context, content string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	if s.fallback != nil {
		return s.fallback.Update(ctx, content)
	}
	if !s.started && strings.TrimSpace(content) != "" {
		s.started = true
		go s.run(context.WithoutCancel(ctx))
	}
	return nil
}

func (s *liveCotStreamer) Visible() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Progress alone never counts as an answer or blocks provider fallback.
	return s.fallback != nil && s.fallback.Visible()
}

func (s *liveCotStreamer) TryDiscardRound() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && (s.fallback == nil || s.fallback.TryDiscardRound())
}

func (s *liveCotStreamer) progress(text string) map[string]any {
	return s.event("REASONING_MESSAGE_CONTENT", map[string]any{"messageId": s.handle.CotID, "delta": text})
}

func (s *liveCotStreamer) run(ctx context.Context) {
	defer close(s.done)
	handle, err := s.channel.cotRequest(ctx, &larkcore.ApiReq{
		HttpMethod:  http.MethodPost,
		ApiPath:     feishuCotAPIPath,
		QueryParams: larkcore.QueryParams{"receive_id_type": {"chat_id"}},
		Body: map[string]any{
			"receive_id":       s.chatID,
			"cot_hidden":       false,
			"enable_badge":     false,
			"update_feed_rank": false,
		},
	})
	if err != nil || handle.CotID == "" || handle.MessageID == "" {
		var rejection *cotRejectedError
		if (errors.As(err, &rejection) || errors.Is(err, channels.ErrTemporary)) &&
			!isMessagesOnlyPushMode(s.channel.config.LiveFallback) {
			s.mu.Lock()
			if !s.discardFallback {
				fallback := newCardKitStream(s.channel, s.chatID, feishuSendOptions{}).(*cardKitStream)
				fallback.mu.Lock()
				fallback.suppressEmptyClose = true
				fallback.snapshot = s.snapshot
				if fallback.snapshot.tools > 0 || fallback.snapshot.progress != "" {
					fallback.stageVersion++
					fallback.queueLocked(ctx)
				}
				fallback.mu.Unlock()
				s.fallback = fallback
			}
			s.mu.Unlock()
		}
		logger.WarnCF("feishu", "Native progress unavailable", map[string]any{"rejected": rejection != nil})
		return
	}
	s.handle = handle
	err = s.write(ctx,
		s.event("RUN_STARTED", map[string]any{"threadId": s.chatID, "runId": handle.CotID}),
		s.event("REASONING_START", map[string]any{"messageId": handle.CotID}),
		s.event("REASONING_MESSAGE_START", map[string]any{"messageId": handle.CotID, "role": "reasoning"}),
		s.progress("正在处理请求…"),
	)
	lastWrite := time.Now()
	for err == nil {
		select {
		case <-s.stop:
			return
		case <-s.wake:
		}
		if delay := time.Until(lastWrite.Add(2 * time.Second)); delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-s.stop:
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		events := s.pendingEventsLocked()
		s.mu.Unlock()
		if len(events) > 0 {
			err = s.write(ctx, events...)
			if err == nil {
				lastWrite = time.Now()
			}
		}
	}
	s.broken = true
	logger.WarnCF(
		"feishu",
		"Native progress write failed",
		map[string]any{"cot_id": handle.CotID, "error": err.Error()},
	)
	// A failed progress write must not leave Working up for the rest of a long turn.
	s.result = s.closeProgress(ctx, "failed")
}

// pendingEventsLocked drains each independently coalesced progress category.
func (s *liveCotStreamer) pendingEventsLocked() []map[string]any {
	var events []map[string]any
	for _, entry := range []struct{ pending, last *string }{
		{&s.pendingRound, &s.lastRound},
		{&s.pendingTool, &s.lastTool},
		{&s.pendingProgress, &s.lastProgress},
	} {
		if *entry.pending != "" && *entry.pending != *entry.last {
			events = append(events, s.progress("\n"+*entry.pending))
			*entry.last = *entry.pending
		}
		*entry.pending = ""
	}
	return events
}

func (s *liveCotStreamer) closeProgress(ctx context.Context, reason string) error {
	id := s.handle.CotID
	terminal := map[string]any{"threadId": s.chatID, "runId": id, "status": "done"}
	kind, completion := "RUN_FINISHED", "done"
	switch reason {
	case "done", "handled":
	case "stopped":
		terminal["status"] = "interrupted"
		completion = "error"
	default:
		kind, completion = "RUN_ERROR", "error"
		terminal = map[string]any{"message": "任务中断", "code": "TURN_FAILED"}
	}
	var events []map[string]any
	s.mu.Lock()
	if completion == "done" {
		events = s.pendingEventsLocked()
	}
	s.mu.Unlock()
	events = append(events,
		s.event("REASONING_MESSAGE_END", map[string]any{"messageId": id}),
		s.event("REASONING_END", map[string]any{"messageId": id}),
		s.event(kind, terminal),
	)
	err := s.write(ctx, events...)
	if err == nil && completion == "done" {
		return nil
	}
	_, completeErr := s.channel.cotRequest(ctx, &larkcore.ApiReq{
		HttpMethod: http.MethodPost, ApiPath: feishuCotAPIPath + "/complete/" + url.PathEscape(id),
		QueryParams: larkcore.QueryParams{"message_id": {s.handle.MessageID}, "reason": {completion}},
	})
	if completeErr != nil {
		logger.WarnCF(
			"feishu",
			"Live COT close_unknown",
			map[string]any{"cot_id": id, "message_id": s.handle.MessageID, "error": completeErr.Error()},
		)
		return errors.Join(err, completeErr)
	}
	return nil
}

func (s *liveCotStreamer) finish(ctx context.Context, reason, content string) error {
	s.finishOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.discardFallback = reason != "done"
		started := s.started
		close(s.stop)
		s.mu.Unlock()
		if started {
			<-s.done
		}
		finishing := reason == "done"
		if finishing && ctx.Err() != nil {
			reason = "stopped"
		}
		if s.fallback != nil && reason == "done" {
			s.result = s.fallback.Finalize(ctx, content)
			return
		}
		cleanup := ctx
		if finishing {
			var cancel context.CancelFunc
			cleanup, cancel = context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
		}
		if s.fallback != nil {
			s.result = s.fallback.CloseTurn(cleanup, reason)
		} else if s.handle.CotID != "" && !s.broken {
			s.result = s.closeProgress(cleanup, reason)
		}
		if finishing && ctx.Err() != nil {
			s.result = errors.Join(s.result, ctx.Err())
		} else if reason == "done" {
			// No answer was submitted to COT, even if the progress receipt was
			// lost. Let the Agent publish exactly one ordinary Feishu reply.
			s.result = bus.ErrStreamFallback
		}
	})
	return s.result
}

func (s *liveCotStreamer) Finalize(ctx context.Context, content string) error {
	return s.finish(ctx, "done", content)
}

func (s *liveCotStreamer) CloseTurn(ctx context.Context, reason string) error {
	return s.finish(ctx, reason, "")
}

func (s *liveCotStreamer) Cancel(ctx context.Context) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	// The platform receipt is logged by closeProgress or the fallback card.
	_ = s.CloseTurn(cleanup, "stopped")
}
