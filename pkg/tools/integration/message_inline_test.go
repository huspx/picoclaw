package integrationtools

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	toolshared "github.com/sipeed/picoclaw/pkg/tools/shared"
)

func TestMessageInlineRegistration(t *testing.T) {
	workspace := t.TempDir()
	tool := NewMessageTool()
	tool.ConfigureLocalMedia(workspace, true, 1024, nil)
	sent := false
	tool.SetSendCallback(
		func(context.Context, string, string, string, string, []bus.MediaPart) error { sent = true; return nil },
	)
	args := map[string]any{
		"purpose": "inline",
		"media": []any{
			map[string]any{"path": "image.png", "type": "image"},
			map[string]any{"path": "media://current"},
		},
	}
	ctx := WithToolContext(context.Background(), "feishu", "chat")
	if result := tool.Execute(ctx, args); !result.IsError || sent {
		t.Fatalf("missing callback: %+v, sent=%v", result, sent)
	}
	var paths []string
	ctx = toolshared.WithInlineImages(ctx, func(_ context.Context, got []string) ([]string, error) {
		paths = got
		return []string{"![one](pico-inline:img1)", "![two](pico-inline:img2)"}, nil
	})
	result := tool.Execute(ctx, args)
	if result.IsError || sent || len(paths) != 2 || paths[1] != "media://current" ||
		!strings.Contains(result.ForLLM, "![one](pico-inline:img1)") ||
		!strings.Contains(result.ForLLM, "not sent") {
		t.Fatalf("result=%+v paths=%v sent=%v", result, paths, sent)
	}
	for _, key := range []string{"content", "channel", "chat_id", "reply_to_message_id"} {
		bad := map[string]any{"purpose": "inline", "media": args["media"], key: ""}
		paths = nil
		if result := tool.Execute(ctx, bad); !result.IsError || paths != nil || sent {
			t.Fatalf("%s: %+v", key, result)
		}
	}
	for _, bad := range []map[string]any{
		{"purpose": "inline"},
		{"purpose": "inline", "media": []any{map[string]any{"path": "image.png", "type": "audio"}}},
		{"purpose": "inline", "media": []any{map[string]any{"path": "../outside.png"}}},
		{"purpose": "inline", "media": "bad"},
	} {
		paths = nil
		if result := tool.Execute(ctx, bad); !result.IsError || paths != nil || sent {
			t.Fatalf("args=%v result=%+v", bad, result)
		}
	}
	failed := toolshared.WithInlineImages(
		ctx,
		func(context.Context, []string) ([]string, error) { return nil, errors.New("untrusted image") },
	)
	if result := tool.Execute(failed, args); !result.IsError || sent {
		t.Fatalf("callback failure: %+v", result)
	}
	disabled := NewMessageTool()
	if result := disabled.Execute(ctx, args); !result.IsError {
		t.Fatalf("disabled: %+v", result)
	}
}

func TestMessageInlineDelegatesImageValidation(t *testing.T) {
	workspace := t.TempDir()
	tool := NewMessageTool()
	tool.ConfigureLocalMedia(workspace, true, 100, nil)
	called := false
	ctx := toolshared.WithInlineImages(context.Background(), func(_ context.Context, paths []string) ([]string, error) {
		called = true
		if len(paths) != 1 || !strings.HasSuffix(paths[0], "missing.png") {
			t.Fatalf("paths = %v", paths)
		}
		return nil, errors.New("private/path: invalid or oversized image")
	})
	result := tool.Execute(
		ctx,
		map[string]any{"purpose": "inline", "media": []any{map[string]any{"path": "missing.png"}}},
	)
	if !result.IsError || !called || strings.Contains(result.ForLLM, "private/path") {
		t.Fatalf("result=%+v called=%v", result, called)
	}
}
