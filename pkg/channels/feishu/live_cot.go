//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/logger"
)

const feishuCotAPIPath = "/open-apis/im/v1/message_cot"

type feishuCotHandle struct {
	CotID     string
	MessageID string
}

func isLivePushMode(mode string) bool {
	return strings.EqualFold(strings.TrimSpace(mode), "live")
}

// cotCreateRejectedError distinguishes an explicit platform rejection from a
// transport or decoding failure, where the message may already exist.
type cotCreateRejectedError struct{ code int }

func (e *cotCreateRejectedError) Error() string {
	return fmt.Sprintf("feishu cot create api error (code=%d)", e.code)
}

func (c *FeishuChannel) createCot(ctx context.Context, chatID string) (*feishuCotHandle, error) {
	resp, err := c.client.Do(ctx, &larkcore.ApiReq{
		HttpMethod: http.MethodPost,
		ApiPath:    feishuCotAPIPath + "?receive_id_type=chat_id",
		Body: map[string]any{
			"receive_id": chatID, "cot_hidden": false,
			"enable_badge": false, "update_feed_rank": false,
		},
		SupportedAccessTokenTypes: []larkcore.AccessTokenType{larkcore.AccessTokenTypeTenant},
	})
	if err != nil {
		return nil, fmt.Errorf("feishu cot create: %w", err)
	}
	var result struct {
		Code *int `json:"code"`
		Data struct {
			CotID     string `json:"cot_id"`
			MessageID string `json:"message_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.RawBody, &result); err != nil {
		return nil, fmt.Errorf("feishu cot create parse: %w", err)
	}
	if result.Code == nil {
		return nil, fmt.Errorf("feishu cot create returned no code")
	}
	if *result.Code != 0 {
		c.invalidateTokenOnAuthError(*result.Code)
		return nil, &cotCreateRejectedError{code: *result.Code}
	}
	if result.Data.CotID == "" || result.Data.MessageID == "" {
		return nil, fmt.Errorf("feishu cot create returned no cot_id/message_id")
	}
	return &feishuCotHandle{CotID: result.Data.CotID, MessageID: result.Data.MessageID}, nil
}

func (c *FeishuChannel) writeCotEvents(ctx context.Context, handle *feishuCotHandle, events []map[string]any) error {
	resp, err := c.client.Do(ctx, &larkcore.ApiReq{
		HttpMethod: http.MethodPut,
		ApiPath:    feishuCotAPIPath,
		Body: map[string]any{
			"events":     events,
			"message_id": handle.MessageID,
			"cot_id":     handle.CotID,
		},
		SupportedAccessTokenTypes: []larkcore.AccessTokenType{larkcore.AccessTokenTypeTenant},
	})
	if err != nil {
		return fmt.Errorf("feishu cot write: %w", err)
	}
	var result struct {
		Code *int `json:"code"`
	}
	if err := json.Unmarshal(resp.RawBody, &result); err != nil {
		return fmt.Errorf("feishu cot write parse: %w", err)
	}
	if result.Code == nil {
		return fmt.Errorf("feishu cot write returned no code")
	}
	if *result.Code != 0 {
		c.invalidateTokenOnAuthError(*result.Code)
		return fmt.Errorf("feishu cot write api error (code=%d)", *result.Code)
	}
	return nil
}

// Native COT text is append-only. Keep provisional model text off the wire:
// a tool call can invalidate it, and the final guarded answer may differ.
type liveCotStreamer struct {
	channel       *FeishuChannel
	chatID        string
	mu            sync.Mutex
	handle        *feishuCotHandle
	lastTimestamp int64
	started       bool
	textOpen      bool
	visible       bool
	closed        bool
	finalized     bool
	result        error
}

func newLiveCotStreamer(c *FeishuChannel, chatID string) bus.TurnStreamer {
	return &liveCotStreamer{channel: c, chatID: chatID}
}

func (s *liveCotStreamer) event(kind string, content map[string]any) map[string]any {
	ts := time.Now().UnixMilli()
	if ts <= s.lastTimestamp {
		ts = s.lastTimestamp + 1
	}
	s.lastTimestamp = ts
	encoded, _ := json.Marshal(content)
	return map[string]any{"event_type": kind, "content": string(encoded), "timestamp": strconv.FormatInt(ts, 10)}
}

func (s *liveCotStreamer) write(ctx context.Context, kind string, content map[string]any) error {
	return s.channel.writeCotEvents(ctx, s.handle, []map[string]any{s.event(kind, content)})
}

func (s *liveCotStreamer) start(ctx context.Context) error {
	// Mark attempts before the request: a failed response can have taken effect.
	s.started = true
	return s.write(ctx, "RUN_STARTED", map[string]any{"threadId": s.chatID, "runId": s.handle.CotID})
}

// The Agent owns the candidate until Finalize. COT cannot replace text or
// retract tool stages, so never forward tentative updates to that API.
func (s *liveCotStreamer) Update(ctx context.Context, _ string) error { return ctx.Err() }

func (s *liveCotStreamer) Stage(context.Context, bus.StreamStage) {}

func (s *liveCotStreamer) Visible() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.visible
}

// closeLocked always attempts protocol termination, even after a failed write.
// Its caller supplies the turn's bounded cleanup context when available.
func (s *liveCotStreamer) closeLocked(ctx context.Context, reason string) error {
	if s.handle == nil {
		return nil
	}
	var closeErr error
	if !s.started {
		if err := s.start(ctx); err != nil {
			closeErr = err
		}
	}
	if s.textOpen {
		if err := s.write(
			ctx,
			"TEXT_MESSAGE_END",
			map[string]any{"messageId": "text-1"},
		); err != nil &&
			closeErr == nil {
			closeErr = err
		}
		s.textOpen = false
	}
	kind := "RUN_ERROR"
	payload := map[string]any{"message": reason, "code": "TURN_CLOSED"}
	if reason == "done" && closeErr == nil {
		kind = "RUN_FINISHED"
		payload = map[string]any{"threadId": s.chatID, "runId": s.handle.CotID, "status": "done"}
	}
	if err := s.write(ctx, kind, payload); err != nil {
		if closeErr == nil {
			closeErr = err
		}
	}
	if closeErr != nil {
		logger.WarnCF(
			"feishu",
			"Live COT close_unknown",
			map[string]any{"chat_id": s.chatID, "error": closeErr.Error()},
		)
	}
	return closeErr
}

func (s *liveCotStreamer) Finalize(ctx context.Context, content string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		if !s.finalized && s.result == nil {
			return fmt.Errorf("feishu cot turn already closed")
		}
		return s.result
	}
	s.closed = true
	s.finalized = true
	if strings.TrimSpace(content) == "" {
		return nil
	}
	handle, err := s.channel.createCot(ctx, s.chatID)
	if err != nil {
		if _, rejected := err.(*cotCreateRejectedError); rejected {
			s.result = fmt.Errorf("%w: %v", bus.ErrStreamFallback, err)
		} else {
			s.visible = true
			s.result = err
		}
		return s.result
	}
	s.handle = handle
	if err = s.start(ctx); err == nil {
		s.textOpen = true
		err = s.write(ctx, "TEXT_MESSAGE_START", map[string]any{"messageId": "text-1", "role": "assistant"})
	}
	if err == nil {
		// An unsuccessful write can still have delivered the answer.
		s.visible = true
		err = s.write(ctx, "TEXT_MESSAGE_CONTENT", map[string]any{"messageId": "text-1", "delta": content})
	}
	if err != nil {
		s.visible = true
		// Cleanup must not be suppressed by the failed request's context.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_ = s.closeLocked(cleanup, "failed")
		s.result = err
		return err
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	s.result = s.closeLocked(cleanup, "done")
	return s.result
}

func (s *liveCotStreamer) CloseTurn(ctx context.Context, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return s.result
	}
	s.closed = true
	s.result = s.closeLocked(ctx, reason)
	return s.result
}

func (s *liveCotStreamer) Cancel(ctx context.Context) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	// closeLocked records the platform receipt even when cancellation fails.
	_ = s.CloseTurn(cleanup, "stopped")
}

var _ bus.TurnStreamer = (*liveCotStreamer)(nil)
