package knowledge

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	defaultSearchTopK         = 8
	maxSearchTopK             = 50
	defaultCandidateLimit     = 64
	defaultMinSearchScore     = 0.12
	defaultSemanticMinSim     = 0.30
	defaultMMRLambda          = 0.75
	snippetMaxRunes           = 280
	likeFallbackTermRuneLimit = 40
)

// SearchRequest configures hybrid knowledge base search.
type SearchRequest struct {
	Query          string    `json:"query"`
	CollectionID   string    `json:"collection_id,omitempty"`
	IncludePrivate bool      `json:"include_private"`
	TopK           int       `json:"top_k,omitempty"`
	MinScore       float64   `json:"min_score,omitempty"`
	EmbeddingModel string    `json:"embedding_model,omitempty"`
	QueryVector    []float32 `json:"query_vector,omitempty"`
}

// SearchResult represents one ranked chunk returned from Search.
type SearchResult struct {
	ChunkID        string  `json:"chunk_id"`
	DocID          string  `json:"doc_id"`
	CollectionID   string  `json:"collection_id"`
	CollectionName string  `json:"collection_name"`
	Visibility     string  `json:"visibility"`
	Title          string  `json:"title"`
	SourcePath     string  `json:"source_path"`
	Heading        string  `json:"heading"`
	Snippet        string  `json:"snippet"`
	Score          float64 `json:"score"`
	ChunkIndex     int     `json:"chunk_index"`
	LexicalScore   float64 `json:"lexical_score"`
	SemanticScore  float64 `json:"semantic_score"`
}

type scoredChunk struct {
	chunkID        string
	docID          string
	collectionID   string
	collectionName string
	visibility     string
	title          string
	sourcePath     string
	heading        string
	text           string
	normalized     string
	chunkIndex     int
	lexicalScore   float64
	semanticScore  float64
	score          float64
	vector         []float32
}

// Search executes visibility-enforced hybrid retrieval combining FTS5 BM25,
// escaped LIKE fallback, optional zero-allocation BLOB cosine similarity,
// evidence score floor filtering, and MMR deduplication.
func (s *Store) Search(ctx context.Context, req SearchRequest) ([]SearchResult, error) {
	query := strings.TrimSpace(req.Query)
	if query == "" && len(req.QueryVector) == 0 {
		return []SearchResult{}, nil
	}

	topK := req.TopK
	if topK <= 0 {
		topK = defaultSearchTopK
	}
	if topK > maxSearchTopK {
		topK = maxSearchTopK
	}
	minScore := req.MinScore
	if minScore <= 0 {
		minScore = defaultMinSearchScore
	}
	candLimit := max(defaultCandidateLimit, topK*8)

	// Mandatory visibility pre-filter enforced in SQL so private rows never leak
	// even when a caller passes a private CollectionID with IncludePrivate=false.
	filterSQL, filterArgs := buildVisibilityFilter(req.CollectionID, req.IncludePrivate)

	candidates := make(map[string]*scoredChunk)
	queryNorm := normalizeText(query)

	if query != "" {
		matchQuery, likeTerms := buildFTSQuery(query)
		if s.fts.available && matchQuery != "" {
			if err := s.collectFTSCandidates(
				ctx,
				matchQuery,
				candLimit,
				filterSQL,
				filterArgs,
				queryNorm,
				candidates,
			); err != nil {
				return nil, err
			}
		}
		// Run LIKE fallback for short (<3 rune) queries under trigram, non-trigram
		// tokenizers, or whenever FTS recall is thin.
		if len(candidates) < topK || !s.fts.available || s.fts.tokenizer != "trigram" {
			for _, term := range likeTerms {
				if err := s.collectLikeCandidates(
					ctx,
					term,
					candLimit,
					filterSQL,
					filterArgs,
					queryNorm,
					candidates,
				); err != nil {
					return nil, err
				}
			}
		}
	}

	hasSemantic := len(req.QueryVector) > 0 && strings.TrimSpace(req.EmbeddingModel) != ""
	if hasSemantic {
		semFloor := defaultSemanticMinSim
		if req.MinScore > 0 && req.MinScore < semFloor {
			semFloor = req.MinScore
		}
		if err := s.collectSemanticCandidates(
			ctx,
			req.EmbeddingModel,
			req.QueryVector,
			semFloor,
			filterSQL,
			filterArgs,
			candidates,
		); err != nil {
			return nil, err
		}
	}

	if len(candidates) == 0 {
		return []SearchResult{}, nil
	}

	lexWeight, semWeight := fusionWeights(query, hasSemantic)
	ranked := make([]*scoredChunk, 0, len(candidates))
	for _, c := range candidates {
		if hasSemantic {
			c.score = lexWeight*c.lexicalScore + semWeight*c.semanticScore
		} else {
			c.score = c.lexicalScore
		}
		if c.score < minScore {
			continue
		}
		ranked = append(ranked, c)
	}
	if len(ranked) == 0 {
		return []SearchResult{}, nil
	}

	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].chunkID < ranked[j].chunkID
	})

	selected := applyMMRChunks(ranked, defaultMMRLambda, topK)
	results := make([]SearchResult, len(selected))
	for i, c := range selected {
		results[i] = SearchResult{
			ChunkID:        c.chunkID,
			DocID:          c.docID,
			CollectionID:   c.collectionID,
			CollectionName: c.collectionName,
			Visibility:     c.visibility,
			Title:          c.title,
			SourcePath:     c.sourcePath,
			Heading:        c.heading,
			Snippet:        buildSnippet(c.text, query),
			Score:          roundScore(c.score),
			ChunkIndex:     c.chunkIndex,
			LexicalScore:   roundScore(c.lexicalScore),
			SemanticScore:  roundScore(c.semanticScore),
		}
	}
	return results, nil
}

