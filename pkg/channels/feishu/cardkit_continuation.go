//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sipeed/picoclaw/pkg/logger"
)

const (
	cardKitContinuationInterval = time.Second
	cardKitContinuationRetries  = 3
)

// sendContinuations is called only after the first card part is confirmed.
func (s *cardKitStream) sendContinuations(ctx context.Context, parts []string) error {
	return s.sendContinuationsPaced(ctx, parts, cardKitContinuationInterval)
}

func (s *cardKitStream) sendContinuationsPaced(ctx context.Context, parts []string, interval time.Duration) error {
	return s.sendPaced(ctx, len(parts), interval, func(i int) (string, error) {
		return s.c.sendTextWithOptions(ctx, s.chat, parts[i], s.opts)
	})
}

func (s *cardKitStream) sendPaced(
	ctx context.Context,
	count int,
	interval time.Duration,
	send func(int) (string, error),
) error {
	var lastAttempt time.Time
	for i := range count {
		var receipt string
		var sendErr error
		for attempt := 0; ; attempt++ {
			if !lastAttempt.IsZero() {
				delay := time.Until(lastAttempt.Add(interval))
				if attempt > 0 {
					backoff := interval << (attempt - 1)
					if backoff > delay {
						delay = backoff
					}
				}
				if err := waitCardKitContinuation(ctx, delay); err != nil {
					sendErr = err
					break
				}
			}
			if err := ctx.Err(); err != nil {
				sendErr = err
				break
			}
			lastAttempt = time.Now()
			receipt, sendErr = send(i)
			if sendErr == nil {
				break
			}
			if ctx.Err() != nil {
				sendErr = errors.Join(sendErr, ctx.Err())
				break
			}
			var rejection *cardKitDeliveryError
			if !errors.As(sendErr, &rejection) || rejection.unknown || rejection.code != 230020 ||
				attempt >= cardKitContinuationRetries {
				break
			}
		}
		if sendErr != nil {
			return fmt.Errorf("continuation %d of %d after %d confirmed parts: %w", i+1, count, i+1, sendErr)
		}
		logger.DebugCF(
			"feishu",
			"CardKit continuation sent",
			map[string]any{"card_id": s.cardID, "part": i + 2, "message_id": receipt},
		)
	}
	return nil
}

func waitCardKitContinuation(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}
