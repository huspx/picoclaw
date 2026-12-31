package integrationtools

import (
	"context"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/h2non/filetype"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/constants"
	"github.com/sipeed/picoclaw/pkg/media"
	fstools "github.com/sipeed/picoclaw/pkg/tools/fs"
	toolshared "github.com/sipeed/picoclaw/pkg/tools/shared"
)

type SendCallbackWithContext func(
	ctx context.Context,
	channel, chatID, content, replyToMessageID string,
	mediaParts []bus.MediaPart,
) error

type messageMediaArg struct {
	Path     string
	Type     string
	Filename string
}

type MessageTool struct {
	sendCallback      SendCallbackWithContext
	workspace         string
	restrict          bool
	maxFileSize       int
	mediaStore        media.MediaStore
	allowPaths        []*regexp.Regexp
	localMediaEnabled bool
}

func NewMessageTool() *MessageTool {
	return &MessageTool{}
}

func (t *MessageTool) Name() string {
	return "message"
}

func (t *MessageTool) Description() string {
	if !t.localMediaEnabled {
		return "Send a text message to the user on a chat channel. Use purpose=progress for a current-conversation progress update; omit it for an independently sent message."
	}
	return "Send a message to the user on a chat channel. Supports text-only, media-only, or text with media attachments. Use purpose=progress for a current-conversation text progress update, or purpose=inline with image media to register images for the final answer without sending them. Omit purpose for an independently sent message."
}

func (t *MessageTool) Parameters() map[string]any {
	properties := map[string]any{
		"content": map[string]any{
			"type":        "string",
			"description": "Optional message text. When media is present, this text is used as the caption/body for the media message.",
		},
		"purpose": map[string]any{
			"type":        "string",
			"description": "Optional: use progress for a current-conversation text progress update, or inline to register images without sending them. Omit for an independent message.",
		},
		"channel": map[string]any{
			"type":        "string",
			"description": "Optional: target channel (telegram, whatsapp, etc.)",
		},
		"chat_id": map[string]any{
			"type":        "string",
			"description": "Optional: target chat/user ID",
		},
		"reply_to_message_id": map[string]any{
			"type":        "string",
			"description": "Optional: reply target message ID for channels that support threaded replies",
		},
	}
	params := map[string]any{
		"type":       "object",
		"properties": properties,
		"required":   []string{"content"},
	}
	if t.localMediaEnabled {
		properties["media"] = map[string]any{
			"type":        "array",
			"description": "Optional local media attachments to send with the message. Requires tools.message.media_enabled.",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path": map[string]any{
						"type":        "string",
						"description": "Path to the local file. Relative paths are resolved from workspace.",
					},
					"type": map[string]any{
						"type":        "string",
						"description": "Optional media type hint: image, audio, video, or file.",
					},
					"filename": map[string]any{
						"type":        "string",
						"description": "Optional display filename. Defaults to the basename of path.",
					},
				},
				"required": []string{"path"},
			},
		}
		delete(params, "required")
		params["anyOf"] = []map[string]any{
			{"required": []string{"content"}},
			{"required": []string{"media"}},
		}
	}
	return params
}

func (t *MessageTool) ConfigureLocalMedia(
	workspace string,
	restrict bool,
	maxFileSize int,
	allowPaths []*regexp.Regexp,
) {
	t.workspace = workspace
	t.restrict = restrict
	if maxFileSize <= 0 {
		maxFileSize = config.DefaultMaxMediaSize
	}
	t.maxFileSize = maxFileSize
	t.allowPaths = allowPaths
	t.localMediaEnabled = true
}

func (t *MessageTool) SetMediaStore(store media.MediaStore) {
	t.mediaStore = store
}

func (t *MessageTool) SetSendCallback(callback SendCallbackWithContext) {
	t.sendCallback = callback
}