func buildVisibilityFilter(collectionID string, includePrivate bool) (string, []any) {
	var conds []string
	var args []any
	if !includePrivate {
		conds = append(conds, "c.visibility = ?")
		args = append(args, VisibilityShared)
	}
	if id := strings.TrimSpace(collectionID); id != "" {
		conds = append(conds, "d.collection_id = ?")
		args = append(args, id)
	}
	return strings.Join(conds, " AND "), args
}

func buildFTSQuery(q string) (match string, likeTerms []string) {
	q = strings.TrimSpace(strings.NewReplacer(`"`, " ", `'`, " ").Replace(q))
	n := utf8.RuneCountInString(q)
	if n == 0 {
		return "", nil
	}
	if n < 3 {
		return "", []string{q}
	}
	term := q
	if n > likeFallbackTermRuneLimit {
		term = string([]rune(q)[:likeFallbackTermRuneLimit])
	}
	return `"` + q + `"`, []string{term}
}

func escapeLikePattern(term string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(term)
}

func (s *Store) collectFTSCandidates(
	ctx context.Context,
	matchQuery string,
	limit int,
	filterSQL string,
	filterArgs []any,
	queryNorm string,
	candidates map[string]*scoredChunk,
) error {
	where := `kb_chunks_fts MATCH ?`
	if filterSQL != "" {
		where += ` AND ` + filterSQL
	}
	args := make([]any, 0, len(filterArgs)+2)
	args = append(args, matchQuery)
	args = append(args, filterArgs...)
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, `
		SELECT ch.id, ch.doc_id, d.collection_id, c.name, c.visibility,
		       d.title, d.source_path, ch.heading, ch.text, ch.chunk_index,
		       bm25(kb_chunks_fts)
		FROM kb_chunks_fts f
		JOIN kb_chunks ch ON ch.id = f.chunk_id
		JOIN kb_documents d ON d.id = ch.doc_id
		JOIN kb_collections c ON c.id = d.collection_id
		WHERE `+where+`
		ORDER BY bm25(kb_chunks_fts)
		LIMIT ?`, args...)
	if err != nil {
		return fmt.Errorf("knowledge: fts search: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var c scoredChunk
		var bm25Val float64
		if err := rows.Scan(
			&c.chunkID, &c.docID, &c.collectionID, &c.collectionName, &c.visibility,
			&c.title, &c.sourcePath, &c.heading, &c.text, &c.chunkIndex, &bm25Val,
		); err != nil {
			return fmt.Errorf("knowledge: scan fts result: %w", err)
		}
		bm25Pos := -bm25Val
		if bm25Pos < 0 {
			bm25Pos = 0
		}
		bm25Norm := bm25Pos / (bm25Pos + 1.0)
		lex := max(bm25Norm, lexicalChunkScore(c.title, c.heading, c.text, queryNorm))
		mergeLexicalCandidate(candidates, &c, lex)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("knowledge: iterate fts results: %w", err)
	}
	return nil
}

