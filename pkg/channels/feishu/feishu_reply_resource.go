//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/media"
	"github.com/sipeed/picoclaw/pkg/utils"
)

const (
	maxReplyAttachmentBytes int64 = 20 << 20
	maxReplyErrorBytes      int64 = 16 << 10
)

// ResolveReplyAttachment revalidates the bound message pair before downloading
// a quoted resource into a scope owned exclusively by this invocation.
func (c *FeishuChannel) ResolveReplyAttachment(
	ctx context.Context,
	in bus.InboundContext,
	attachment bus.ReplyAttachment,
	maxBytes int64,
	workspace string,
) bus.ReplyAttachment {
	attachment.ResourceRef = ""
	attachment.ResourceScope = ""
	attachment.ContentType = ""
	attachment.Size = 0
	attachment.UnavailableReason = "unavailable"
	if ctx.Err() != nil {
		attachment.UnavailableReason = replyContextReason(ctx)
		return attachment
	}
	if c.config == nil || !c.config.ReplyAttachments || !attachment.Fetchable || c.client == nil ||
		in.Channel != c.Name() || in.ChatID == "" || in.MessageID == "" || in.SenderID == "" ||
		in.ReplyReference == nil || in.ReplyReference.MessageID == "" ||
		in.ReplyToMessageID != in.ReplyReference.MessageID {
		return attachment
	}
	bound := false
	for _, candidate := range in.ReplyReference.Attachments {
		if candidate.Fetchable && candidate.Kind == attachment.Kind && candidate.Name == attachment.Name {
			bound = true
			break
		}
	}
	if !bound {
		return attachment
	}
	var expectedType string
	switch attachment.Kind {
	case "file":
		expectedType = larkim.MsgTypeFile
	case "audio":
		expectedType = larkim.MsgTypeAudio
	case "video":
		expectedType = larkim.MsgTypeMedia
	default:
		attachment.UnavailableReason = "unsupported"
		return attachment
	}
	if maxBytes <= 0 {
		attachment.UnavailableReason = "too-large"
		return attachment
	}
	if maxBytes > maxReplyAttachmentBytes {
		maxBytes = maxReplyAttachmentBytes
	}
	store := c.GetMediaStore()
	if store == nil {
		return attachment
	}
	idType := in.Raw["reply_sender_id_type"]
	if idType != "user_id" && idType != "union_id" {
		idType = "open_id"
	}
	current, reason := c.fetchReplyMessageFresh(ctx, in.MessageID, idType)
	if reason != "" {
		attachment.UnavailableReason = reason
		return attachment
	}
	targetID := in.ReplyReference.MessageID
	if stringValue(current.ChatId) != in.ChatID || current.Sender == nil ||
		stringValue(current.Sender.Id) != in.SenderID || stringValue(current.ParentId) != targetID ||
		(stringValue(current.ThreadId) != "" && stringValue(current.RootId) == targetID) {
		attachment.UnavailableReason = "forbidden"
		return attachment
	}
	target, reason := c.fetchReplyMessageFresh(ctx, targetID, "open_id")
	if reason != "" {
		attachment.UnavailableReason = reason
		return attachment
	}
	if stringValue(target.ChatId) != in.ChatID {
		attachment.UnavailableReason = "forbidden"
		return attachment
	}
	if stringValue(target.MsgType) != expectedType {
		attachment.UnavailableReason = "unsupported"
		return attachment
	}
	if target.Body == nil {
		return attachment
	}
	content := stringValue(target.Body.Content)
	key := extractFileKey(content)
	if key == "" {
		attachment.UnavailableReason = "not-found"
		return attachment
	}
	resp, reason := c.fetchBoundedMessageResource(ctx, targetID, key, "file", maxBytes)
	if reason != "" {
		attachment.UnavailableReason = reason
		return attachment
	}
	if closer, ok := resp.File.(io.Closer); ok {
		defer closer.Close()
	}
	name := extractFileName(content)
	if name == "" {
		name = resp.FileName
	}
	name = utils.SanitizeFilename(strings.TrimSpace(name))
	if name == "" || name == "." {
		name = attachment.Kind
	}
	ext := strings.ToLower(filepath.Ext(name))
	if ext == "" {
		switch attachment.Kind {
		case "audio":
			ext = ".ogg"
		case "video":
			ext = ".mp4"
		}
		name += ext
	}
	mediaDir, err := replyWorkspaceMediaDir(workspace)
	if err != nil {
		return attachment
	}
	out, err := os.CreateTemp(mediaDir, "reply-*"+ext)
	if err != nil {
		return attachment
	}
	path := out.Name()
	defer func() {
		if path != "" {
			_ = os.Remove(path)
		}
	}()
	n, reason := writeBoundedResource(ctx, out, resp.File, maxBytes)
	if reason != "" {
		attachment.UnavailableReason = reason
		return attachment
	}
	contentType := mime.TypeByExtension(ext)
	if contentType == "" {
		f, err := os.Open(path)
		if err != nil {
			return attachment
		}
		var header [512]byte
		nRead, _ := f.Read(header[:])
		f.Close()
		contentType = http.DetectContentType(header[:nRead])
	}
	scope := channels.BuildMediaScope(c.Name(), in.ChatID, in.MessageID) + ":reply:" + uuid.NewString()
	ref, err := store.Store(
		path,
		media.MediaMeta{
			Filename:      name,
			ContentType:   contentType,
			Source:        c.Name(),
			CleanupPolicy: media.CleanupPolicyDeleteOnCleanup,
		},
		scope,
	)
	if err != nil {
		return attachment
	}
	if ctx.Err() != nil {
		_ = store.ReleaseAll(scope)
		attachment.UnavailableReason = replyContextReason(ctx)
		return attachment
	}
	// Ownership has moved to the store; prevent deferred cleanup on success.
	path = ""
	attachment.Name = name
	attachment.ResourceRef = ref
	attachment.ResourceScope = scope
	attachment.ContentType = contentType
	attachment.Size = n
	attachment.UnavailableReason = ""
	return attachment
}

