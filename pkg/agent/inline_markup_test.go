package agent

import (
	"reflect"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
)

func TestInlinePartsOrderAndSnapshots(t *testing.T) {
	data := []byte{1, 2, 3}
	text := "before ![趋势](pico-inline:imgABC123) middle ![](pico-inline:img1) ![again](pico-inline:imgABC123) after"
	got := inlineParts(text, map[string][]byte{"imgABC123": data})
	want := []bus.InlinePart{
		{Markdown: "before "},
		{ID: "imgABC123", Caption: "趋势", Data: data},
		{Markdown: " middle "},
		{ID: "img1", Caption: "图片"},
		{Markdown: " "},
		{ID: "imgABC123", Caption: "again", Data: data},
		{Markdown: " after"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parts = %#v; want %#v", got, want)
	}
	if got := inlineCaptions(text, true); got != "before 趋势 middle 图片 again after" {
		t.Fatalf("captions = %q", got)
	}
}

func TestInlineMarkupLeavesCodeEscapesAndOtherResourcesLiteral(t *testing.T) {
	text := "`![inline](pico-inline:img1)`\n" +
		"````go\n![fenced](pico-inline:img1)\n```\n![still fenced](pico-inline:img1)\n````\n" +
		"~~~\n![tilde](pico-inline:img1)\n~~~\n" +
		"\\![escaped](pico-inline:img1) ![url](https://example.com/a.png) " +
		"![path](/tmp/a.png) ![file](file:///tmp/a.png) " +
		"![ok](pico-inline:img1)"
	marker := "![ok](pico-inline:img1)"
	prefix := strings.TrimSuffix(text, marker)
	want := []bus.InlinePart{{Markdown: prefix}, {ID: "img1", Caption: "ok", Data: []byte{7}}}
	if got := inlineParts(text, map[string][]byte{"img1": {7}, "/tmp/a.png": {8}}); !reflect.DeepEqual(got, want) {
		t.Fatalf("parts = %#v; want %#v", got, want)
	}
	if got := inlineCaptions(text, true); got != prefix+"ok" {
		t.Fatalf("captions = %q", got)
	}
}

func TestInlineMalformedDestinationDegrades(t *testing.T) {
	text := "![bad](pico-inline:img-1)"
	parts := inlineParts(text, map[string][]byte{"img-1": {7}})
	if len(parts) != 1 || parts[0].ID == "" || parts[0].Data != nil || inlineCaptions(text, true) != "bad" {
		t.Fatalf("malformed marker resolved or exposed its destination: %v", parts)
	}
}

func TestInlineCaptionsStreamingPrefixes(t *testing.T) {
	marker := "![趋势](pico-inline:imgABC123)"
	for i := 1; i < len(marker); i++ {
		input := "prefix " + marker[:i]
		if got := inlineCaptions(input, false); got != "prefix " {
			t.Errorf("prefix %q: got %q", marker[:i], got)
		}
	}
	if got := inlineCaptions("prefix "+marker+" suffix", false); got != "prefix 趋势 suffix" {
		t.Fatalf("complete frame = %q", got)
	}
	if got := inlineCaptions("prefix ![趋势](pico-inline:imgABC", true); got != "prefix 趋势" {
		t.Fatalf("unfinished final = %q", got)
	}
	if got := inlineCaptions("prefix ![](pico-inline:img1", true); got != "prefix 图片" {
		t.Fatalf("empty unfinished caption = %q", got)
	}
	if got := inlineCaptions("![web](https://example.org/x)", false); got != "![web](https://example.org/x)" {
		t.Fatalf("ordinary image = %q", got)
	}
}

func TestInlineMarkupMarkdownBoundaries(t *testing.T) {
	text := "``a ` ![code](pico-inline:img1) ` b`` " +
		"![bracket \\] caption](pico-inline:img2) " +
		"\\\\![active](pico-inline:img1)"
	want := []bus.InlinePart{
		{Markdown: "``a ` ![code](pico-inline:img1) ` b`` "},
		{ID: "img2", Caption: "bracket \\] caption"},
		{Markdown: " \\\\"},
		{ID: "img1", Caption: "active"},
	}
	if got := inlineParts(text, nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("parts = %#v; want %#v", got, want)
	}
}
