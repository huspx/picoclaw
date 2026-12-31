package fstools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	toolshared "github.com/sipeed/picoclaw/pkg/tools/shared"
)

func TestReplyAttachmentsReadTools(t *testing.T) {
	workspace := t.TempDir()
	textPath := filepath.Join(workspace, "attachment.txt")
	officePath := filepath.Join(workspace, "attachment.xlsx")
	if err := os.WriteFile(textPath, []byte("reply text value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeSyntheticZip(t, officePath, map[string][]byte{
		"xl/worksheets/sheet1.xml": []byte(
			`<?xml version="1.0"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>Revenue</t></is></c><c r="B1"><v>12345</v></c></row></sheetData></worksheet>`,
		),
	})

	paths := map[string]string{"reply://text": textPath, "reply://sheet": officePath}
	ctx := toolshared.WithReplyAttachments(context.Background(), paths)
	delete(paths, "reply://text")
	readers := []struct {
		name string
		read func(context.Context, map[string]any) *ToolResult
		ref  string
		file string
		want string
	}{
		{
			"bytes",
			NewReadFileTool(workspace, true, MaxReadFileSize).Execute,
			"reply://text",
			"attachment.txt",
			"reply text value",
		},
		{
			"lines",
			NewReadFileLinesTool(workspace, true, MaxReadFileSize).Execute,
			"reply://text",
			"attachment.txt",
			"reply text value",
		},
		{"office", NewReadOfficeTool(workspace, true).Execute, "reply://sheet", "attachment.xlsx", "12345"},
	}
	for _, tc := range readers {
		t.Run(tc.name, func(t *testing.T) {
			for _, path := range []string{tc.ref, tc.file} {
				res := tc.read(ctx, map[string]any{"path": path})
				if res.IsError || !strings.Contains(res.ForLLM, tc.want) {
					t.Fatalf("read %q: %s", path, res.ForLLM)
				}
				if strings.Contains(res.ForLLM, workspace) {
					t.Fatalf("read leaked workspace path: %s", res.ForLLM)
				}
			}
			for name, otherCtx := range map[string]context.Context{
				"missing":        context.Background(),
				"next turn":      toolshared.WithReplyAttachments(ctx, nil),
				"different turn": toolshared.WithReplyAttachments(ctx, map[string]string{"reply://other": textPath}),
			} {
				res := tc.read(otherCtx, map[string]any{"path": tc.ref})
				if !res.IsError || strings.Contains(res.ForLLM, workspace) {
					t.Fatalf("%s: expected safe denial, got %s", name, res.ForLLM)
				}
			}
		})
	}
}

func TestReplyAttachmentsRespectPathAndTypeBoundaries(t *testing.T) {
	workspace := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.xlsx")
	if err := os.WriteFile(outside, []byte("outside secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(workspace, "link.xlsx")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	badType := filepath.Join(workspace, "wrong.txt")
	if err := os.WriteFile(badType, []byte("not an office document"), 0o600); err != nil {
		t.Fatal(err)
	}
	badArchive := filepath.Join(workspace, "invalid.xlsx")
	if err := os.WriteFile(badArchive, []byte("invalid archive"), 0o600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		fallbackDir := filepath.Join(workspace, "reply:")
		if err := os.Mkdir(fallbackDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(fallbackDir, "unknown"), []byte("fallback secret"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := toolshared.WithReplyAttachments(context.Background(), map[string]string{
		"reply://outside":   outside,
		"reply://link":      link,
		"reply://missing":   filepath.Join(workspace, "missing.xlsx"),
		"reply://relative":  "wrong.txt",
		"reply://wrongtype": badType,
		"reply://invalid":   badArchive,
		"reply://directory": workspace,
	})
	readers := []struct {
		name string
		read func(context.Context, map[string]any) *ToolResult
		refs []string
	}{
		{
			"bytes",
			NewReadFileTool(workspace, true, MaxReadFileSize).Execute,
			[]string{"reply://outside", "reply://link", "reply://missing", "reply://relative", "reply://unknown"},
		},
		{
			"lines",
			NewReadFileLinesTool(workspace, true, MaxReadFileSize).Execute,
			[]string{
				"reply://outside",
				"reply://link",
				"reply://missing",
				"reply://relative",
				"reply://unknown",
				"reply://directory",
			},
		},
		{
			"office",
			NewReadOfficeTool(workspace, true).Execute,
			[]string{
				"reply://outside",
				"reply://link",
				"reply://missing",
				"reply://relative",
				"reply://unknown",
				"reply://wrongtype",
				"reply://invalid",
			},
		},
	}
	for _, tc := range readers {
		t.Run(tc.name, func(t *testing.T) {
			for _, ref := range tc.refs {
				res := tc.read(ctx, map[string]any{"path": ref})
				if !res.IsError || strings.Contains(res.ForLLM, workspace) || strings.Contains(res.ForLLM, outside) ||
					strings.Contains(res.ForLLM, "outside secret") {
					t.Fatalf("%s: expected safe denial, got %s", ref, res.ForLLM)
				}
			}
		})
	}
	result := NewListDirTool(workspace, true).Execute(ctx, map[string]any{"path": "reply://directory"})
	if !result.IsError {
		t.Fatalf("list_dir must not resolve reply attachments: %s", result.ForLLM)
	}
}
