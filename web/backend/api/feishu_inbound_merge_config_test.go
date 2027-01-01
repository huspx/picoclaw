package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

func TestConfigUpdatesValidateInferredFeishuInboundMerge(t *testing.T) {
	for _, method := range []string{http.MethodPut, http.MethodPatch} {
		for _, tc := range []struct {
			name       string
			merge      string
			wantStatus int
		}{
			{"zero quiet", `{"quiet_ms":0}`, http.StatusBadRequest},
			{"wait too large", `{"max_wait_ms":10001}`, http.StatusBadRequest},
			{"too many messages", `{"max_messages":21}`, http.StatusBadRequest},
			{"valid bounds", `{"quiet_ms":200,"max_wait_ms":10000,"max_messages":20}`, http.StatusOK},
			{"legacy omitted merge", `null`, http.StatusOK},
		} {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				path, cleanup := setupOAuthTestEnv(t)
				defer cleanup()
				before, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}

				var payload []byte
				if method == http.MethodPut {
					cfg, err := config.LoadConfig(path)
					if err != nil {
						t.Fatal(err)
					}
					encoded, err := json.Marshal(cfg)
					if err != nil {
						t.Fatal(err)
					}
					var raw map[string]any
					if err := json.Unmarshal(encoded, &raw); err != nil {
						t.Fatal(err)
					}
					var merge any
					if err := json.Unmarshal([]byte(tc.merge), &merge); err != nil {
						t.Fatal(err)
					}
					raw["channel_list"].(map[string]any)["feishu"] = map[string]any{
						"settings": map[string]any{"inbound_merge": merge},
					}
					payload, err = json.Marshal(raw)
					if err != nil {
						t.Fatal(err)
					}
				} else {
					payload = []byte(
						fmt.Sprintf(
							`{"channel_list":{"feishu":{"type":null,"settings":{"inbound_merge":%s}}}}`,
							tc.merge,
						),
					)
				}

				h := NewHandler(path)
				mux := http.NewServeMux()
				h.RegisterRoutes(mux)
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, httptest.NewRequest(method, "/api/config", bytes.NewReader(payload)))
				if rec.Code != tc.wantStatus {
					t.Fatalf("status = %d, want %d: %s", rec.Code, tc.wantStatus, rec.Body.String())
				}
				if tc.wantStatus == http.StatusBadRequest {
					if !strings.Contains(rec.Body.String(), "inbound_merge") {
						t.Fatalf("missing validation error: %s", rec.Body.String())
					}
					after, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					if !bytes.Equal(before, after) {
						t.Fatal("rejected update changed config file")
					}
					return
				}
				loaded, err := config.LoadConfig(path)
				if err != nil {
					t.Fatalf("load saved config: %v", err)
				}
				channel := loaded.Channels[config.ChannelFeishu]
				if channel == nil || channel.Type != config.ChannelFeishu {
					t.Fatalf("inferred channel = %+v", channel)
				}
				decoded, err := channel.GetDecoded()
				if err != nil {
					t.Fatal(err)
				}
				merge := decoded.(*config.FeishuSettings).InboundMerge
				if tc.merge == `null` {
					if merge != nil {
						t.Fatalf("legacy merge = %+v, want nil", merge)
					}
				} else if merge == nil || merge.QuietMS != 200 || merge.MaxWaitMS != 10000 || merge.MaxMessages != 20 {
					t.Fatalf("saved merge = %+v", merge)
				}
			})
		}
	}
}
