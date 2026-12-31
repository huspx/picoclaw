package agent

import (
	"strings"

	"github.com/sipeed/picoclaw/pkg/bus"
)

// inlineParts resolves only explicitly marked IDs against the current turn's snapshot.
func inlineParts(text string, images map[string][]byte) []bus.InlinePart {
	var parts []bus.InlinePart
	scanInline(text, true, func(markdown, id, caption string) {
		if id == "" {
			if markdown != "" {
				parts = append(parts, bus.InlinePart{Markdown: markdown})
			}
			return
		}
		parts = append(parts, bus.InlinePart{ID: id, Caption: caption, Data: images[id]})
	})
	return parts
}

// inlineCaptions removes resource IDs from complete markers and buffers a
// possible marker at the end of an intermediate streaming frame.
func inlineCaptions(text string, final bool) string {
	if !strings.Contains(text, "!") || (final && !strings.Contains(text, "pico-inline:")) {
		return text
	}
	var out strings.Builder
	out.Grow(len(text))
	scanInline(text, final, func(markdown, id, caption string) {
		if id != "" {
			out.WriteString(caption)
		} else {
			out.WriteString(markdown)
		}
	})
	return out.String()
}

// scanInline calls emit in source order. Code spans and fenced blocks are
// copied as literal Markdown; the scanner never interprets a resource path.
func scanInline(text string, final bool, emit func(markdown, id, caption string)) {
	start := 0
	var fence byte
	fenceLen := 0
	lineStart := true
	for i := 0; i < len(text); {
		if lineStart {
			j := i
			for j < len(text) && j-i < 3 && text[j] == ' ' {
				j++
			}
			if j < len(text) && (text[j] == '`' || text[j] == '~') {
				k := j
				for k < len(text) && text[k] == text[j] {
					k++
				}
				if k-j >= 3 {
					end := k
					for end < len(text) && text[end] != '\n' {
						end++
					}
					isFence := false
					if fence == 0 && (text[j] != '`' || !strings.ContainsRune(text[k:end], '`')) {
						fence, fenceLen = text[j], k-j
						isFence = true
					} else if fence == text[j] && k-j >= fenceLen && strings.Trim(text[k:end], " \t\r") == "" {
						fence = 0
						isFence = true
					}
					if isFence {
						i = end
						lineStart = false
						continue
					}
				}
			}
		}
		if text[i] == '\n' {
			i++
			lineStart = true
			continue
		}
		lineStart = false
		if fence != 0 {
			i++
			continue
		}
		if text[i] == '\\' && i+1 < len(text) {
			lineStart = text[i+1] == '\n'
			i += 2
			continue
		}
		if text[i] == '`' {
			end := i + 1
			for end < len(text) && text[end] == '`' {
				end++
			}
			// A code span closes only on a run of exactly the same length.
			for j := end; j < len(text); {
				next := strings.IndexByte(text[j:], '`')
				if next < 0 {
					break
				}
				j += next
				k := j + 1
				for k < len(text) && text[k] == '`' {
					k++
				}
				if k-j == end-i {
					end = k
					break
				}
				j = k
			}
			i = end
			continue
		}
		if text[i] != '!' {
			i++
			continue
		}
		end, id, caption, pending := inlineMarker(text, i)
		if pending {
			if !final {
				emit(text[start:i], "", "")
				return
			}
			// A recognized but unfinished destination must not persist an ID.
			if caption != "" {
				emit(text[start:i], "", "")
				emit("", "invalid", caption)
				return
			}
			emit(text[start:], "", "")
			return
		}
		if id == "" {
			i = end
			continue
		}
		emit(text[start:i], "", "")
		emit("", id, caption)
		i = end
		start = i
	}
	emit(text[start:], "", "")
}

// inlineMarker recognizes ![caption](pico-inline:ID), including a partial
// suffix so intermediate frames cannot leak an unfinished marker.
func inlineMarker(text string, start int) (end int, id, caption string, pending bool) {
	if start+1 == len(text) {
		return 0, "", "", true
	}
	if text[start+1] != '[' {
		return start + 1, "", "", false
	}
	i := start + 2
	depth := 1
	for i < len(text) && depth > 0 {
		switch text[i] {
		case '\\':
			if i+1 < len(text) {
				i += 2
				continue
			}
		case '[':
			depth++
		case ']':
			depth--
		}
		i++
	}
	if depth != 0 {
		return 0, "", "", true
	}
	caption = strings.TrimSpace(text[start+2 : i-1])
	if caption == "" {
		caption = "图片"
	}
	const prefix = "(pico-inline:"
	remaining := text[i:]
	if len(remaining) < len(prefix) {
		if strings.HasPrefix(prefix, remaining) {
			return 0, "", "", true
		}
		return i, "", "", false
	}
	if !strings.HasPrefix(remaining, prefix) {
		return i, "", "", false
	}
	i += len(prefix)
	idStart := i
	for i < len(text) && (text[i] >= 'a' && text[i] <= 'z' || text[i] >= 'A' && text[i] <= 'Z' || text[i] >= '0' && text[i] <= '9') {
		i++
	}
	if i == len(text) {
		return 0, "", caption, true
	}
	if i == idStart || text[i] != ')' {
		// Only consume a malformed token if it closes locally. Never borrow
		// a closing parenthesis from the next sentence, link or image.
		for j := i; j < len(text); j++ {
			c := text[j]
			if c == ')' {
				return j + 1, "invalid", caption, false
			}
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				break
			}
		}
		return i, "invalid", caption, false
	}
	return i + 1, text[idStart:i], caption, false
}
