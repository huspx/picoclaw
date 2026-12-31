package tools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	toolshared "github.com/sipeed/picoclaw/pkg/tools/shared"
)

func TestExecInlineOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell syntax is Unix-specific")
	}
	workspace := t.TempDir()
	dir := filepath.Join(workspace, "media", "inline-test")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "old.png"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	tool, err := NewExecTool(workspace, false)
	if err != nil {
		t.Fatal(err)
	}
	var recorded []string
	base := WithToolChatKind(WithToolContext(context.Background(), "pico", "session-1"), "private")
	ctx := toolshared.WithInlineOutput(base, dir, func(path string) { recorded = append(recorded, path) })
	result := tool.Execute(
		ctx,
		map[string]any{
			"action":  "run",
			"command": `printf new > "$PICOCLAW_INLINE_DIR/new.png"; printf changed > "$PICOCLAW_INLINE_DIR/old.png"; mkdir "$PICOCLAW_INLINE_DIR/sub"; printf nested > "$PICOCLAW_INLINE_DIR/sub/nested.png"; ln -s old.png "$PICOCLAW_INLINE_DIR/link.png"`,
		},
	)
	if result.IsError {
		t.Fatal(result.ForLLM)
	}
	if len(recorded) != 1 || recorded[0] != filepath.Join(dir, "new.png") {
		t.Fatalf("recorded: %v", recorded)
	}
	if !strings.Contains(result.ForLLM, "media/inline-test/new.png") || strings.Contains(result.ForLLM, dir) ||
		strings.Contains(result.ForLLM, "link.png") ||
		strings.Contains(result.ForLLM, "old.png") {
		t.Fatalf("result: %s", result.ForLLM)
	}
}

func TestExecInlineOutputOnlyAfterSuccess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell syntax is Unix-specific")
	}
	workspace := t.TempDir()
	dir := filepath.Join(workspace, "inline")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	tool, err := NewExecTool(workspace, false)
	if err != nil {
		t.Fatal(err)
	}
	called := false
	base := WithToolChatKind(WithToolContext(context.Background(), "pico", "session-1"), "private")
	ctx := toolshared.WithInlineOutput(base, dir, func(string) { called = true })
	result := tool.Execute(
		ctx,
		map[string]any{"action": "run", "command": `printf image > "$PICOCLAW_INLINE_DIR/failed.png"; exit 1`},
	)
	if !result.IsError || called {
		t.Fatalf("result=%+v called=%v", result, called)
	}
	cleared := toolshared.WithInlineOutput(ctx, "", nil)
	if gotDir, record := toolshared.InlineOutput(cleared); gotDir != "" || record != nil {
		t.Fatal("output context was not cleared")
	}
	registerCtx := toolshared.WithInlineImages(
		context.Background(),
		func(context.Context, []string) ([]string, error) { return nil, nil },
	)
	if toolshared.InlineImages(toolshared.WithInlineImages(registerCtx, nil)) != nil {
		t.Fatal("registration context was not cleared")
	}
}
