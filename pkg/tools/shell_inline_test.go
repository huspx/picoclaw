package tools

import (
	"context"
	"fmt"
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
	ctx := toolshared.WithInlineOutput(base, toolshared.InlineOutput{Dir: dir, Record: func(path string) bool {
		if filepath.Ext(path) != ".png" {
			return false
		}
		recorded = append(recorded, path)
		return true
	}})
	result := tool.Execute(
		ctx,
		map[string]any{
			"action":  "run",
			"command": `for f in 01.csv 02.csv 03.json 04.txt 05.log; do printf junk > "$PICOCLAW_INLINE_DIR/$f"; done; printf new > "$PICOCLAW_INLINE_DIR/new.png"; printf changed > "$PICOCLAW_INLINE_DIR/old.png"; mkdir "$PICOCLAW_INLINE_DIR/sub"; printf nested > "$PICOCLAW_INLINE_DIR/sub/nested.png"; ln -s old.png "$PICOCLAW_INLINE_DIR/link.png"`,
		},
	)
	if result.IsError {
		t.Fatal(result.ForLLM)
	}
	if len(recorded) != 1 || recorded[0] != filepath.Join(dir, "new.png") {
		t.Fatalf("recorded: %v", recorded)
	}
	if !strings.Contains(result.ForLLM, "media/inline-test/new.png") || strings.Contains(result.ForLLM, dir) ||
		strings.Contains(result.ForLLM, ".csv") || strings.Contains(result.ForLLM, ".log") ||
		strings.Contains(result.ForLLM, "link.png") ||
		strings.Contains(result.ForLLM, "old.png") {
		t.Fatalf("result: %s", result.ForLLM)
	}
}

func TestExecInlineBoundedDirectory(t *testing.T) {
	dir := t.TempDir()
	for i := range inlineScanLimit {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprint(i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if entries, err := inlineDirectoryEntries(dir); err != nil || len(entries) != inlineScanLimit {
		t.Fatalf("at limit: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "extra"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if entries, err := inlineDirectoryEntries(dir); err == nil || len(entries) != 0 {
		t.Fatal("oversized directory returned partial candidates")
	}
}

func TestExecInlineUnavailableDoesNotLaunch(t *testing.T) {
	workspace := t.TempDir()
	tool, err := NewExecTool(workspace, false)
	if err != nil {
		t.Fatal(err)
	}
	base := WithToolChatKind(WithToolContext(t.Context(), "office", "session-1"), "private")
	ordinary := tool.Execute(base, map[string]any{"action": "run", "command": `echo PICOCLAW_INLINE_DIR`})
	if ordinary.IsError || !strings.Contains(ordinary.ForLLM, "PICOCLAW_INLINE_DIR") {
		t.Fatal("unrelated exec changed")
	}
	for _, reason := range []string{"inline image output unavailable for this delivery", "inline image quota exhausted", "cannot create the inline image output directory"} {
		ctx := toolshared.WithInlineOutput(base, toolshared.InlineOutput{Unavailable: reason})
		result := tool.Execute(ctx, map[string]any{"action": "run", "command": `echo "$PICOCLAW_INLINE_DIR" > started`})
		if !result.IsError || !strings.Contains(result.ForLLM, reason) {
			t.Fatalf("missing reason: %s", result.ForLLM)
		}
		if _, err := os.Stat(filepath.Join(workspace, "started")); !os.IsNotExist(err) {
			t.Fatalf("unexpected output: %v", err)
		}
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
	ctx := toolshared.WithInlineOutput(
		base,
		toolshared.InlineOutput{Dir: dir, Record: func(string) bool { called = true; return true }},
	)
	result := tool.Execute(
		ctx,
		map[string]any{"action": "run", "command": `printf image > "$PICOCLAW_INLINE_DIR/failed.png"; exit 1`},
	)
	if !result.IsError || called {
		t.Fatalf("result=%+v called=%v", result, called)
	}
	cleared := toolshared.WithInlineOutput(ctx, toolshared.InlineOutput{})
	if got := toolshared.InlineOutputFromContext(cleared); got.Dir != "" || got.Record != nil {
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
