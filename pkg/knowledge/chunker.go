package knowledge

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// DefaultChunkMaxRunes is the target upper bound for one chunk.
	DefaultChunkMaxRunes = 700
	// DefaultChunkMinRunes is the minimum preferred chunk size before merging.
	DefaultChunkMinRunes = 80
	// DefaultChunkOverlapRunes controls trailing overlap carried across split chunks.
	DefaultChunkOverlapRunes = 80
	// DefaultChunkMaxChunks caps chunks produced from a single document.
	DefaultChunkMaxChunks = 500

	maxHeadingRunes = 120
)

var (
	markdownHeadingRe = regexp.MustCompile(`^(#{1,6})\s+(.+?)\s*$`)
	sectionMarkerRe   = regexp.MustCompile(`^===\s*(.+?)\s*===$`)
)

// ChunkOptions configures structural text chunking.
type ChunkOptions struct {
	MaxRunes     int `json:"max_runes"`
	MinRunes     int `json:"min_runes"`
	OverlapRunes int `json:"overlap_runes"`
	MaxChunks    int `json:"max_chunks"`
}

// DefaultChunkOptions returns the default chunker parameters.
func DefaultChunkOptions() ChunkOptions {
	return ChunkOptions{
		MaxRunes:     DefaultChunkMaxRunes,
		MinRunes:     DefaultChunkMinRunes,
		OverlapRunes: DefaultChunkOverlapRunes,
		MaxChunks:    DefaultChunkMaxChunks,
	}
}

func (o ChunkOptions) normalized() ChunkOptions {
	if o.MaxRunes <= 0 {
		o.MaxRunes = DefaultChunkMaxRunes
	}
	if o.MinRunes < 0 {
		o.MinRunes = DefaultChunkMinRunes
	}
	if o.MinRunes >= o.MaxRunes {
		o.MinRunes = o.MaxRunes / 4
	}
	if o.OverlapRunes < 0 {
		o.OverlapRunes = 0
	}
	if o.OverlapRunes >= o.MaxRunes/2 {
		o.OverlapRunes = o.MaxRunes / 4
	}
	if o.MaxChunks <= 0 {
		o.MaxChunks = DefaultChunkMaxChunks
	}
	return o
}

// Chunk is one indexed segment produced from a document.
type Chunk struct {
	Index         int    `json:"index"`
	Heading       string `json:"heading"`
	Text          string `json:"text"`
	ContentHash   string `json:"content_hash"`
	TokenEstimate int    `json:"token_estimate"`
}

type textSection struct {
	heading    string
	paragraphs []string
}

// ChunkText splits text along Markdown headings, Office sheet/slide markers,
// and blank-line paragraph boundaries while preserving heading context.
func ChunkText(text string, opts ChunkOptions) []Chunk {
	opts = opts.normalized()
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	if strings.TrimSpace(text) == "" {
		return nil
	}

	sections := splitIntoSections(text)
	var out []Chunk

	for _, sec := range sections {
		if len(out) >= opts.MaxChunks {
			break
		}
		parts := packSection(sec.paragraphs, opts)
		for _, part := range parts {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			// Merge a very short trailing chunk into the previous chunk in the same section.
			if len(out) > 0 &&
				out[len(out)-1].Heading == sec.heading &&
				utf8.RuneCountInString(part) < opts.MinRunes &&
				utf8.RuneCountInString(
					out[len(out)-1].Text,
				)+utf8.RuneCountInString(
					part,
				)+2 <= opts.MaxRunes+opts.MinRunes {
				merged := out[len(out)-1].Text + "\n\n" + part
				out[len(out)-1].Text = merged
				out[len(out)-1].ContentHash = hashContent(sec.heading + "\n" + merged)
				out[len(out)-1].TokenEstimate = estimateTokens(merged)
				continue
			}
			if len(out) >= opts.MaxChunks {
				break
			}
			out = append(out, Chunk{
				Index:         len(out),
				Heading:       sec.heading,
				Text:          part,
				ContentHash:   hashContent(sec.heading + "\n" + part),
				TokenEstimate: estimateTokens(part),
			})
		}
	}
	return out
}

func splitIntoSections(text string) []textSection {
	lines := strings.Split(text, "\n")
	var sections []textSection
	var currentHeading string
	var paraLines []string
	var curParas []string
	var headingStack []string
	inCodeFence := false

	flushPara := func() {
		if len(paraLines) == 0 {
			return
		}
		p := strings.TrimSpace(strings.Join(paraLines, "\n"))
		paraLines = paraLines[:0]
		if p != "" {
			curParas = append(curParas, p)
		}
	}
	flushSection := func() {
		flushPara()
		if len(curParas) > 0 {
			sections = append(sections, textSection{
				heading:    currentHeading,
				paragraphs: curParas,
			})
			curParas = nil
		}
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inCodeFence = !inCodeFence
			paraLines = append(paraLines, line)
			continue
		}

		if !inCodeFence {
			if m := sectionMarkerRe.FindStringSubmatch(trimmed); m != nil {
				flushSection()
				headingStack = nil
				currentHeading = truncateRunes(strings.TrimSpace(m[1]), maxHeadingRunes)
				continue
			}
			if m := markdownHeadingRe.FindStringSubmatch(trimmed); m != nil {
				flushSection()
				level := len(m[1])
				title := strings.TrimSpace(m[2])
				if level-1 < len(headingStack) {
					headingStack = headingStack[:level-1]
				}
				headingStack = append(headingStack, title)
				currentHeading = truncateRunes(strings.Join(headingStack, " > "), maxHeadingRunes)
				continue
			}
			if trimmed == "" {
				flushPara()
				continue
			}
		}

		paraLines = append(paraLines, line)
	}
	flushSection()
	return sections
}

