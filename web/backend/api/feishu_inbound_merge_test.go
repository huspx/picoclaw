package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

func TestFeishuInboundMergePatchAndRestartSignature(t *testing.T) {
	path, cleanup := setupOAuthTestEnv(t)
	defer cleanup()
	h := NewHandler(path)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	patch := func(body string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPatch, "/api/config", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("PATCH status = %d, want %d: %s", rec.Code, want, rec.Body.String())
		}
	}
	patch(
		`{"channel_list":{"work":{"type":"feishu","settings":{"inbound_merge":{"enabled":true,"quiet_ms":1000}}},"personal":{"type":"feishu","settings":{"inbound_merge":{"enabled":false,"max_messages":8}}}}}`,
		http.StatusOK,
	)
	cfg, err := config.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	before := computeChannelSignatures(cfg.Channels)
	patch(`{"channel_list":{"work":{"settings":{"inbound_merge":{"max_messages":4}}}}}`, http.StatusOK)
	cfg, err = config.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(before, computeChannelSignatures(cfg.Channels)) {
		t.Fatal("merge update did not change restart signature")
	}
	for name, want := range map[string]config.FeishuInboundMergeConfig{
		"work":     {Enabled: true, QuietMS: 1000, MaxWaitMS: 5000, MaxMessages: 4},
		"personal": {Enabled: false, QuietMS: 1500, MaxWaitMS: 5000, MaxMessages: 8},
	} {
		decoded, err := cfg.Channels[name].GetDecoded()
		if err != nil {
			t.Fatal(err)
		}
		got := decoded.(*config.FeishuSettings).InboundMerge
		if got == nil || *got != want {
			t.Fatalf("%s = %+v, want %+v", name, got, want)
		}
	}
	for _, body := range []string{
		`{"channel_list":{"work":{"settings":{"inbound_merge":{"quiet_ms":0}}}}}`,
		`{"channel_list":{"work":{"settings":{"inbound_merge":{"max_wait_ms":0}}}}}`,
		`{"channel_list":{"work":{"settings":{"inbound_merge":{"max_messages":0}}}}}`,
	} {
		patch(body, http.StatusBadRequest)
	}
	cfg, err = config.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := cfg.Channels["work"].GetDecoded()
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded.(*config.FeishuSettings).InboundMerge.QuietMS; got != 1000 {
		t.Fatalf("rejected patch changed quiet_ms to %d", got)
	}
}
