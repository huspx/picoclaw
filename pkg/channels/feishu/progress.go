//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"fmt"
	"html"
	"strings"
	"unicode"

	"github.com/sipeed/picoclaw/pkg/bus"
)

// Each surface updates its own state under its existing lock. Only card and
// live keep a history of adjacent steps, so messages need no history buffer.
type progressState struct {
	progress      string
	rounds, tools int
}

func (p *progressState) updateSummary(raw string) bool {
	if raw == "" {
		return false
	}
	summary := progressText(raw)
	if summary == p.progress {
		return false
	}
	p.progress = summary
	return true
}

func (p *progressState) recordActivity(stage bus.StreamStage) {
	p.rounds = max(p.rounds, stage.Round)
	if stage.Tool != "" && !stage.Done {
		p.tools++
	}
}

type progressStep struct {
	label        string
	count        int
	done, failed bool
}

func (step progressStep) text() string {
	status := "正在"
	if step.failed {
		status = "未完成："
	} else if step.done {
		status = "已"
	}
	text := status + step.label
	if step.count > 1 {
		text += fmt.Sprintf(" × %d", step.count)
	}
	return text
}

// progressText keeps a public progress summary short, single-line and inert in Markdown.
func progressText(text string) string {
	const maxRunes = 80
	var clean strings.Builder
	count := 0
	space := false
	for _, r := range text {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			space = clean.Len() > 0
			continue
		}
		if count == maxRunes {
			clean.WriteRune('…')
			break
		}
		if space {
			clean.WriteByte(' ')
			space = false
		}
		clean.WriteRune(r)
		count++
	}
	var escaped strings.Builder
	for _, r := range html.EscapeString(clean.String()) {
		if strings.ContainsRune(`\`+"`*_{}[]()#+-.!|~>", r) {
			escaped.WriteByte('\\')
		}
		escaped.WriteRune(r)
	}
	return escaped.String()
}

func progressToolLabel(stage bus.StreamStage) string {
	if !stage.ShowTools {
		return "处理任务"
	}
	switch strings.ToLower(stage.Tool) {
	case "web_search", "knowledge_search", "web_fetch", "find_files", "search_files", "grep":
		return "检索资料"
	case "read_file", "list_dir", "read_office":
		return "读取资料"
	case "write_file", "edit_file", "append_file":
		return "更新内容"
	case "exec", "run_program":
		return "执行操作"
	default:
		return "处理任务"
	}
}
