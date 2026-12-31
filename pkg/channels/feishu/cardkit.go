//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"errors"
	"fmt"
	"html"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/logger"
)

const (
	cardKitBudget       = 24 * 1024
	cardKitAnswerID     = "answer"
	cardKitWriteTimeout = 10 * time.Second
)

type cardKitDeliveryError struct {
	operation string
	code      int
	unknown   bool
}

func (e *cardKitDeliveryError) Error() string {
	return fmt.Sprintf("feishu %s failed (code=%d, unknown=%t)", e.operation, e.code, e.unknown)
}

func (e *cardKitDeliveryError) Unwrap() error {
	if e.unknown {
		return channels.ErrOutcomeUnknown
	}
	return channels.ErrTemporary
}

type cardKitStep struct {
	label        string
	count        int
	done, failed bool
}

type cardKitSnapshot struct {
	text                 string
	inline               []cardKitInlinePart
	continuation         bool
	progress             string
	steps                []cardKitStep
	rounds, tools, older int
	final                bool
	reason               string
	elapsed              time.Duration
}

type cardKitStream struct {
	c                  *FeishuChannel
	chat               string
	opts               feishuSendOptions
	started            time.Time
	throttle           time.Duration
	minGrowth          int
	suppressEmptyClose bool

	// Producers only replace the pending snapshot. No lock is held during I/O.
	mu                                           sync.Mutex
	snapshot                                     cardKitSnapshot
	generation, stageVersion                     uint64
	pending, finished, writing, visible, unknown bool
	confirmedText                                string
	writeContext                                 context.Context
	signal, stop, workerDone, done               chan struct{}
	result                                       error

	// Owned by run until workerDone closes, then exclusively by finish.
	cardID, messageID string
	sequence          int
	createErr         error
	reopened          bool
	sentStage         uint64
	lastAt            time.Time
	lastLength        int
}

func newCardKitStream(c *FeishuChannel, chatID string, opts feishuSendOptions) bus.TurnStreamer {
	cfg := c.config.Streaming
	if cfg.ThrottleSeconds <= 0 {
		cfg.ThrottleSeconds = defaultStreamThrottleSeconds
	}
	if cfg.MinGrowthChars <= 0 {
		cfg.MinGrowthChars = defaultStreamMinGrowthChars
	}
	s := &cardKitStream{
		c:         c,
		chat:      chatID,
		opts:      opts,
		started:   time.Now(),
		throttle:  time.Duration(cfg.ThrottleSeconds) * time.Second,
		minGrowth: cfg.MinGrowthChars,
		signal: make(
			chan struct{},
			1,
		),
		stop:       make(chan struct{}),
		workerDone: make(chan struct{}),
		done:       make(chan struct{}),
	}
	go s.run()
	return s
}

func (s *cardKitStream) queueLocked(ctx context.Context) {
	if s.writeContext == nil {
		s.writeContext = context.WithoutCancel(ctx)
	}
	s.pending = true
	select {
	case s.signal <- struct{}{}:
	default:
	}
}

func (s *cardKitStream) Update(ctx context.Context, content string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.finished && content != "" && content != s.snapshot.text {
		s.snapshot.text = content
		s.queueLocked(ctx)
	}
	return nil
}

// progressText keeps a public progress summary short, single-line and inert in Markdown.
func progressText(text string) string {
	const maxRunes = 80
	var clean strings.Builder
	count := 0
	space := false
	for _, r := range text {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			space = clean.Len() > 0
			continue
		}
		if count == maxRunes {
			clean.WriteRune('…')
			break
		}
		if space {
			clean.WriteByte(' ')
			space = false
		}
		clean.WriteRune(r)
		count++
	}
	var escaped strings.Builder
	for _, r := range html.EscapeString(clean.String()) {
		if strings.ContainsRune(`\`+"`*_{}[]()#+-.!|~>", r) {
			escaped.WriteByte('\\')
		}
		escaped.WriteRune(r)
	}
	return escaped.String()
}