// Close the file before registration. The caller owns its directory, scope
// and removal until the media store accepts it.
func writeBoundedResource(ctx context.Context, out *os.File, src io.Reader, maxBytes int64) (int64, string) {
	n, copyErr := io.Copy(out, io.LimitReader(&replyContextReader{ctx: ctx, reader: src}, maxBytes+1))
	closeErr := out.Close()
	switch {
	case ctx.Err() != nil:
		return 0, replyContextReason(ctx)
	case copyErr != nil || closeErr != nil:
		return 0, "unavailable"
	case n > maxBytes:
		return 0, "too-large"
	default:
		return n, ""
	}
}

func (c *FeishuChannel) fetchBoundedMessageResource(
	ctx context.Context,
	messageID, key, kind string,
	maxBytes int64,
) (*larkim.GetMessageResourceResp, string) {
	req := larkim.NewGetMessageResourceReqBuilder().MessageId(messageID).FileKey(key).Type(kind).Build()
	resp, err := c.client.Im.V1.MessageResource.Get(context.WithValue(ctx, replyReadLimitKey{}, maxBytes+1), req)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, "timeout"
	}
	if err != nil || resp == nil {
		return resp, "unavailable"
	}
	if !resp.Success() {
		c.invalidateTokenOnAuthError(resp.Code)
		status := 0
		if resp.ApiResp != nil {
			status = resp.StatusCode
		}
		return nil, replyAPIReason(status, resp.Code)
	}
	if resp.ApiResp != nil && resp.FileName == "" &&
		strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
		var apiError struct {
			Code int `json:"code"`
		}
		if json.Unmarshal(resp.RawBody, &apiError) == nil {
			c.invalidateTokenOnAuthError(apiError.Code)
			return nil, replyAPIReason(resp.StatusCode, apiError.Code)
		}
		return nil, "unavailable"
	}
	if resp.File == nil {
		return nil, "unavailable"
	}
	return resp, ""
}

// The SDK buffers download responses. Limit its HTTP body before that buffering
// happens so a remote resource cannot exceed this request's read budget.
type replyReadLimitKey struct{}

type replyLimitedHTTPClient struct {
	client larkcore.HttpClient
}

func (c *replyLimitedHTTPClient) Do(req *http.Request) (*http.Response, error) {
	resp, err := c.client.Do(req)
	if err != nil || resp == nil || resp.Body == nil {
		return resp, err
	}
	// The SDK can also use this context for tenant token refresh. Apply the
	// resource budget only to the download, before the SDK reads any status.
	limit, ok := req.Context().Value(replyReadLimitKey{}).(int64)
	if !ok || !strings.Contains(req.URL.Path, "/resources/") {
		return resp, nil
	}
	if resp.StatusCode != http.StatusOK {
		limit = min(limit, maxReplyErrorBytes)
	}
	resp.Body = &replyLimitedBody{Reader: io.LimitReader(resp.Body, limit), Closer: resp.Body}
	return resp, nil
}

type replyLimitedBody struct {
	io.Reader
	io.Closer
}

type replyContextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *replyContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

func replyContextReason(ctx context.Context) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "timeout"
	}
	return "unavailable"
}

func replyAPIReason(status, code int) string {
	switch {
	case status == http.StatusNotFound:
		return "not-found"
	case status == http.StatusForbidden || status == http.StatusUnauthorized || code == 99991672 || code == 99991679:
		return "forbidden"
	default:
		return "unavailable"
	}
}

func replyWorkspaceMediaDir(workspace string) (string, error) {
	if workspace == "" {
		return "", os.ErrInvalid
	}
	root, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return "", err
	}
	dir := media.WorkspaceMediaDir(root)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", os.ErrPermission
	}
	return dir, nil
}

func (c *FeishuChannel) fetchReplyMessageFresh(
	ctx context.Context,
	messageID, idType string,
) (*larkim.Message, string) {
	req := larkim.NewGetMessageReqBuilder().MessageId(messageID).UserIdType(idType).Build()
	resp, err := c.client.Im.V1.Message.Get(ctx, req)
	if err != nil {
		return nil, replyContextReason(ctx)
	}
	if resp == nil {
		return nil, "unavailable"
	}
	if !resp.Success() {
		c.invalidateTokenOnAuthError(resp.Code)
		status := 0
		if resp.ApiResp != nil {
			status = resp.StatusCode
		}
		return nil, replyAPIReason(status, resp.Code)
	}
	if resp.Data == nil || len(resp.Data.Items) == 0 || resp.Data.Items[0] == nil {
		return nil, "not-found"
	}
	msg := resp.Data.Items[0]
	if stringValue(msg.MessageId) != messageID {
		return nil, "not-found"
	}
	if msg.Deleted == nil {
		return nil, "unavailable"
	}
	if *msg.Deleted {
		return nil, "deleted"
	}
	return msg, ""
}
