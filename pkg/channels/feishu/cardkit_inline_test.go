//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/config"
)

var inlinePNG = []byte("\x89PNG\r\n\x1a\nimage")

type inlineTestCard struct {
	Body struct {
		Elements []struct {
			Tag     string `json:"tag"`
			Content string `json:"content"`
			ImgKey  string `json:"img_key"`
			Alt     struct {
				Content string `json:"content"`
			} `json:"alt"`
		} `json:"elements"`
	} `json:"body"`
}

func TestInlineCardUploadsOnceAndKeepsOrder(t *testing.T) {
	h, url := newCardKitTestServer(t)
	h.fail = func(r *http.Request, _ map[string]any) string {
		if strings.Contains(r.URL.Path, "/im/v1/images") {
			return `{"code":0,"data":{"image_key":"image-key"}}`
		}
		return ""
	}
	c := newTestFeishuChannel(t, url, &config.FeishuSettings{InlineImages: true})
	s := &feishuTurnStream{TurnStreamer: newCardKitStream(c, "chat", feishuSendOptions{})}
	if !s.SupportsInlineImages() {
		t.Fatal("CardKit should support inline images")
	}
	parts := []bus.InlinePart{
		{Markdown: "first"},
		{ID: "1", Caption: "one", Data: inlinePNG},
		{Markdown: "second"},
		{ID: "1", Caption: "again", Data: inlinePNG},
		{ID: "invalid", Caption: "missing"},
	}
	if err := s.FinalizeInline(context.Background(), parts); err != nil {
		t.Fatal(err)
	}
	var uploads, messages int
	var card string
	for _, req := range h.snapshot() {
		if strings.Contains(req.path, "/im/v1/images") {
			uploads++
		}
		if strings.Contains(req.path, "/im/v1/messages") {
			messages++
		}
		if req.method == http.MethodPut && strings.HasSuffix(req.path, "/cards/card1") {
			if data, ok := req.body["card"].(map[string]any); ok {
				card, _ = data["data"].(string)
			}
		}
	}
	if uploads != 1 || messages != 1 {
		t.Fatalf("uploads=%d messages=%d", uploads, messages)
	}
	var payload inlineTestCard
	if err := json.Unmarshal([]byte(card), &payload); err != nil {
		t.Fatal(err)
	}
	e := payload.Body.Elements
	if len(e) != 5 || e[0].Content != "first" || e[1].Tag != "img" || e[2].Content != "second" || e[3].Tag != "img" ||
		e[1].ImgKey != "image-key" || e[3].ImgKey != e[1].ImgKey ||
		!strings.Contains(e[4].Content, "missing") ||
		!strings.Contains(e[4].Content, "not displayed") {
		t.Fatalf("unexpected elements: %+v", e)
	}
}

func TestInlineTwoChartsAndPartialUpload(t *testing.T) {
	for _, failSecond := range []bool{false, true} {
		h, url := newCardKitTestServer(t)
		var uploads atomic.Int32
		h.fail = func(r *http.Request, _ map[string]any) string {
			if !strings.Contains(r.URL.Path, "/im/v1/images") {
				return ""
			}
			if uploads.Add(1) == 1 {
				return `{"code":0,"data":{"image_key":"key-a"}}`
			}
			if failSecond {
				return `{"code":123,"msg":"rejected"}`
			}
			return `{"code":0,"data":{"image_key":"key-b"}}`
		}
		c := newTestFeishuChannel(t, url, &config.FeishuSettings{InlineImages: true})
		s := &feishuTurnStream{TurnStreamer: newCardKitStream(c, "chat", feishuSendOptions{})}
		parts := []bus.InlinePart{
			{Markdown: "A"},
			{ID: "one", Caption: "first", Data: inlinePNG},
			{Markdown: "B"},
			{ID: "two", Caption: "second", Data: inlinePNG},
		}
		if err := s.FinalizeInline(t.Context(), parts); err != nil {
			t.Fatal(err)
		}
		var messages int
		var card string
		for _, req := range h.snapshot() {
			if strings.Contains(req.path, "/im/v1/messages") {
				messages++
			}
			if req.method == http.MethodPut && strings.HasSuffix(req.path, "/cards/card1") {
				if body, ok := req.body["card"].(map[string]any); ok {
					card, _ = body["data"].(string)
				}
			}
		}
		var result inlineTestCard
		if err := json.Unmarshal([]byte(card), &result); err != nil {
			t.Fatal(err)
		}
		e := result.Body.Elements
		if uploads.Load() != 2 || messages != 1 || len(e) != 4 || e[0].Content != "A" || e[2].Content != "B" {
			t.Fatalf("uploads=%d messages=%d card=%s", uploads.Load(), messages, card)
		}
		missing := 0
		for i, caption := range []string{"first", "second"} {
			item := e[2*i+1]
			if item.Tag == "img" && item.Alt.Content == caption {
				continue
			}
			if !strings.Contains(item.Content, caption) || !strings.Contains(item.Content, "not displayed") {
				t.Fatal(card)
			}
			missing++
		}
		if missing > 1 || failSecond != (missing == 1) {
			t.Fatal(card)
		}
	}
}