func packSection(paragraphs []string, opts ChunkOptions) []string {
	var chunks []string
	var cur strings.Builder
	curRunes := 0

	flush := func() {
		if cur.Len() == 0 {
			return
		}
		s := strings.TrimSpace(cur.String())
		cur.Reset()
		curRunes = 0
		if s != "" {
			chunks = append(chunks, s)
		}
	}

	for _, para := range paragraphs {
		pRunes := utf8.RuneCountInString(para)
		if pRunes > opts.MaxRunes {
			flush()
			chunks = append(chunks, splitLongParagraph(para, opts.MaxRunes, opts.OverlapRunes)...)
			continue
		}
		sepLen := 0
		if curRunes > 0 {
			sepLen = 2
		}
		if curRunes+sepLen+pRunes > opts.MaxRunes && curRunes > 0 {
			prev := cur.String()
			flush()
			if opts.OverlapRunes > 0 {
				overlap := tailRunes(prev, opts.OverlapRunes)
				if overlap != "" && utf8.RuneCountInString(overlap)+2+pRunes <= opts.MaxRunes {
					cur.WriteString(overlap)
					cur.WriteString("\n\n")
					curRunes = utf8.RuneCountInString(overlap) + 2
				}
			}
		}
		if curRunes > 0 && !strings.HasSuffix(cur.String(), "\n\n") {
			cur.WriteString("\n\n")
			curRunes += 2
		}
		cur.WriteString(para)
		curRunes += pRunes
	}
	flush()
	return chunks
}

func splitLongParagraph(para string, maxRunes, overlapRunes int) []string {
	runes := []rune(para)
	if len(runes) <= maxRunes {
		return []string{para}
	}
	var out []string
	step := maxRunes - overlapRunes
	if step <= 0 {
		step = maxRunes
	}
	for start := 0; start < len(runes); {
		end := start + maxRunes
		if end >= len(runes) {
			piece := strings.TrimSpace(string(runes[start:]))
			if piece != "" {
				out = append(out, piece)
			}
			break
		}
		// Prefer splitting at a natural boundary in the last 30% of the window.
		splitAt := findSplitPoint(runes, start+maxRunes*7/10, end)
		piece := strings.TrimSpace(string(runes[start:splitAt]))
		if piece != "" {
			out = append(out, piece)
		}
		next := splitAt - overlapRunes
		if next <= start {
			next = splitAt
		}
		if next <= start {
			next = start + step
		}
		start = next
	}
	return out
}

func findSplitPoint(runes []rune, minIdx, maxIdx int) int {
	for i := maxIdx; i > minIdx; i-- {
		switch runes[i-1] {
		case '\n', '。', '！', '？', '；', '.', '!', '?', ';':
			return i
		}
	}
	for i := maxIdx; i > minIdx; i-- {
		if unicode.IsSpace(runes[i-1]) {
			return i
		}
	}
	return maxIdx
}

func tailRunes(s string, n int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return strings.TrimSpace(string(runes[len(runes)-n:]))
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return strings.TrimSpace(string(runes[:maxRunes]))
}

func normalizeText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		if r >= 0xFF01 && r <= 0xFF5E {
			r -= 0xFEE0
		}
		b.WriteRune(r)
	}
	return b.String()
}

func hashContent(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func hashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func estimateTokens(text string) int {
	if strings.TrimSpace(text) == "" {
		return 0
	}
	var cjk, other int
	for _, r := range text {
		if r >= 0x2E80 && r <= 0x9FFF || r >= 0xF900 && r <= 0xFAFF || r >= 0xFF00 && r <= 0xFFEF {
			cjk++
		} else if !unicode.IsSpace(r) {
			other++
		}
	}
	est := cjk + (other+3)/4
	if est < 1 {
		return 1
	}
	return est
}

func bigrams(s string) map[string]struct{} {
	runes := []rune(s)
	out := make(map[string]struct{}, len(runes))
	if len(runes) < 2 {
		if len(runes) == 1 {
			out[string(runes[0])] = struct{}{}
		}
		return out
	}
	for i := 0; i+1 < len(runes); i++ {
		out[string(runes[i:i+2])] = struct{}{}
	}
	return out
}

func jaccardBigrams(a, b string) float64 {
	if a == "" || b == "" {
		return 0
	}
	if a == b {
		return 1
	}
	sa, sb := bigrams(a), bigrams(b)
	if len(sa) == 0 || len(sb) == 0 {
		return 0
	}
	inter := 0
	for k := range sa {
		if _, ok := sb[k]; ok {
			inter++
		}
	}
	union := len(sa) + len(sb) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}