func (t *MessageTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	content, _ := args["content"].(string)
	content = strings.TrimSpace(content)
	mediaArgs, err := parseMessageMediaArgs(args["media"])
	if err != nil {
		return &ToolResult{ForLLM: err.Error(), IsError: true}
	}
	if purpose, _ := args["purpose"].(string); purpose == "inline" {
		return t.registerInlineImages(ctx, args, mediaArgs)
	}
	if len(mediaArgs) > 0 && !t.localMediaEnabled {
		return &ToolResult{
			ForLLM:  "message media attachments are disabled; enable tools.message.media_enabled to send local media through message",
			IsError: true,
		}
	}
	if content == "" && len(mediaArgs) == 0 {
		return &ToolResult{ForLLM: "content or media is required", IsError: true}
	}

	channel, _ := args["channel"].(string)
	chatID, _ := args["chat_id"].(string)
	replyToMessageID, _ := args["reply_to_message_id"].(string)
	channel = strings.TrimSpace(channel)
	chatID = strings.TrimSpace(chatID)
	replyToMessageID = strings.TrimSpace(replyToMessageID)

	if channel == "" {
		channel = ToolChannel(ctx)
	}
	if chatID == "" {
		chatID = ToolChatID(ctx)
	}
	if strings.EqualFold(channel, "qq") {
		chatID = normalizeQQChatID(chatID)
	}

	if channel == "" || chatID == "" {
		return &ToolResult{ForLLM: "No target channel/chat specified", IsError: true}
	}

	// Remote channels must not be able to redirect a message into another
	// conversation. Only internal callers (CLI/system/subagent) may choose an
	// arbitrary target.
	if !constants.IsInternalChannel(ToolChannel(ctx)) {
		currentChannel := ToolChannel(ctx)
		currentChatID := ToolChatID(ctx)
		if currentChannel != "" || currentChatID != "" {
			if strings.EqualFold(currentChannel, "qq") {
				currentChatID = normalizeQQChatID(currentChatID)
			}
			if currentChannel == "" || currentChatID == "" ||
				!strings.EqualFold(channel, currentChannel) || chatID != currentChatID {
				return &ToolResult{
					ForLLM:  "message can only target the current conversation on remote channels",
					IsError: true,
				}
			}
		}
	}

	purpose, _ := args["purpose"].(string)
	if purpose == "progress" && len(mediaArgs) == 0 && replyToMessageID == "" {
		if progress := toolshared.MessageProgress(ctx); progress != nil {
			currentChannel, currentChatID := ToolChannel(ctx), ToolChatID(ctx)
			if strings.EqualFold(currentChannel, "qq") {
				currentChatID = normalizeQQChatID(currentChatID)
			}
			if currentChannel == "" || currentChatID == "" ||
				!strings.EqualFold(channel, currentChannel) || chatID != currentChatID {
				return &ToolResult{ForLLM: "progress can only target the current conversation", IsError: true}
			}
			displayed, err := progress(ctx, channel, chatID, content)
			if err != nil {
				return &ToolResult{ForLLM: fmt.Sprintf("recording progress: %v", err), IsError: true, Err: err}
			}
			status := "Progress recorded; no separate message was sent or displayed"
			if displayed {
				status = "Progress included in the current progress display; no separate message was sent"
			}
			return &ToolResult{ForLLM: status, Silent: true}
		}
	}
	if t.sendCallback == nil {
		return &ToolResult{ForLLM: "Message sending not configured", IsError: true}
	}

	parts, err := t.buildMediaParts(channel, chatID, content, mediaArgs)
	if err != nil {
		return &ToolResult{ForLLM: err.Error(), IsError: true, Err: err}
	}

	if err := t.sendCallback(ctx, channel, chatID, content, replyToMessageID, parts); err != nil {
		return &ToolResult{
			ForLLM:  fmt.Sprintf("sending message: %v", err),
			IsError: true,
			Err:     err,
		}
	}

	status := fmt.Sprintf("Message sent to %s:%s", channel, chatID)
	if len(parts) > 0 {
		status = fmt.Sprintf("Message with %d media attachment(s) sent to %s:%s", len(parts), channel, chatID)
	}

	return &ToolResult{
		ForLLM: status,
		Silent: true,
	}
}

func (t *MessageTool) registerInlineImages(
	ctx context.Context,
	args map[string]any,
	mediaArgs []messageMediaArg,
) *ToolResult {
	if !t.localMediaEnabled {
		return &ToolResult{
			ForLLM:  "message media attachments are disabled; use an independent attachment when enabled",
			IsError: true,
		}
	}
	for _, key := range []string{"content", "channel", "chat_id", "reply_to_message_id"} {
		if _, present := args[key]; present {
			return &ToolResult{ForLLM: "inline images cannot include content or an explicit target", IsError: true}
		}
	}
	if len(mediaArgs) == 0 {
		return &ToolResult{ForLLM: "inline requires image media", IsError: true}
	}
	register := toolshared.InlineImages(ctx)
	if register == nil {
		return &ToolResult{
			ForLLM:  "inline images are unavailable for this delivery; use an independent attachment instead",
			IsError: true,
		}
	}
	paths := make([]string, 0, len(mediaArgs))
	for i, item := range mediaArgs {
		if item.Type != "" && !strings.EqualFold(item.Type, "image") {
			return &ToolResult{ForLLM: fmt.Sprintf("media[%d] must be an image", i), IsError: true}
		}
		if strings.HasPrefix(item.Path, "media://") {
			paths = append(paths, item.Path)
			continue
		}
		if strings.TrimSpace(t.workspace) == "" {
			return &ToolResult{ForLLM: "message media delivery is not configured", IsError: true}
		}
		resolved, err := fstools.ValidatePathWithAllowPaths(item.Path, t.workspace, t.restrict, t.allowPaths)
		if err != nil {
			return &ToolResult{ForLLM: fmt.Sprintf("invalid media[%d].path", i), IsError: true}
		}
		paths = append(paths, resolved)
	}
	markers, err := register(ctx, paths)
	if err != nil {
		return &ToolResult{
			ForLLM:  "inline image registration rejected; use an independent attachment instead",
			IsError: true,
		}
	}
	return &ToolResult{
		ForLLM: "Images registered; not sent. Place these markers in the final answer:\n" + strings.Join(markers, "\n"),
		Silent: true,
	}
}

