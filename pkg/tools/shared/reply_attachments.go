package toolshared

import (
	"context"
	"strings"
)

// IsReplyRead distinguishes quoted input from ordinary workspace reads.
func IsReplyRead(name string, args map[string]any) bool {
	if name != "read_file" && name != "read_office" {
		return false
	}
	path, _ := args["path"].(string)
	return strings.HasPrefix(path, "reply://")
}

type replyAttachmentsKey struct{}

// WithReplyAttachments binds attachment references to managed paths for one tool execution context.
// A nil map clears any attachments inherited from the parent context.
func WithReplyAttachments(ctx context.Context, paths map[string]string) context.Context {
	if paths == nil && ctx.Value(replyAttachmentsKey{}) == nil {
		return ctx
	}
	var snapshot map[string]string
	if paths != nil {
		snapshot = make(map[string]string, len(paths))
		for ref, path := range paths {
			snapshot[ref] = path
		}
	}
	return context.WithValue(ctx, replyAttachmentsKey{}, snapshot)
}

// ResolveReplyAttachment resolves an attachment reference from the current context.
func ResolveReplyAttachment(ctx context.Context, ref string) (string, bool) {
	paths, _ := ctx.Value(replyAttachmentsKey{}).(map[string]string)
	path, ok := paths[ref]
	return path, ok && path != ""
}