func cardKitTool(name string) string {
	switch strings.ToLower(name) {
	case "web_search", "knowledge_search", "web_fetch", "find_files", "search_files", "grep":
		return "检索资料"
	case "read_file", "list_dir", "read_office":
		return "读取资料"
	case "write_file", "edit_file", "append_file":
		return "更新内容"
	case "exec", "run_program":
		return "执行操作"
	default:
		return "处理任务"
	}
}

func (s *cardKitStream) Stage(ctx context.Context, stage bus.StreamStage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finished {
		return
	}
	p := &s.snapshot
	if stage.Progress != "" {
		progress := progressText(stage.Progress)
		if progress != p.progress {
			p.progress = progress
			s.stageVersion++
			s.queueLocked(ctx)
		}
		return
	}
	p.rounds = max(stage.Round, p.rounds)
	if stage.Tool == "" {
		if !stage.Done {
			return
		}
		s.resetRoundLocked()
		if s.writeContext == nil {
			return
		}
	} else {
		p.recordStep(stage)
	}
	s.stageVersion++
	s.queueLocked(ctx)
}

func (p *cardKitSnapshot) recordStep(stage bus.StreamStage) {
	n := len(p.steps)
	if stage.Done {
		if n > 0 {
			p.steps[n-1].done = true
			p.steps[n-1].failed = p.steps[n-1].failed || stage.Failed
		}
		return
	}
	p.tools++
	label := "处理任务"
	if stage.ShowTools {
		label = cardKitTool(stage.Tool)
	}
	if n > 0 && p.steps[n-1].label == label {
		p.steps[n-1].count++
		p.steps[n-1].done = false
		return
	}
	if n == 20 {
		p.older += p.steps[0].count
		p.steps = p.steps[1:]
	}
	p.steps = append(p.steps, cardKitStep{label: label, count: 1})
}

func (s *cardKitStream) resetRoundLocked() {
	s.snapshot.text, s.confirmedText = "", ""
	s.writing, s.visible, s.unknown = false, false, false
	s.generation++
}

func (s *cardKitStream) Visible() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.visible || s.unknown || s.writing
}

func (s *cardKitStream) TryDiscardRound() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finished || s.visible || s.unknown || s.writing {
		return false
	}
	// flush takes the same lock before it claims a write. A queued signal or
	// in-flight creation can now only pick up the replacement's output.
	s.resetRoundLocked()
	s.pending = s.snapshot.progress != "" || s.snapshot.tools > 0
	if s.pending {
		select {
		case s.signal <- struct{}{}:
		default:
		}
	}
	return true
}

func (s *cardKitStream) run() {
	defer close(s.workerDone)
	for {
		select {
		case <-s.stop:
			return
		case <-s.signal:
		}
		s.mu.Lock()
		if !s.pending || s.finished {
			s.mu.Unlock()
			continue
		}
		text, base := s.snapshot.text, s.writeContext
		s.mu.Unlock()
		if delay := time.Until(
			s.lastAt.Add(s.throttle),
		); delay > 0 &&
			utf8.RuneCountInString(text)-s.lastLength < s.minGrowth {
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-s.stop:
				timer.Stop()
				return
			}
		}
		ctx, cancel := context.WithTimeout(base, cardKitWriteTimeout)
		err := s.flush(ctx)
		cancel()
		if err != nil {
			logger.WarnCF("feishu", "CardKit incremental updates stopped", s.logFields(err))
			return
		}
	}
}

func (s *cardKitStream) logFields(err error) map[string]any {
	return map[string]any{"card_id": s.cardID, "message_id": s.messageID, "sequence": s.sequence, "error": err.Error()}
}

