//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

func encodeCardKit(p cardKitSnapshot, minimal bool) string {
	elements := make([]any, 0, 3)
	if !minimal && (p.tools > 0 || p.progress != "") {
		lines := make([]string, 0, len(p.steps)+2)
		if p.older > 0 {
			lines = append(lines, fmt.Sprintf("更早的操作 × %d", p.older))
		}
		for _, step := range p.steps {
			status := "正在"
			if step.done {
				status = "已"
			}
			if step.failed {
				status = "未完成："
			}
			line := status + step.label
			if step.count > 1 {
				line += fmt.Sprintf(" × %d", step.count)
			}
			lines = append(lines, line)
		}
		if p.progress != "" {
			lines = append(lines, "进度："+p.progress)
		}
		title := fmt.Sprintf("%d 轮推理 · %d 次工具 · %d 秒", p.rounds, p.tools, int64(p.elapsed.Seconds()))
		if p.tools == 0 {
			title = "执行进度"
		}
		elements = append(
			elements,
			map[string]any{
				"tag":      "collapsible_panel",
				"expanded": !p.final,
				"header": map[string]any{
					"title":          map[string]any{"tag": "plain_text", "content": title},
					"vertical_align": "center",
					"icon": map[string]any{
						"tag":   "standard_icon",
						"token": "down-small-ccm_outlined",
						"size":  "16px 16px",
						"color": "grey",
					},
					"icon_position":       "right",
					"icon_expanded_angle": -180,
				},
				"border":           map[string]any{"color": "grey", "corner_radius": "10px"},
				"vertical_spacing": "4px",
				"padding":          "12px 12px 8px 12px",
				"elements":         []any{map[string]any{"tag": "markdown", "content": strings.Join(lines, "\n")}},
			},
		)
	}
	text := p.text
	if p.reason == "stopped" {
		if text != "" {
			text += "\n\n"
		}
		text += "已停止。"
	} else if p.reason == "failed" {
		if text != "" {
			text += "\n\n"
		}
		text += "回答中断，请重试。"
	}
	// The progress label must be replaceable via CardElement.Content even
	// when the platform rejects a full layout update.
	if !p.final && text == "" {
		text = "正在整理回答…"
	}
	if len(p.inline) > 0 {
		for i, part := range p.inline {
			if part.key != "" && !minimal {
				elements = append(
					elements,
					map[string]any{
						"tag":     "img",
						"img_key": part.key,
						"alt":     map[string]any{"tag": "plain_text", "content": part.caption},
					},
				)
			} else {
				content := part.text
				if part.key != "" {
					content = part.caption
				}
				item := map[string]any{"tag": "markdown", "content": content}
				if i == 0 {
					item["element_id"] = cardKitAnswerID
				}
				elements = append(elements, item)
			}
		}
	} else {
		elements = append(elements, map[string]any{"tag": "markdown", "content": text, "element_id": cardKitAnswerID})
	}
	if p.reason == "handled" && text == "" && (minimal || (p.tools == 0 && p.progress == "")) {
		elements[0] = map[string]any{"tag": "markdown", "content": "已完成。"}
	}
	raw, _ := json.Marshal(
		map[string]any{
			"schema": "2.0",
			"config": map[string]any{"width_mode": "fill", "streaming_mode": !p.continuation},
			"body":   map[string]any{"elements": elements},
		},
	)
	return string(raw)
}

func cardKitPrefix(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	if end == 0 {
		return ""
	}
	// Prefer boundaries outside fenced blocks, then any newline for very long blocks.
	fence := false
	outsideParagraph, outsideLine := -1, -1
	for pos := 0; pos < end; {
		next := strings.IndexByte(text[pos:end], '\n')
		if next < 0 {
			break
		}
		next += pos
		line := strings.TrimSpace(text[pos:next])
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = !fence
		}
		if !fence {
			outsideLine = next + 1
			if line == "" {
				outsideParagraph = next + 1
			}
		}
		pos = next + 1
	}
	if outsideParagraph >= end/2 {
		end = outsideParagraph
	} else if outsideLine >= end/2 {
		end = outsideLine
	} else if i := strings.LastIndex(text[:end], "\n"); i >= end/2 {
		end = i + 1
	}
	return text[:end]
}

// Only the JSON-escaped text varies after removing the process panel.
func cardKitTrim(p cardKitSnapshot, suffix string) string {
	text := p.text
	p.text = suffix
	budget := cardKitBudget - len(encodeCardKit(p, true))
	lo, hi := 0, min(len(text), budget)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		for mid < len(text) && !utf8.RuneStart(text[mid]) {
			mid++
		}
		encoded, _ := json.Marshal(text[:mid])
		if len(encoded)-2 <= budget {
			lo = mid
		} else {
			_, size := utf8.DecodeLastRuneInString(text[:mid])
			hi = mid - size
		}
	}
	return text[:lo]
}

func cardKitFit(p cardKitSnapshot) (cardKitSnapshot, []string) {
	if len(p.text) <= cardKitBudget && len(encodeCardKit(p, false)) <= cardKitBudget {
		return p, nil
	}
	// The final write encodes the returned snapshot with the full layout.
	// Remove every panel trigger before budgeting the answer alone.
	p.steps, p.older, p.tools, p.progress = nil, 0, 0, ""
	if len(p.text) <= cardKitBudget && len(encodeCardKit(p, true)) <= cardKitBudget {
		return p, nil
	}
	const suffix = "\n\n（后续内容见下一条消息）"
	first := cardKitPrefix(p.text, len(cardKitTrim(p, suffix)))
	remaining := p.text[len(first):]
	p.text = first + suffix
	var parts []string
	for remaining != "" {
		part := cardKitPrefix(remaining, 12000)
		parts = append(parts, part)
		remaining = remaining[len(part):]
	}
	return p, parts
}
