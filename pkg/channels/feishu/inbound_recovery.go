//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/media"
	"github.com/sipeed/picoclaw/pkg/utils"
)

type inboundRecoveryResource struct {
	key, kind, ext string
}

// RecoverInboundMedia revalidates the original message before resolving any
// attachment. Results are aligned with refs; an empty result is unavailable.
func (c *FeishuChannel) RecoverInboundMedia(
	ctx context.Context,
	in bus.InboundContext,
	refs []string,
	missing []bool,
	scope string,
	maxBytes int64,
) ([]string, []string) {
	out := make([]string, len(refs))
	reasons := make([]string, len(refs))
	fail := func(reason string) ([]string, []string) {
		for i := range reasons {
			if i < len(missing) && missing[i] {
				reasons[i] = reason
			}
		}
		return out, reasons
	}
	idType := in.Raw["reply_sender_id_type"]
	if c.client == nil || c.GetMediaStore() == nil || in.Channel != c.Name() || in.ChatID == "" ||
		in.MessageID == "" || in.SenderID == "" || in.SenderID == "unknown" || in.SpaceType != "tenant" || in.SpaceID == "" ||
		(idType != "open_id" && idType != "user_id" && idType != "union_id") ||
		scope != channels.BuildMediaScope(c.Name(), in.ChatID, in.MessageID) || len(refs) != len(missing) {
		return fail("unavailable")
	}
	msg, reason := c.fetchReplyMessageFresh(ctx, in.MessageID, idType)
	if reason != "" {
		return fail(reason)
	}
	if stringValue(msg.ChatId) != in.ChatID || msg.Sender == nil || stringValue(msg.Sender.Id) != in.SenderID ||
		stringValue(msg.Sender.IdType) != idType || stringValue(msg.Sender.TenantKey) != in.SpaceID {
		return fail("forbidden")
	}
	if msg.Body == nil {
		return fail("unavailable")
	}
	content := stringValue(msg.Body.Content)
	messageType := stringValue(msg.MsgType)
	fingerprint := inboundMediaFingerprint(messageType, content)
	if fingerprint == "" || fingerprint != in.Raw["inbound_media_fingerprint"] {
		return fail("unavailable")
	}
	resources := inboundRecoveryResources(messageType, content)
	count := 0
	for _, ref := range refs {
		if strings.HasPrefix(ref, "media://") {
			count++
		}
	}
	if count != len(resources) {
		return fail("unavailable")
	}
	ordinal := 0
	remaining := maxBytes
	if remaining > maxReplyAttachmentBytes {
		remaining = maxReplyAttachmentBytes
	}
	for i, ref := range refs {
		if !strings.HasPrefix(ref, "media://") {
			continue
		}
		r := resources[ordinal]
		ordinal++
		if !missing[i] {
			continue
		}
		if remaining <= 0 {
			reasons[i] = "too-large"
			continue
		}
		var size int64
		out[i], reasons[i], size = c.recoverInboundResource(ctx, in.MessageID, scope, r, remaining)
		remaining -= size
	}
	return out, reasons
}

func inboundMediaFingerprint(messageType, raw string) string {
	resources := inboundRecoveryResources(messageType, raw)
	if len(resources) == 0 {
		return ""
	}
	data, err := json.Marshal(resourcesFingerprint(messageType, resources))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func resourcesFingerprint(messageType string, resources []inboundRecoveryResource) []string {
	fields := make([]string, 1, 1+2*len(resources))
	fields[0] = messageType
	for _, r := range resources {
		fields = append(fields, r.kind, r.key)
	}
	return fields
}

func inboundRecoveryResources(messageType, content string) []inboundRecoveryResource {
	var resources []inboundRecoveryResource
	addImages := func(keys []string) {
		for _, key := range keys {
			resources = append(resources, inboundRecoveryResource{key, "image", ".jpg"})
		}
	}
	switch messageType {
	case larkim.MsgTypeImage:
		if key := extractImageKey(content); key != "" {
			addImages([]string{key})
		}
	case larkim.MsgTypePost:
		addImages(extractPostImageKeys(content))
	case larkim.MsgTypeInteractive:
		keys, _ := extractCardImageKeys(content)
		addImages(keys)
	case larkim.MsgTypeFile, larkim.MsgTypeAudio, larkim.MsgTypeMedia:
		ext := filepath.Ext(extractFileName(content))
		if ext == "" && messageType == larkim.MsgTypeAudio {
			ext = ".ogg"
		}
		if ext == "" && messageType == larkim.MsgTypeMedia {
			ext = ".mp4"
		}
		if key := extractFileKey(content); key != "" {
			resources = append(resources, inboundRecoveryResource{key, "file", ext})
		}
	}
	return resources
}

func (c *FeishuChannel) recoverInboundResource(
	ctx context.Context,
	messageID, scope string,
	resource inboundRecoveryResource,
	maxBytes int64,
) (string, string, int64) {
	resp, reason := c.fetchBoundedMessageResource(ctx, messageID, resource.key, resource.kind, maxBytes)
	if reason != "" {
		return "", reason, 0
	}
	if closer, ok := resp.File.(io.Closer); ok {
		defer closer.Close()
	}
	if err := os.MkdirAll(media.TempDir(), 0o700); err != nil {
		return "", "unavailable", 0
	}
	f, err := os.CreateTemp(media.TempDir(), "inbound-*"+resource.ext)
	if err != nil {
		return "", "unavailable", 0
	}
	path := f.Name()
	defer func() {
		if path != "" {
			_ = os.Remove(path)
		}
	}()
	n, copyErr := io.Copy(f, io.LimitReader(&replyContextReader{ctx: ctx, reader: resp.File}, maxBytes+1))
	closeErr := f.Close()
	if ctx.Err() != nil {
		return "", replyContextReason(ctx), 0
	}
	if copyErr != nil || closeErr != nil {
		return "", "unavailable", 0
	}
	if n > maxBytes {
		return "", "too-large", 0
	}
	name := utils.SanitizeFilename(strings.TrimSpace(filepath.Base(resp.FileName)))
	if name == "." || name == "" {
		name = "attachment"
	}
	if filepath.Ext(name) == "" {
		name += resource.ext
	}
	ref, err := c.GetMediaStore().
		Store(path, media.MediaMeta{Filename: name, ContentType: mime.TypeByExtension(filepath.Ext(name)), Source: c.Name(), CleanupPolicy: media.CleanupPolicyDeleteOnCleanup}, scope)
	if err != nil {
		return "", "unavailable", 0
	}
	path = ""
	return ref, "", n
}
