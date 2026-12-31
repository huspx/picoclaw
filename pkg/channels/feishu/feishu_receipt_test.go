//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/config"
)

func TestFeishuTableLimitFallsBackToText(t *testing.T) {
	for _, threaded := range []bool{false, true} {
		for _, response := range []string{
			`{"code":230099,"msg":"secret detail ErrCode: 11310 table limit"}`,
			`{"code":11310,"msg":"secret detail"}`,
		} {
			name := "chat/" + response
			if threaded {
				name = "thread/" + response
			}
			t.Run(name, func(t *testing.T) {
				h, url := newCardKitTestServer(t)
				h.fail = func(_ *http.Request, body map[string]any) string {
					if body["msg_type"] == "interactive" {
						return response
					}
					return ""
				}
				ch := newTestFeishuChannel(t, url, &config.FeishuSettings{ReplyInThread: threaded})
				msg := bus.OutboundMessage{ChatID: "chat", Content: "table content"}
				if threaded {
					msg.Context = bus.InboundContext{ChatType: "group", MessageID: "root"}
				}
				ids, err := ch.Send(context.Background(), msg)
				if err != nil || len(ids) != 1 || ids[0] != "msg1" {
					t.Fatalf("Send = %v, %v", ids, err)
				}
				reqs := h.snapshot()
				if len(reqs) != 2 || reqs[0].body["msg_type"] != "interactive" || reqs[1].body["msg_type"] != "text" {
					t.Fatalf("unexpected requests: %v", reqs)
				}
				if threaded &&
					(reqs[1].path != "/open-apis/im/v1/messages/root/reply" || reqs[1].body["reply_in_thread"] != true) {
					t.Fatalf("fallback lost thread: %v", reqs[1])
				}
				var content map[string]string
				if err := json.Unmarshal(
					[]byte(reqs[1].body["content"].(string)),
					&content,
				); err != nil ||
					content["text"] != msg.Content {
					t.Fatalf("fallback content = %v, %v", content, err)
				}
			})
		}
	}
}

func TestFeishuMessageReceipts(t *testing.T) {
	cases := []struct {
		name, response string
		unknown        bool
		code           int
		ok             bool
	}{
		{"success", `{"code":0,"data":{"message_id":"msg1"}}`, false, 0, true},
		{"missing code", `{"data":{"message_id":"msg1"}}`, true, 0, false},
		{"missing data", `{"code":0}`, true, 0, false},
		{"empty id", `{"code":0,"data":{"message_id":""}}`, true, 0, false},
		{"blank id", `{"code":0,"data":{"message_id":"  "}}`, true, 0, false},
		{"disconnect", "disconnect", true, 0, false},
		{"rate limited", `{"code":230020,"msg":"secret detail"}`, false, 230020, false},
		{"other error mentioning number", `{"code":230099,"msg":"secret detail 11310"}`, false, 230099, false},
	}
	for _, threaded := range []bool{false, true} {
		for _, tc := range cases {
			name := "chat/" + tc.name
			if threaded {
				name = "thread/" + tc.name
			}
			t.Run(name, func(t *testing.T) {
				h, url := newCardKitTestServer(t)
				h.fail = func(_ *http.Request, _ map[string]any) string { return tc.response }
				ch := newTestFeishuChannel(t, url, nil)
				opts := feishuSendOptions{}
				if threaded {
					opts = feishuSendOptions{replyToMessageID: "root", replyInThread: true, autoTopicRoot: "root"}
				}
				id, err := ch.createMessage(context.Background(), "chat", "interactive", "{}", opts)
				if tc.ok {
					if err != nil || id != "msg1" {
						t.Fatalf("createMessage = %q, %v", id, err)
					}
				} else {
					var deliveryErr *cardKitDeliveryError
					if id != "" || !errors.As(err, &deliveryErr) || deliveryErr.unknown != tc.unknown ||
						deliveryErr.code != tc.code {
						t.Fatalf("createMessage = %q, %v", id, err)
					}
					if strings.Contains(err.Error(), "secret detail") ||
						errors.Is(err, channels.ErrOutcomeUnknown) != tc.unknown {
						t.Fatalf("unsafe or incorrectly classified error: %v", err)
					}
				}
				if threaded {
					_, stored := ch.autoTopicRoots.Load(topicRoot{"chat", "root"})
					if stored != tc.ok {
						t.Fatalf("stored topic root = %v", stored)
					}
				}
			})
		}
	}
}

func TestFeishuTableLimitErrorIsRedacted(t *testing.T) {
	ch := newTestFeishuChannel(t, "http://example.invalid", nil)
	for _, tc := range []struct {
		code  int
		msg   string
		limit bool
	}{
		{230099, "secret detail ErrCode: 11310", true},
		{11310, "secret detail", true},
		{230099, "secret detail ErrCode: 113100", false},
		{230020, "secret detail ErrCode: 11310", false},
	} {
		body, err := json.Marshal(map[string]any{"code": tc.code, "msg": tc.msg})
		if err != nil {
			t.Fatal(err)
		}
		err = ch.messageReceipt(&larkcore.ApiResp{StatusCode: 200, RawBody: body}, tc.msg, "send")
		var deliveryErr *cardKitDeliveryError
		if !errors.As(err, &deliveryErr) || deliveryErr.code != tc.code ||
			errors.Is(err, errFeishuCardTableLimit) != tc.limit ||
			strings.Contains(err.Error(), tc.msg) {
			t.Fatalf("unexpected error: %v", err)
		}
	}
}

func TestFeishuMessageReceiptHTTPStatus(t *testing.T) {
	ch := newTestFeishuChannel(t, "http://example.invalid", nil)
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		unknown bool
		code    int
		ok      bool
	}{
		{"2xx success", 200, `{"code":0}`, false, 0, true},
		{"missing code", 200, `{}`, true, 0, false},
		{"4xx rejection", 400, `{"code":230020}`, false, 230020, false},
		{"4xx no rejection", 400, `{"code":0}`, true, 0, false},
		{"5xx rejection uncertain", 500, `{"code":230020}`, true, 0, false},
		{"5xx success uncertain", 500, `{"code":0}`, true, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ch.messageReceipt(&larkcore.ApiResp{StatusCode: tc.status, RawBody: []byte(tc.body)}, "", "send")
			if tc.ok {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var deliveryErr *cardKitDeliveryError
			if !errors.As(err, &deliveryErr) || deliveryErr.unknown != tc.unknown || deliveryErr.code != tc.code {
				t.Fatalf("messageReceipt = %v", err)
			}
		})
	}
}