func (s *cardKitStream) flush(ctx context.Context) error {
	s.mu.Lock()
	skip := s.finished || !s.pending
	s.mu.Unlock()
	if skip {
		return nil
	}
	if err := s.ensure(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	if s.finished || !s.pending {
		s.mu.Unlock()
		return nil
	}
	p := s.snapshot
	version, generation := s.stageVersion, s.generation
	full := version != s.sentStage
	if full || len(p.text) >= cardKitBudget/6 {
		p.steps = append([]cardKitStep(nil), p.steps...)
		p.elapsed = time.Since(s.started)
	}
	s.pending = false
	s.writing = p.text != ""
	s.mu.Unlock()

	var data string
	if full || len(p.text) >= cardKitBudget/6 {
		data = encodeCardKit(p, false)
		if len(data) > cardKitBudget {
			p.text = cardKitTrim(p, "")
			data = encodeCardKit(p, true)
			full = true
		}
	}
	write := func() error {
		if full {
			return s.updateCard(ctx, data)
		}
		return s.content(ctx, p.text)
	}
	err := write()
	var apiErr *cardKitDeliveryError
	if errors.As(err, &apiErr) && apiErr.code == 200850 && !s.reopened {
		s.reopened = true
		// The answer was explicitly rejected. Reopening only changes the
		// streaming switch, so even a lost settings receipt cannot expose text.
		s.mu.Lock()
		s.writing = false
		s.mu.Unlock()
		if reopenErr := s.settings(ctx, true); reopenErr != nil {
			return reopenErr
		}
		s.mu.Lock()
		if s.finished || generation != s.generation {
			s.mu.Unlock()
			return nil
		}
		s.writing = p.text != ""
		s.mu.Unlock()
		err = write()
	}
	s.mu.Lock()
	s.writing = false
	if err == nil {
		if generation == s.generation {
			s.confirmedText = p.text
			s.visible = p.text != ""
		}
		s.sentStage, s.lastAt, s.lastLength = version, time.Now(), utf8.RuneCountInString(p.text)
	} else if generation == s.generation && p.text != "" && errors.Is(err, channels.ErrOutcomeUnknown) {
		s.unknown = true
	}
	s.mu.Unlock()
	return err
}

func (s *cardKitStream) Finalize(ctx context.Context, content string) error {
	return s.finish(ctx, content, "", nil)
}

func (s *cardKitStream) SupportsInlineImages() bool {
	return s.c != nil && s.c.config != nil && s.c.config.InlineImages
}

func (s *cardKitStream) FinalizeInline(ctx context.Context, parts []bus.InlinePart) error {
	if !s.SupportsInlineImages() {
		return fmt.Errorf("feishu: inline images unavailable")
	}
	return s.finish(ctx, "", "", parts)
}

func (s *cardKitStream) CloseTurn(ctx context.Context, reason string) error {
	return s.finish(ctx, "", reason, nil)
}

func (s *cardKitStream) Cancel(ctx context.Context) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), cardKitWriteTimeout)
	defer cancel()
	if err := s.CloseTurn(cleanup, "stopped"); err != nil {
		logger.WarnCF("feishu", "CardKit cancellation failed", map[string]any{"error": err.Error()})
	}
}

func (s *cardKitStream) finish(ctx context.Context, content, reason string, parts []bus.InlinePart) error {
	s.mu.Lock()
	if s.finished {
		s.mu.Unlock()
		select {
		case <-s.done:
			return s.result
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s.finished = true
	close(s.stop)
	s.mu.Unlock()
	defer close(s.done)
	<-s.workerDone
	var inline []cardKitInlinePart
	if len(parts) > 0 && ctx.Err() == nil {
		inline = s.prepareInline(ctx, parts)
	}
	if len(parts) > 0 && ctx.Err() != nil {
		s.result = ctx.Err()
		if s.cardID != "" {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), cardKitWriteTimeout)
			s.result = errors.Join(s.result, s.settings(cleanup, false))
			cancel()
		}
	} else {
		s.result = s.finishCard(ctx, content, reason, inline)
	}
	if s.result != nil {
		logger.WarnCF("feishu", "CardKit final delivery incomplete", s.logFields(s.result))
	}
	s.snapshot = cardKitSnapshot{}
	s.writeContext = nil
	s.confirmedText = ""
	return s.result
}

