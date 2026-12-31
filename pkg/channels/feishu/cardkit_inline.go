//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/logger"
)

type cardKitInlinePart struct {
	text, key, caption string
}

// Upload each resource once, outside the card writer. Data belongs to the
// current turn and is only read here.
func (s *cardKitStream) prepareInline(ctx context.Context, parts []bus.InlinePart) []cardKitInlinePart {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	type upload struct{ key string }
	results := make(map[string]*upload)
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, part := range parts {
		if part.ID == "" {
			continue
		}
		if _, ok := results[part.ID]; ok {
			continue
		}
		result := &upload{}
		results[part.ID] = result
		if len(part.Data) == 0 {
			continue
		}
		kind := http.DetectContentType(part.Data)
		if kind != "image/png" && kind != "image/jpeg" {
			continue
		}
		wg.Add(1)
		go func(data []byte) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			key, err := s.c.uploadImage(ctx, bytes.NewReader(data))
			if err == nil && len(key) <= 1024 {
				result.key = key
			}
		}(part.Data)
	}
	wg.Wait()
	missing := 0
	out := make([]cardKitInlinePart, 0, len(parts))
	for _, part := range parts {
		if part.ID == "" {
			if strings.TrimSpace(part.Markdown) != "" {
				out = append(out, cardKitInlinePart{text: part.Markdown})
			}
			continue
		}
		result := results[part.ID]
		if result.key == "" {
			missing++
			label := "Image not displayed"
			if isChineseLanguage(s.c.BotLanguage()) {
				label = "图片未展示"
			}
			caption := part.Caption
			if caption != "" {
				caption += " "
			}
			out = append(out, cardKitInlinePart{text: caption + "（" + label + "）"})
		} else {
			caption := part.Caption
			if len(caption) > 1024 {
				caption = cardKitPrefix(caption, 1024)
			}
			out = append(out, cardKitInlinePart{key: result.key, caption: caption})
		}
	}
	logger.DebugCF(
		"feishu",
		"CardKit inline images prepared",
		map[string]any{"missing": missing, "resources": len(results)},
	)
	return out
}

// Fit whole images and UTF-8 text against the serialized card budget.
func cardKitFitInline(p cardKitSnapshot) []cardKitSnapshot {
	remaining := append([]cardKitInlinePart(nil), p.inline...)
	p.inline = nil
	var cards []cardKitSnapshot
	for len(remaining) > 0 {
		part := remaining[0]
		candidate := p
		candidate.inline = append(p.inline, part)
		if len(p.inline) >= 50 {
			cards = append(cards, p)
			p = cardKitSnapshot{final: true, continuation: true}
			continue
		}
		if len(part.text) <= cardKitBudget && len(encodeCardKit(candidate, false)) <= cardKitBudget &&
			len(encodeCardKit(candidate, true)) <= cardKitBudget {
			p = candidate
			remaining = remaining[1:]
			continue
		}
		if part.key == "" && part.text != "" {
			lo, hi := 0, min(len(part.text), cardKitBudget)
			for lo < hi {
				mid := (lo + hi + 1) / 2
				for mid < len(part.text) && !utf8.RuneStart(part.text[mid]) {
					mid++
				}
				candidate.inline[len(candidate.inline)-1].text = part.text[:mid]
				if len(encodeCardKit(candidate, false)) <= cardKitBudget &&
					len(encodeCardKit(candidate, true)) <= cardKitBudget {
					lo = mid
				} else {
					_, size := utf8.DecodeLastRuneInString(part.text[:mid])
					hi = mid - size
				}
			}
			prefix := cardKitPrefix(part.text, lo)
			if prefix != "" {
				candidate.inline[len(candidate.inline)-1].text = prefix
				p = candidate
				remaining[0].text = part.text[len(prefix):]
			}
		}
		if len(p.inline) == 0 {
			// A process panel can consume the available space; drop it before
			// splitting the answer, as in the plain text path.
			p.steps, p.older, p.tools, p.progress = nil, 0, 0, ""
			continue
		}
		cards = append(cards, p)
		p = cardKitSnapshot{final: true, continuation: true}
	}
	if len(p.inline) > 0 {
		cards = append(cards, p)
	}
	return cards
}

func (s *cardKitStream) sendInlineContinuations(ctx context.Context, cards []cardKitSnapshot) error {
	type continuation struct {
		body string
		card bool
	}
	var parts []continuation
	for _, card := range cards {
		var text strings.Builder
		hasImage := false
		for _, part := range card.inline {
			if part.key != "" {
				hasImage = true
				break
			}
			text.WriteString(part.text)
		}
		if hasImage {
			parts = append(parts, continuation{body: encodeCardKit(card, false), card: true})
			continue
		}
		for body := text.String(); body != ""; {
			prefix := cardKitPrefix(body, 12000)
			parts = append(parts, continuation{body: prefix})
			body = body[len(prefix):]
		}
	}
	return s.sendPaced(ctx, len(parts), cardKitContinuationInterval, func(i int) (string, error) {
		if parts[i].card {
			return s.c.sendCardWithOptions(ctx, s.chat, parts[i].body, s.opts)
		}
		return s.c.sendTextWithOptions(ctx, s.chat, parts[i].body, s.opts)
	})
}
