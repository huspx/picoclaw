//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	lark "github.com/larksuite/oapi-sdk-go/v3"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/media"
)

func TestInboundRecoveryFreshStoreAndRefusals(t *testing.T) {
	messageType, content := "file", `{"file_key":"key","file_name":"server.log"}`
	chat, sender, tenant, idType := "chat", "sender", "tenant", "open_id"
	deleted, downloads := false, 0
	filename := "server.log"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/auth/") {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"test","expire":7200}`)
			return
		}
		if strings.Contains(r.URL.Path, "/resources/") {
			downloads++
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename=%q`, filename))
			switch {
			case strings.HasSuffix(r.URL.Path, "/first"):
				fmt.Fprint(w, "first bytes")
			case strings.HasSuffix(r.URL.Path, "/second"):
				fmt.Fprint(w, "second bytes")
			default:
				fmt.Fprint(w, "recovered content")
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"items": []any{map[string]any{
			"message_id": "message", "chat_id": chat, "deleted": deleted, "msg_type": messageType,
			"sender": map[string]any{"id": sender, "id_type": idType, "tenant_key": tenant},
			"body":   map[string]any{"content": content},
		}}}})
	}))
	defer server.Close()
	ch := newTestFeishuChannel(t, server.URL, &config.FeishuSettings{})
	ch.client = lark.NewClient(
		"cli_test",
		"secret",
		lark.WithOpenBaseUrl(server.URL),
		lark.WithTokenCache(ch.tokenCache),
		lark.WithHttpClient(&replyLimitedHTTPClient{client: server.Client()}),
	)
	ch.SetMediaStore(media.NewFileMediaStore())
	in := bus.InboundContext{
		Channel:   ch.Name(),
		ChatID:    "chat",
		SenderID:  "sender",
		MessageID: "message",
		SpaceType: "tenant",
		SpaceID:   "tenant",
		Raw: map[string]string{
			"reply_sender_id_type":      "open_id",
			"inbound_media_fingerprint": inboundMediaFingerprint(messageType, content),
		},
	}
	scope := channels.BuildMediaScope(in.Channel, in.ChatID, in.MessageID)
	refs, reasons := ch.RecoverInboundMedia(
		context.Background(),
		in,
		[]string{"media://expired"},
		[]bool{true},
		scope,
		100,
	)
	if len(refs) != 1 || refs[0] == "" || reasons[0] != "" {
		t.Fatalf("recovery failed: %v %v", refs, reasons)
	}
	path, meta, err := ch.GetMediaStore().ResolveWithMeta(refs[0])
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "recovered content" || meta.Filename != "server.log" {
		t.Fatalf("recovered file: %q %+v %v", data, meta, err)
	}
	if err := ch.GetMediaStore().ReleaseAll(scope); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kind, raw, filename string
		count               int
	}{
		{"image", `{"image_key":"key"}`, "image.jpg", 1},
		{"audio", `{"file_key":"key"}`, "voice.ogg", 1},
		{"media", `{"file_key":"key"}`, "video.mp4", 1},
		{"post", `{"content":[[{"tag":"img","image_key":"first"},{"tag":"img","image_key":"second"}]]}`, "image.jpg", 2},
		{"interactive", `{"z":{"tag":"img","img_key":"second"},"a":{"tag":"img","img_key":"first"}}`, "image.jpg", 2},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			messageType, content, filename = tc.kind, tc.raw, tc.filename
			in.Raw["inbound_media_fingerprint"] = inboundMediaFingerprint(tc.kind, tc.raw)
			old := make([]string, tc.count)
			missing := make([]bool, tc.count)
			for i := range old {
				old[i], missing[i] = fmt.Sprintf("media://old%d", i), true
			}
			refs, reasons := ch.RecoverInboundMedia(context.Background(), in, old, missing, scope, 100)
			for i := range refs {
				if refs[i] == "" || reasons[i] != "" {
					t.Fatalf("resource %d: %v %v", i, refs, reasons)
				}
				path, err := ch.GetMediaStore().Resolve(refs[i])
				if err != nil {
					t.Fatal(err)
				}
				want := "recovered content"
				if tc.count > 1 {
					if i == 0 {
						want = "first bytes"
					} else {
						want = "second bytes"
					}
				}
				if data, err := os.ReadFile(path); err != nil || string(data) != want {
					t.Fatalf("resource bytes: %q %v", data, err)
				}
			}
			if tc.count > 1 {
				before := downloads
				partial, why := ch.RecoverInboundMedia(context.Background(), in, old[:1], missing[:1], scope, 100)
				if partial[0] != "" || why[0] == "" || downloads != before {
					t.Fatal("partially downloaded original was rebound")
				}
				mixed, why := ch.RecoverInboundMedia(
					context.Background(),
					in,
					[]string{old[0], old[1], "https://example.test/image.png"},
					[]bool{false, true, false},
					scope,
					100,
				)
				if mixed[0] != "" || mixed[1] == "" || mixed[2] != "" || why[1] != "" || downloads != before+1 {
					t.Fatalf("mixed recovery: %v %v", mixed, why)
				}
			}
			if err := ch.GetMediaStore().ReleaseAll(scope); err != nil {
				t.Fatal(err)
			}
		})
	}
	messageType, content, filename = "file", `{"file_key":"key","file_name":"server.log"}`, "server.log"
	in.Raw["inbound_media_fingerprint"] = inboundMediaFingerprint(messageType, content)
	for _, tc := range []struct {
		name   string
		change func()
		reset  func()
	}{
		{"wrong tenant", func() { tenant = "other" }, func() { tenant = "tenant" }},
		{"wrong chat", func() { chat = "other" }, func() { chat = "chat" }},
		{"wrong sender", func() { sender = "other" }, func() { sender = "sender" }},
		{"wrong identity type", func() { idType = "user_id" }, func() { idType = "open_id" }},
		{"deleted", func() { deleted = true }, func() { deleted = false }},
		{"changed resource", func() { content = `{"file_key":"different"}` }, func() { content = `{"file_key":"key","file_name":"server.log"}` }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.change()
			defer tc.reset()
			before := downloads
			got, why := ch.RecoverInboundMedia(
				context.Background(),
				in,
				[]string{"media://expired"},
				[]bool{true},
				scope,
				100,
			)
			if got[0] != "" || why[0] == "" || downloads != before {
				t.Fatalf("unsafe recovery: %v %v downloads=%d", got, why, downloads-before)
			}
		})
	}
	before := downloads
	missingIdentity := in
	missingIdentity.Raw = map[string]string{"inbound_media_fingerprint": in.Raw["inbound_media_fingerprint"]}
	gotMissing, whyMissing := ch.RecoverInboundMedia(
		context.Background(),
		missingIdentity,
		[]string{"media://expired"},
		[]bool{true},
		scope,
		100,
	)
	if gotMissing[0] != "" || whyMissing[0] == "" || downloads != before {
		t.Fatal("missing sender identity was accepted")
	}
	got, why := ch.RecoverInboundMedia(context.Background(), in, []string{"media://expired"}, []bool{true}, scope, 2)
	if got[0] != "" || why[0] != "too-large" {
		t.Fatalf("size limit: %v %v", got, why)
	}
}

func TestInboundMediaExtractionStableAcrossMaps(t *testing.T) {
	post := `{"zh_cn":{"content":[[{"tag":"img","image_key":"z"}]]},"en_us":{"content":[[{"tag":"img","image_key":"a"},{"tag":"img","image_key":"b"}]]}}`
	card := `{"z":{"tag":"img","img_key":"z"},"a":[{"tag":"img","img_key":"a"},{"tag":"img","img_key":"b"}]}`
	for range 20 {
		if got := strings.Join(extractPostImageKeys(post), ","); got != "a,b,z" {
			t.Fatalf("post order: %s", got)
		}
		keys, _ := extractCardImageKeys(card)
		if got := strings.Join(keys, ","); got != "a,b,z" {
			t.Fatalf("card order: %s", got)
		}
	}
}

func TestInboundRecoveryPartialOriginalCannotBind(t *testing.T) {
	post := `{"content":[[{"tag":"img","image_key":"first"},{"tag":"img","image_key":"second"}]]}`
	if inboundMediaFingerprint("post", post) == "" ||
		inboundMediaFingerprint(
			"post",
			post,
		) == inboundMediaFingerprint(
			"post",
			strings.ReplaceAll(post, "second", "third"),
		) {
		t.Fatal("fingerprint must cover ordered resources")
	}
}