func (s *Store) collectLikeCandidates(
	ctx context.Context,
	term string,
	limit int,
	filterSQL string,
	filterArgs []any,
	queryNorm string,
	candidates map[string]*scoredChunk,
) error {
	term = strings.TrimSpace(term)
	if term == "" {
		return nil
	}
	like := "%" + escapeLikePattern(term) + "%"
	where := `(ch.text LIKE ? ESCAPE '\' OR ch.heading LIKE ? ESCAPE '\' OR d.title LIKE ? ESCAPE '\')`
	if filterSQL != "" {
		where += ` AND ` + filterSQL
	}
	args := make([]any, 0, len(filterArgs)+4)
	args = append(args, like, like, like)
	args = append(args, filterArgs...)
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, `
		SELECT ch.id, ch.doc_id, d.collection_id, c.name, c.visibility,
		       d.title, d.source_path, ch.heading, ch.text, ch.chunk_index
		FROM kb_chunks ch
		JOIN kb_documents d ON d.id = ch.doc_id
		JOIN kb_collections c ON c.id = d.collection_id
		WHERE `+where+`
		ORDER BY d.updated_at DESC, ch.chunk_index ASC
		LIMIT ?`, args...)
	if err != nil {
		return fmt.Errorf("knowledge: like search: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var c scoredChunk
		if err := rows.Scan(
			&c.chunkID, &c.docID, &c.collectionID, &c.collectionName, &c.visibility,
			&c.title, &c.sourcePath, &c.heading, &c.text, &c.chunkIndex,
		); err != nil {
			return fmt.Errorf("knowledge: scan like result: %w", err)
		}
		lex := lexicalChunkScore(c.title, c.heading, c.text, queryNorm)
		mergeLexicalCandidate(candidates, &c, lex)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("knowledge: iterate like results: %w", err)
	}
	return nil
}

func mergeLexicalCandidate(candidates map[string]*scoredChunk, item *scoredChunk, lex float64) {
	if existing, ok := candidates[item.chunkID]; ok {
		if lex > existing.lexicalScore {
			existing.lexicalScore = lex
		}
		return
	}
	item.lexicalScore = lex
	item.normalized = normalizeText(item.heading + " " + item.text)
	candidates[item.chunkID] = item
}

