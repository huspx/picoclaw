package api

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

func TestFeishuBotInboundPatchAndRestartSignature(t *testing.T) {
	path, cleanup := setupOAuthTestEnv(t)
	defer cleanup()
	h := NewHandler(path)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	patch := func(body string, want int) {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/api/config", bytes.NewBufferString(body)))
		if rec.Code != want {
			t.Fatalf("PATCH status = %d, want %d: %s", rec.Code, want, rec.Body.String())
		}
	}
	load := func() *config.Config {
		t.Helper()
		cfg, err := config.LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	patch(
		`{"channel_list":{"work":{"type":"feishu","settings":{"bot_inbound":{"enabled":true,"rules":[{"chat_id":"c1","sender_open_id":"s1"},{"chat_id":"c2","sender_open_id":"s2"}]}}}}}`,
		http.StatusOK,
	)
	before := computeChannelSignatures(load().Channels)
	for _, enabled := range []bool{true, false} {
		for _, rule := range []string{
			`{"chat_id":"[NOT_HERE]","sender_open_id":"s1"}`,
			`{"chat_id":"c1","sender_open_id":"[NOT_HERE]"}`,
		} {
			patch(
				fmt.Sprintf(
					`{"channel_list":{"work":{"settings":{"bot_inbound":{"enabled":%t,"rules":[%s]}}}}}`,
					enabled,
					rule,
				),
				http.StatusBadRequest,
			)
			if !reflect.DeepEqual(before, computeChannelSignatures(load().Channels)) {
				t.Fatal("rejected bot rule changed the saved configuration")
			}
		}
	}
	patch(`{"channel_list":{"work":{"settings":{"bot_inbound":{"rules":[]}}}}}`, http.StatusBadRequest)
	patch(`{"channel_list":{"work":{"settings":{"bot_inbound":{"enabled":false,"rules":[]}}}}}`, http.StatusOK)
	cfg := load()
	if reflect.DeepEqual(before, computeChannelSignatures(cfg.Channels)) {
		t.Fatal("bot inbound update did not change restart signature")
	}
	decoded, err := cfg.Channels["work"].GetDecoded()
	if err != nil {
		t.Fatal(err)
	}
	got := decoded.(*config.FeishuSettings).BotInbound
	if got == nil || got.Enabled || got.Rules == nil || len(got.Rules) != 0 {
		t.Fatalf("cleared settings = %+v", got)
	}
}