func parseMessageMediaArgs(raw any) ([]messageMediaArg, error) {
	if raw == nil {
		return nil, nil
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("media must be an array")
	}
	result := make([]messageMediaArg, 0, len(items))
	for i, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("media[%d] must be an object", i)
		}
		path, _ := obj["path"].(string)
		path = strings.TrimSpace(path)
		if path == "" {
			return nil, fmt.Errorf("media[%d].path is required", i)
		}
		typ, _ := obj["type"].(string)
		filename, _ := obj["filename"].(string)
		result = append(result, messageMediaArg{
			Path:     path,
			Type:     strings.TrimSpace(typ),
			Filename: strings.TrimSpace(filename),
		})
	}
	return result, nil
}

func (t *MessageTool) buildMediaParts(
	channel, chatID, content string,
	mediaArgs []messageMediaArg,
) ([]bus.MediaPart, error) {
	if len(mediaArgs) == 0 {
		return nil, nil
	}
	if !t.localMediaEnabled {
		return nil, fmt.Errorf("message media attachments are disabled")
	}
	if t.mediaStore == nil {
		return nil, fmt.Errorf("media store not configured")
	}
	if strings.TrimSpace(t.workspace) == "" {
		return nil, fmt.Errorf("message media delivery is not configured")
	}

	scope := fmt.Sprintf("tool:message:%s:%s", channel, chatID)
	parts := make([]bus.MediaPart, 0, len(mediaArgs))
	for i, item := range mediaArgs {
		resolved, err := fstools.ValidatePathWithAllowPaths(item.Path, t.workspace, t.restrict, t.allowPaths)
		if err != nil {
			return nil, fmt.Errorf("invalid media[%d].path: %w", i, err)
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return nil, fmt.Errorf("media[%d] file not found: %w", i, err)
		}
		if info.IsDir() {
			return nil, fmt.Errorf("media[%d] path is a directory, expected a file", i)
		}
		if t.maxFileSize > 0 && info.Size() > int64(t.maxFileSize) {
			return nil, fmt.Errorf("media[%d] file too large: %d bytes (max %d bytes)", i, info.Size(), t.maxFileSize)
		}

		filename := item.Filename
		if filename == "" {
			filename = filepath.Base(resolved)
		}
		contentType := detectMessageMediaType(resolved)
		partType := normalizeMessageMediaType(item.Type, filename, contentType)
		ref, err := t.mediaStore.Store(resolved, media.MediaMeta{
			Filename:      filename,
			ContentType:   contentType,
			Source:        "tool:message",
			CleanupPolicy: media.CleanupPolicyForgetOnly,
		}, scope)
		if err != nil {
			return nil, fmt.Errorf("failed to register media[%d]: %w", i, err)
		}

		part := bus.MediaPart{
			Type:        partType,
			Ref:         ref,
			Filename:    filename,
			ContentType: contentType,
		}
		if i == 0 && content != "" {
			part.Caption = content
		}
		parts = append(parts, part)
	}
	return parts, nil
}

func normalizeQQChatID(chatID string) string {
	chatID = strings.TrimSpace(chatID)
	lower := strings.ToLower(chatID)
	switch {
	case strings.HasPrefix(lower, "group:"):
		return strings.TrimSpace(chatID[len("group:"):])
	case strings.HasPrefix(lower, "direct:"):
		return strings.TrimSpace(chatID[len("direct:"):])
	default:
		return chatID
	}
}

func detectMessageMediaType(path string) string {
	kind, err := filetype.MatchFile(path)
	if err == nil && kind != filetype.Unknown {
		return kind.MIME.Value
	}
	if ext := filepath.Ext(path); ext != "" {
		if t := mime.TypeByExtension(ext); t != "" {
			return t
		}
	}
	return "application/octet-stream"
}

func normalizeMessageMediaType(typeHint, filename, contentType string) string {
	switch strings.ToLower(strings.TrimSpace(typeHint)) {
	case "image", "audio", "video", "file":
		return strings.ToLower(strings.TrimSpace(typeHint))
	}

	ct := strings.ToLower(strings.TrimSpace(contentType))
	switch {
	case strings.HasPrefix(ct, "image/"):
		return "image"
	case strings.HasPrefix(ct, "audio/"):
		return "audio"
	case strings.HasPrefix(ct, "video/"):
		return "video"
	}

	switch strings.ToLower(filepath.Ext(filename)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp":
		return "image"
	case ".mp3", ".wav", ".ogg", ".oga", ".m4a", ".flac":
		return "audio"
	case ".mp4", ".mov", ".mkv", ".webm", ".avi":
		return "video"
	default:
		return "file"
	}
}
