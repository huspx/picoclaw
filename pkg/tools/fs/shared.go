package fstools

import (
	"context"
	"path/filepath"
	"strings"

	toolshared "github.com/sipeed/picoclaw/pkg/tools/shared"
)

type ToolResult = toolshared.ToolResult

func resolveReplyPath(ctx context.Context, path string) (string, bool, bool) {
	if !strings.HasPrefix(path, "reply://") {
		return path, false, true
	}
	resolved, ok := toolshared.ResolveReplyAttachment(ctx, path)
	return resolved, true, ok && filepath.IsAbs(resolved)
}

const unsupportedReplyBinary = "unsupported binary reply attachment; use a text or supported Office document"

func hideReplyReadError(result **ToolResult, attachment bool) {
	if attachment && (*result).IsError && (*result).ForLLM != unsupportedReplyBinary {
		*result = ErrorResult("failed to read reply attachment")
	}
}

func WithToolContext(ctx context.Context, channel, chatID string) context.Context {
	return toolshared.WithToolContext(ctx, channel, chatID)
}

func ToolChannel(ctx context.Context) string {
	return toolshared.ToolChannel(ctx)
}

func ToolChatID(ctx context.Context) string {
	return toolshared.ToolChatID(ctx)
}

func ErrorResult(message string) *ToolResult {
	return toolshared.ErrorResult(message)
}

func NewToolResult(forLLM string) *ToolResult {
	return toolshared.NewToolResult(forLLM)
}

func SilentResult(forLLM string) *ToolResult {
	return toolshared.SilentResult(forLLM)
}

func DiffResult(path string, before, after []byte) *ToolResult {
	return toolshared.DiffResult(path, before, after)
}

func MediaResult(forLLM string, mediaRefs []string) *ToolResult {
	return toolshared.MediaResult(forLLM, mediaRefs)
}