func (s *Store) collectSemanticCandidates(
	ctx context.Context,
	model string,
	queryVec []float32,
	semFloor float64,
	filterSQL string,
	filterArgs []any,
	candidates map[string]*scoredChunk,
) error {
	queryNorm := vectorNorm(queryVec)
	if queryNorm == 0 {
		return nil
	}
	where := `e.model = ? AND e.content_hash = ch.content_hash`
	if filterSQL != "" {
		where += ` AND ` + filterSQL
	}
	args := make([]any, 0, len(filterArgs)+1)
	args = append(args, model)
	args = append(args, filterArgs...)

	rows, err := s.db.QueryContext(ctx, `
		SELECT ch.id, ch.doc_id, d.collection_id, c.name, c.visibility,
		       d.title, d.source_path, ch.heading, ch.text, ch.chunk_index, e.vector
		FROM kb_chunk_embeddings e
		JOIN kb_chunks ch ON ch.id = e.chunk_id
		JOIN kb_documents d ON d.id = ch.doc_id
		JOIN kb_collections c ON c.id = d.collection_id
		WHERE `+where, args...)
	if err != nil {
		return fmt.Errorf("knowledge: semantic search: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var c scoredChunk
		var blob []byte
		if err := rows.Scan(
			&c.chunkID, &c.docID, &c.collectionID, &c.collectionName, &c.visibility,
			&c.title, &c.sourcePath, &c.heading, &c.text, &c.chunkIndex, &blob,
		); err != nil {
			return fmt.Errorf("knowledge: scan semantic result: %w", err)
		}
		sim := cosineSimilarityBlob(queryVec, queryNorm, blob)
		if existing, ok := candidates[c.chunkID]; ok {
			if sim > existing.semanticScore {
				existing.semanticScore = sim
			}
			if len(existing.vector) == 0 && len(blob) == len(queryVec)*4 {
				existing.vector = decodeVector(blob)
			}
			continue
		}
		if sim < semFloor {
			continue
		}
		c.semanticScore = sim
		c.normalized = normalizeText(c.heading + " " + c.text)
		c.vector = decodeVector(blob)
		candidates[c.chunkID] = &c
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("knowledge: iterate semantic results: %w", err)
	}
	return nil
}

func fusionWeights(query string, hasSemantic bool) (lexWeight, semWeight float64) {
	if !hasSemantic {
		return 1.0, 0.0
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return 0.0, 1.0
	}
	runeCount := utf8.RuneCountInString(q)
	lower := strings.ToLower(q)
	hasQuestion := strings.ContainsAny(q, "?？") ||
		strings.Contains(lower, "为什么") ||
		strings.Contains(lower, "怎么") ||
		strings.Contains(lower, "如何") ||
		strings.Contains(lower, "什么时候") ||
		strings.Contains(lower, "是否") ||
		strings.Contains(lower, "吗")
	if hasQuestion || runeCount >= 12 {
		return 0.30, 0.70
	}
	if runeCount <= 6 && !strings.ContainsAny(q, " \t\n") {
		return 0.65, 0.35
	}
	return 0.45, 0.55
}

func lexicalChunkScore(title, heading, text, queryNorm string) float64 {
	if queryNorm == "" {
		return 0
	}
	headingNorm := normalizeText(heading)
	titleNorm := normalizeText(title)
	switch {
	case headingNorm != "" && headingNorm == queryNorm:
		return 0.95
	case titleNorm != "" && titleNorm == queryNorm:
		return 0.90
	case headingNorm != "" && strings.Contains(headingNorm, queryNorm):
		return 0.80
	case titleNorm != "" && strings.Contains(titleNorm, queryNorm):
		return 0.75
	}
	textNorm := normalizeText(text)
	tf := strings.Count(textNorm, queryNorm)
	if tf == 0 {
		return jaccardBigrams(queryNorm, textNorm) * 0.8
	}
	score := 0.35 + float64(min(tf, 4))*0.08
	if score > 0.78 {
		score = 0.78
	}
	return score
}

func applyMMRChunks(in []*scoredChunk, lambda float64, topK int) []*scoredChunk {
	if len(in) == 0 || topK <= 0 {
		return nil
	}
	if len(in) <= 2 || lambda <= 0 || lambda > 1 {
		if len(in) > topK {
			return in[:topK]
		}
		return in
	}
	if topK > len(in) {
		topK = len(in)
	}

	n := len(in)
	used := make([]bool, n)
	maxSim := make([]float64, n)
	selected := make([]*scoredChunk, 0, topK)

	for len(selected) < topK {
		bestIdx := -1
		bestVal := -1.0e9
		for i := 0; i < n; i++ {
			if used[i] {
				continue
			}
			val := lambda*in[i].score - (1-lambda)*maxSim[i]
			if bestIdx < 0 || val > bestVal {
				bestVal = val
				bestIdx = i
			}
		}
		if bestIdx < 0 {
			break
		}
		used[bestIdx] = true
		picked := in[bestIdx]
		selected = append(selected, picked)
		for i := 0; i < n; i++ {
			if used[i] {
				continue
			}
			if sim := chunkSimilarity(in[i], picked); sim > maxSim[i] {
				maxSim[i] = sim
			}
		}
	}
	return selected
}

func chunkSimilarity(a, b *scoredChunk) float64 {
	if len(a.vector) > 0 && len(b.vector) == len(a.vector) {
		if sim := cosineSimilarity(a.vector, b.vector); sim > 0 {
			return sim
		}
		return 0
	}
	return jaccardBigrams(a.normalized, b.normalized)
}

func buildSnippet(text, query string) string {
	clean := strings.TrimSpace(text)
	runes := []rune(clean)
	if len(runes) <= snippetMaxRunes {
		return clean
	}
	matchIdx := -1
	q := strings.TrimSpace(query)
	if q != "" {
		lowerText := strings.ToLower(clean)
		lowerQ := strings.ToLower(q)
		if byteIdx := strings.Index(lowerText, lowerQ); byteIdx >= 0 {
			matchIdx = utf8.RuneCountInString(lowerText[:byteIdx])
		}
	}
	if matchIdx < 0 {
		return strings.TrimSpace(string(runes[:snippetMaxRunes])) + "..."
	}
	start := max(0, matchIdx-snippetMaxRunes/3)
	end := min(len(runes), start+snippetMaxRunes)
	if end-start < snippetMaxRunes && start > 0 {
		start = max(0, end-snippetMaxRunes)
	}
	snippet := strings.TrimSpace(string(runes[start:end]))
	if start > 0 {
		snippet = "..." + snippet
	}
	if end < len(runes) {
		snippet += "..."
	}
	return snippet
}

func roundScore(v float64) float64 {
	return math.Round(v*10000) / 10000
}