// Only replace a progress label. Never overwrite an answer with an uncertain
// receipt or let failed cleanup prevent the first delivery of the answer.
func (s *cardKitStream) closePlaceholder(ctx context.Context, reason string) error {
	// CloseTurn already supplies a bounded cleanup context for aborts.
	if reason == "" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), cardKitWriteTimeout)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	label := "请查看后续回复。"
	switch reason {
	case "handled":
		label = "已完成。"
	case "stopped":
		label = "已停止。"
	case "failed":
		label = "回答中断，请重试。"
	}
	updateErr := s.content(ctx, label)
	return errors.Join(updateErr, s.settings(ctx, false))
}

func (s *cardKitStream) finishCard(ctx context.Context, content, reason string, inline []cardKitInlinePart) error {
	if s.messageID == "" && s.createErr == nil &&
		(reason == "handled" || (s.suppressEmptyClose && reason != "" && s.snapshot.tools == 0 && s.snapshot.progress == "" && s.snapshot.text == "")) {
		return nil
	}
	if err := s.ensure(ctx); err != nil {
		if s.cardID != "" && errors.Is(err, channels.ErrOutcomeUnknown) {
			err = errors.Join(err, s.closePlaceholder(ctx, reason))
		}
		if reason == "" {
			return fmt.Errorf("%w: %w", bus.ErrStreamFallback, err)
		}
		return err
	}
	if reason != "" && s.unknown {
		return errors.Join(
			&cardKitDeliveryError{operation: "interrupted update", unknown: true},
			s.settings(ctx, false),
		)
	}
	p := s.snapshot
	p.final, p.reason, p.elapsed = true, reason, time.Since(s.started)
	p.text = content
	if reason != "" && reason != "handled" {
		p.text = s.confirmedText
	}
	var first cardKitSnapshot
	var rest []string
	var continuations []cardKitSnapshot
	if len(inline) > 0 {
		p.inline = inline
		cards := cardKitFitInline(p)
		first, continuations = cards[0], cards[1:]
	} else {
		first, rest = cardKitFit(p)
	}
	err := s.updateCard(ctx, encodeCardKit(first, false))
	if err != nil && !errors.Is(err, channels.ErrOutcomeUnknown) && ctx.Err() == nil {
		// A simpler replacement can recover from a rejected layout. Never
		// retry a timed-out final update whose delivery is unknown.
		err = s.updateCard(ctx, encodeCardKit(first, true))
	}
	s.mu.Lock()
	if err == nil {
		s.visible, s.unknown = len(first.inline) > 0 || first.text != "" || reason == "failed" ||
			reason == "stopped", false
	} else if errors.Is(err, channels.ErrOutcomeUnknown) {
		s.unknown = true
	}
	onlyPlaceholder := !s.visible && !s.unknown
	s.mu.Unlock()
	if err != nil && onlyPlaceholder {
		err = errors.Join(err, s.closePlaceholder(ctx, reason))
		if reason == "" {
			return fmt.Errorf("%w: %w", bus.ErrStreamFallback, err)
		}
		return err
	}
	closeCtx := ctx
	if reason == "" {
		var cancel context.CancelFunc
		closeCtx, cancel = context.WithTimeout(context.WithoutCancel(ctx), cardKitWriteTimeout)
		defer cancel()
	}
	closeErr := s.settings(closeCtx, false)
	if err != nil {
		return errors.Join(err, closeErr)
	}
	// Closing the animation and delivering the answer are separate receipts.
	// A failed close must not replay the first part or discard remaining text.
	if closeErr != nil {
		logger.WarnCF("feishu", "CardKit close_unknown", s.logFields(closeErr))
	}
	if len(continuations) > 0 {
		return s.sendInlineContinuations(ctx, continuations)
	}
	return s.sendContinuations(ctx, rest)
}