func TestInlineCardCapabilitiesAndCancellation(t *testing.T) {
	h, url := newCardKitTestServer(t)
	c := newTestFeishuChannel(t, url, &config.FeishuSettings{InlineImages: true})
	live := &feishuTurnStream{TurnStreamer: newLiveCotStreamer(c, "chat")}
	if live.SupportsInlineImages() {
		t.Fatal("native live must not support inline images")
	}
	c.config.InlineImages = false
	stream := &feishuTurnStream{TurnStreamer: newCardKitStream(c, "chat", feishuSendOptions{})}
	if stream.SupportsInlineImages() {
		t.Fatal("disabled feature exposed")
	}
	_ = stream.CloseTurn(context.Background(), "handled")
	c.config.InlineImages = true
	stream = &feishuTurnStream{TurnStreamer: newCardKitStream(c, "chat", feishuSendOptions{})}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := stream.FinalizeInline(ctx, []bus.InlinePart{{ID: "1", Data: inlinePNG}})
	if !errors.Is(err, context.Canceled) || len(h.snapshot()) != 0 {
		t.Fatalf("err=%v requests=%v", err, h.snapshot())
	}
}

func TestInlineCardPackingKeepsImagesAndBudget(t *testing.T) {
	p := cardKitSnapshot{final: true, inline: []cardKitInlinePart{
		{text: strings.Repeat("前\"", 12000)}, {key: "image", caption: "caption"}, {text: strings.Repeat("后", 15000)},
	}}
	cards := cardKitFitInline(p)
	var text strings.Builder
	images := 0
	for _, card := range cards {
		if size := len(encodeCardKit(card, false)); size > cardKitBudget {
			t.Fatalf("card size=%d", size)
		}
		for _, part := range card.inline {
			text.WriteString(part.text)
			if part.key != "" {
				images++
			}
		}
	}
	if len(cards) < 2 || images != 1 || text.String() != p.inline[0].text+p.inline[2].text {
		t.Fatalf("cards=%d images=%d", len(cards), images)
	}
}

func TestInlineCardRejectedLayoutRetriesCaptions(t *testing.T) {
	h, url := newCardKitTestServer(t)
	updates := 0
	h.fail = func(r *http.Request, _ map[string]any) string {
		if strings.Contains(r.URL.Path, "/im/v1/images") {
			return `{"code":0,"data":{"image_key":"image-key"}}`
		}
		if r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/cards/card1") {
			updates++
			if updates == 1 {
				return `{"code":123,"msg":"rejected"}`
			}
		}
		return ""
	}
	c := newTestFeishuChannel(t, url, &config.FeishuSettings{InlineImages: true})
	s := newCardKitStream(c, "chat", feishuSendOptions{}).(*cardKitStream)
	if err := s.FinalizeInline(
		context.Background(),
		[]bus.InlinePart{{Markdown: "answer"}, {ID: "1", Caption: "caption", Data: inlinePNG}},
	); err != nil {
		t.Fatal(err)
	}
	var last string
	for _, req := range h.snapshot() {
		if req.method == http.MethodPut && strings.HasSuffix(req.path, "/cards/card1") {
			if card, ok := req.body["card"].(map[string]any); ok {
				last, _ = card["data"].(string)
			}
		}
	}
	if updates != 2 || !strings.Contains(last, "answer") || !strings.Contains(last, "caption") ||
		strings.Contains(last, `"tag":"img"`) {
		t.Fatalf("updates=%d card=%s", updates, last)
	}
}

func TestInlineContinuationUnknownStopsDelivery(t *testing.T) {
	h, url := newCardKitTestServer(t)
	messages := 0
	h.fail = func(r *http.Request, _ map[string]any) string {
		if strings.Contains(r.URL.Path, "/im/v1/images") {
			return `{"code":0,"data":{"image_key":"image-key"}}`
		}
		if strings.Contains(r.URL.Path, "/im/v1/messages") {
			messages++
			if messages == 2 {
				return "bad gateway"
			}
		}
		return ""
	}
	c := newTestFeishuChannel(t, url, &config.FeishuSettings{InlineImages: true})
	s := newCardKitStream(c, "chat", feishuSendOptions{}).(*cardKitStream)
	err := s.FinalizeInline(
		context.Background(),
		[]bus.InlinePart{
			{Markdown: strings.Repeat("x", 30000)},
			{ID: "1", Caption: "image", Data: inlinePNG},
			{Markdown: strings.Repeat("y", 30000)},
		},
	)
	if !errors.Is(err, channels.ErrOutcomeUnknown) || messages != 2 {
		t.Fatalf("err=%v messages=%d", err, messages)
	}
}

func TestInlineCardUnknownUpdateDoesNotReplay(t *testing.T) {
	h, url := newCardKitTestServer(t)
	h.fail = func(r *http.Request, _ map[string]any) string {
		if strings.Contains(r.URL.Path, "/im/v1/images") {
			return `{"code":0,"data":{"image_key":"image-key"}}`
		}
		if r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/cards/card1") {
			return "bad gateway"
		}
		return ""
	}
	c := newTestFeishuChannel(t, url, &config.FeishuSettings{InlineImages: true})
	s := newCardKitStream(c, "chat", feishuSendOptions{}).(*cardKitStream)
	err := s.FinalizeInline(
		context.Background(),
		[]bus.InlinePart{{ID: "1", Data: inlinePNG}, {Markdown: strings.Repeat("text", 10000)}},
	)
	if !errors.Is(err, channels.ErrOutcomeUnknown) {
		t.Fatalf("err=%v", err)
	}
	messages, updates := 0, 0
	for _, req := range h.snapshot() {
		if strings.Contains(req.path, "/im/v1/messages") {
			messages++
		}
		if req.method == http.MethodPut && strings.HasSuffix(req.path, "/cards/card1") {
			updates++
		}
	}
	if messages != 1 || updates != 1 {
		t.Fatalf("messages=%d updates=%d", messages, updates)
	}
}
