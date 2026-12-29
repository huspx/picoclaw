package knowledge

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type mockEmbedder struct {
	fn    func(ctx context.Context, texts []string, model string) ([][]float32, error)
	calls int
}

func (m *mockEmbedder) Embed(ctx context.Context, texts []string, model string) ([][]float32, error) {
	m.calls++
	return m.fn(ctx, texts, model)
}

func writeZipFile(t *testing.T, dest string, files map[string][]byte) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	if err := os.WriteFile(dest, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write zip %s: %v", dest, err)
	}
}

func openTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	ws := t.TempDir()
	store, err := Open(context.Background(), ws, "")
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	t.Cleanup(func() {
		_ = store.Close()
	})
	return store, ws
}

func TestIngestAndSearch_MarkdownTXTAndGBK(t *testing.T) {
	store, ws := openTestStore(t)
	ctx := context.Background()

	mdPath := filepath.Join(ws, "guide.md")
	mdContent := strings.Join([]string{
		"# Deployment Guide",
		"## Database Setup",
		"Configure SQLite with WAL mode and foreign keys enabled for durability.",
		"## 中文章节",
		"这里记录了生日聚会的筹备清单和100%_raw配置示例。",
	}, "\n\n")
	if err := os.WriteFile(mdPath, []byte(mdContent), 0o600); err != nil {
		t.Fatalf("write md: %v", err)
	}
	if _, err := store.IngestFile(ctx, IngestOptions{
		Path:           mdPath,
		CollectionName: "shared-docs",
		Visibility:     VisibilityShared,
	}); err != nil {
		t.Fatalf("IngestFile(md) error: %v", err)
	}

	txtPath := filepath.Join(ws, "notes.txt")
	if err := os.WriteFile(
		txtPath,
		[]byte("Plain text reference about kubernetes ingress routing."),
		0o600,
	); err != nil {
		t.Fatalf("write txt: %v", err)
	}
	if _, err := store.IngestFile(ctx, IngestOptions{
		Path:           txtPath,
		CollectionName: "shared-docs",
		Visibility:     VisibilityShared,
	}); err != nil {
		t.Fatalf("IngestFile(txt) error: %v", err)
	}

	// GBK bytes for "中文测试" and "你好世界"
	gbkTXT := []byte{
		0xD6,
		0xD0,
		0xCE,
		0xC4,
		0xB2,
		0xE2,
		0xCA,
		0xD4,
		' ',
		0xC4,
		0xE3,
		0xBA,
		0xC3,
		0xCA,
		0xC0,
		0xBD,
		0xE7,
	}
	gbkPath := filepath.Join(ws, "legacy.txt")
	if err := os.WriteFile(gbkPath, gbkTXT, 0o600); err != nil {
		t.Fatalf("write gbk txt: %v", err)
	}
	if _, err := store.IngestFile(ctx, IngestOptions{
		Path:           gbkPath,
		CollectionName: "shared-docs",
		Visibility:     VisibilityShared,
	}); err != nil {
		t.Fatalf("IngestFile(gbk) error: %v", err)
	}

	// GBK HTML with meta charset declaration.
	var gbkHTML bytes.Buffer
	gbkHTML.WriteString(`<!DOCTYPE html><html><head><meta charset="gbk"><title>`)
	gbkHTML.Write([]byte{0xD6, 0xD0, 0xCE, 0xC4, 0xB2, 0xE2, 0xCA, 0xD4})
	gbkHTML.WriteString(`</title></head><body><p>`)
	gbkHTML.Write([]byte{0xC4, 0xE3, 0xBA, 0xC3})
	gbkHTML.WriteString(`</p></body></html>`)
	if _, err := store.IngestReader(ctx, bytes.NewReader(gbkHTML.Bytes()), "page.html", IngestOptions{
		CollectionName: "shared-docs",
		Visibility:     VisibilityShared,
	}); err != nil {
		t.Fatalf("IngestReader(gbk html) error: %v", err)
	}

	// Binary NUL content must be rejected.
	if _, err := store.IngestReader(ctx, bytes.NewReader([]byte{'a', 0x00, 'b'}), "bad.txt", IngestOptions{
		CollectionName: "shared-docs",
		Visibility:     VisibilityShared,
	}); !errors.Is(err, ErrUnsupportedFile) {
		t.Fatalf("expected ErrUnsupportedFile for NUL binary, got: %v", err)
	}

	// English phrase query should match Markdown heading context.
	engHits, err := store.Search(ctx, SearchRequest{Query: "WAL mode", IncludePrivate: false})
	if err != nil {
		t.Fatalf("Search(WAL mode) error: %v", err)
	}
	if len(engHits) == 0 {
		t.Fatalf("expected hits for English phrase query")
	}
	if !strings.Contains(engHits[0].Heading, "Database Setup") {
		t.Fatalf("expected heading to preserve Database Setup, got %q", engHits[0].Heading)
	}

	// 2-rune Chinese query must hit via LIKE fallback even under FTS5 trigram.
	zhHits, err := store.Search(ctx, SearchRequest{Query: "生日", IncludePrivate: false})
	if err != nil {
		t.Fatalf("Search(生日) error: %v", err)
	}
	if len(zhHits) == 0 || !strings.Contains(zhHits[0].Snippet, "生日聚会") {
		t.Fatalf("expected Chinese 2-rune hit via LIKE fallback, got: %+v", zhHits)
	}

	// Escaped LIKE query containing literal % and _ must match exact text, not wildcard.
	litHits, err := store.Search(ctx, SearchRequest{Query: "100%_raw", IncludePrivate: false})
	if err != nil {
		t.Fatalf("Search(100%%_raw) error: %v", err)
	}
	if len(litHits) == 0 {
		t.Fatalf("expected literal match for 100%%_raw")
	}
	noWildHits, err := store.Search(ctx, SearchRequest{Query: "100XYraw", IncludePrivate: false})
	if err != nil {
		t.Fatalf("Search(100XYraw) error: %v", err)
	}
	if len(noWildHits) != 0 {
		t.Fatalf("expected wildcard-free empty result for 100XYraw, got: %+v", noWildHits)
	}

	// GBK text decoded properly.
	gbkHits, err := store.Search(ctx, SearchRequest{Query: "中文测试", IncludePrivate: false})
	if err != nil {
		t.Fatalf("Search(中文测试) error: %v", err)
	}
	if len(gbkHits) == 0 {
		t.Fatalf("expected GBK decoded document hits for 中文测试")
	}
}

func TestIngest_SyntheticOfficeFormats(t *testing.T) {
	store, ws := openTestStore(t)
	ctx := context.Background()

	docxPath := filepath.Join(ws, "spec.docx")
	writeZipFile(t, docxPath, map[string][]byte{
		"word/document.xml": []byte(
			`<w:document><w:body><w:p><w:r><w:t>Architecture overview for alpha engine.</w:t></w:r></w:p></w:body></w:document>`,
		),
	})
	xlsxPath := filepath.Join(ws, "metrics.xlsx")
	writeZipFile(t, xlsxPath, map[string][]byte{
		"xl/sharedStrings.xml": []byte(
			`<sst><si><t>Quarter</t></si><si><t>LatencyMS</t></si></sst>`,
		),
		"xl/worksheets/sheet1.xml": []byte(
			`<worksheet><sheetData><row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c></row></sheetData></worksheet>`,
		),
	})
	pptxPath := filepath.Join(ws, "deck.pptx")
	writeZipFile(t, pptxPath, map[string][]byte{
		"ppt/slides/slide1.xml": []byte(
			`<p:sld><p:cSld><p:spTree><p:sp><p:txBody><a:p><a:r><a:t>Roadmap milestone phoenix release.</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`,
		),
	})

	for _, p := range []string{docxPath, xlsxPath, pptxPath} {
		if _, err := store.IngestFile(ctx, IngestOptions{
			Path:           p,
			CollectionName: "office",
			Visibility:     VisibilityShared,
		}); err != nil {
			t.Fatalf("IngestFile(%s) error: %v", p, err)
		}
	}

	for _, q := range []string{"alpha engine", "LatencyMS", "phoenix release"} {
		hits, err := store.Search(ctx, SearchRequest{Query: q, IncludePrivate: true})
		if err != nil {
			t.Fatalf("Search(%s) error: %v", q, err)
		}
		if len(hits) == 0 {
			t.Fatalf("expected office hit for %q", q)
		}
	}
}

func TestSearch_PrivateVisibilityHardFilter(t *testing.T) {
	store, _ := openTestStore(t)
	ctx := context.Background()

	privCol, err := store.CreateCollection(ctx, "secret-notes", VisibilityPrivate)
	if err != nil {
		t.Fatalf("CreateCollection(private): %v", err)
	}
	sharedCol, err := store.CreateCollection(ctx, "public-docs", VisibilityShared)
	if err != nil {
		t.Fatalf("CreateCollection(shared): %v", err)
	}

	privDoc, err := store.IngestReader(
		ctx,
		strings.NewReader("Top secret launch passcode zephyr-99."),
		"secret.md",
		IngestOptions{
			CollectionID: privCol.ID,
		},
	)
	if err != nil {
		t.Fatalf("ingest private: %v", err)
	}
	if _, err := store.IngestReader(
		ctx,
		strings.NewReader("Public FAQ about zephyr-99 overview."),
		"faq.md",
		IngestOptions{
			CollectionID: sharedCol.ID,
		},
	); err != nil {
		t.Fatalf("ingest shared: %v", err)
	}

	// Negative test: explicitly pass private CollectionID with IncludePrivate=false.
	hits, err := store.Search(ctx, SearchRequest{
		Query:          "zephyr-99",
		CollectionID:   privCol.ID,
		IncludePrivate: false,
	})
	if err != nil {
		t.Fatalf("Search(private col, includePrivate=false): %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("expected zero hits when IncludePrivate=false targets private collection, got: %+v", hits)
	}

	// Unscoped shared search must never return private chunks.
	sharedHits, err := store.Search(ctx, SearchRequest{Query: "passcode", IncludePrivate: false})
	if err != nil {
		t.Fatalf("Search(passcode, includePrivate=false): %v", err)
	}
	if len(sharedHits) != 0 {
		t.Fatalf("private content leaked into shared search: %+v", sharedHits)
	}

	// GetChunk must hide private chunks when IncludePrivate=false.
	privChunkID := privDoc.ID + "_c0000"
	if _, err := store.GetChunk(ctx, privChunkID, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for private chunk when IncludePrivate=false, got: %v", err)
	}
	if _, err := store.GetChunk(ctx, privChunkID, true); err != nil {
		t.Fatalf("expected private chunk accessible when IncludePrivate=true, got: %v", err)
	}

	// Owner search sees the private document.
	ownerHits, err := store.Search(ctx, SearchRequest{Query: "passcode", IncludePrivate: true})
	if err != nil {
		t.Fatalf("Search(passcode, includePrivate=true): %v", err)
	}
	if len(ownerHits) == 0 || ownerHits[0].DocID != privDoc.ID {
		t.Fatalf("expected owner hit from private doc, got: %+v", ownerHits)
	}
}

func TestBackfillEmbeddingsAndHybridSearchAndContentHashInvalidation(t *testing.T) {
	store, _ := openTestStore(t)
	ctx := context.Background()

	doc1, err := store.IngestReader(
		ctx,
		strings.NewReader("Orbital mechanics and rocket propulsion fundamentals."),
		"space.md",
		IngestOptions{CollectionName: "science", Visibility: VisibilityShared},
	)
	if err != nil {
		t.Fatalf("ingest doc1: %v", err)
	}
	if _, err := store.IngestReader(
		ctx,
		strings.NewReader("Sourdough bread fermentation and oven baking temperature."),
		"baking.md",
		IngestOptions{CollectionName: "science", Visibility: VisibilityShared},
	); err != nil {
		t.Fatalf("ingest doc2: %v", err)
	}

	embedder := &mockEmbedder{
		fn: func(ctx context.Context, texts []string, model string) ([][]float32, error) {
			// Verify SQLite is not locked during external Embed call.
			if _, err := store.Stats(ctx); err != nil {
				t.Errorf("Stats inside Embed should not deadlock: %v", err)
			}
			vecs := make([][]float32, len(texts))
			for i, txt := range texts {
				if strings.Contains(txt, "rocket") {
					vecs[i] = []float32{1, 0, 0}
				} else {
					vecs[i] = []float32{0, 1, 0}
				}
			}
			return vecs, nil
		},
	}

	processed, remaining, err := store.BackfillEmbeddings(ctx, embedder, "mock-embed", 1)
	if err != nil {
		t.Fatalf("BackfillEmbeddings batch 1: %v", err)
	}
	if processed != 1 || remaining != 1 {
		t.Fatalf("expected processed=1 remaining=1, got %d / %d", processed, remaining)
	}
	processed, remaining, err = store.BackfillEmbeddings(ctx, embedder, "mock-embed", 10)
	if err != nil {
		t.Fatalf("BackfillEmbeddings batch 2: %v", err)
	}
	if processed != 1 || remaining != 0 {
		t.Fatalf("expected processed=1 remaining=0, got %d / %d", processed, remaining)
	}

	// Pure semantic match where query shares no lexical terms with chunk text.
	hits, err := store.Search(ctx, SearchRequest{
		Query:          "宇宙飞船如何进入轨道呢？",
		IncludePrivate: false,
		EmbeddingModel: "mock-embed",
		QueryVector:    []float32{0.98, 0.05, 0},
	})
	if err != nil {
		t.Fatalf("hybrid Search error: %v", err)
	}
	if len(hits) == 0 || hits[0].DocID != doc1.ID {
		t.Fatalf("expected rocket doc first via semantic recall, got: %+v", hits)
	}
	if hits[0].SemanticScore <= 0.9 {
		t.Fatalf("expected high semantic score, got %f", hits[0].SemanticScore)
	}

	// Mutating chunk content_hash must invalidate stale embedding in search results.
	if _, err := store.db.ExecContext(ctx,
		`UPDATE kb_chunks SET content_hash = 'changed-hash' WHERE doc_id = ?`, doc1.ID); err != nil {
		t.Fatalf("mutate chunk hash: %v", err)
	}
	staleHits, err := store.Search(ctx, SearchRequest{
		Query:          "宇宙飞船如何进入轨道呢？",
		IncludePrivate: false,
		EmbeddingModel: "mock-embed",
		QueryVector:    []float32{1, 0, 0},
	})
	if err != nil {
		t.Fatalf("search after hash mutation: %v", err)
	}
	for _, h := range staleHits {
		if h.DocID == doc1.ID {
			t.Fatalf("stale embedding should not match after content_hash changed: %+v", h)
		}
	}
}

func TestSearch_MMRDeduplicationAndMinScoreEmpty(t *testing.T) {
	store, _ := openTestStore(t)
	ctx := context.Background()

	// Two near-duplicate chunks and one distinct chunk sharing the query term.
	for i, content := range []string{
		"distributed consensus raft protocol leader election log replication term",
		"distributed consensus raft protocol leader election log replication term copy",
		"distributed consensus paxos algorithm quorum acceptor proposer prepare phase",
	} {
		name := "doc" + string(rune('a'+i)) + ".md"
		if _, err := store.IngestReader(ctx, strings.NewReader(content), name, IngestOptions{
			CollectionName: "cs",
			Visibility:     VisibilityShared,
		}); err != nil {
			t.Fatalf("ingest %s: %v", name, err)
		}
	}

	hits, err := store.Search(ctx, SearchRequest{
		Query:          "distributed consensus",
		IncludePrivate: false,
		TopK:           2,
	})
	if err != nil {
		t.Fatalf("Search error: %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("expected 2 results, got %d", len(hits))
	}
	var paxosCount, raftCount int
	for _, hit := range hits {
		if strings.Contains(hit.Snippet, "paxos") {
			paxosCount++
		}
		if strings.Contains(hit.Snippet, "raft") {
			raftCount++
		}
	}
	if paxosCount != 1 || raftCount != 1 {
		t.Fatalf("expected MMR to return one distinct paxos and one raft chunk, got: %+v", hits)
	}

	emptyHits, err := store.Search(ctx, SearchRequest{
		Query:          "nonexistent_token_xyzzy_42",
		IncludePrivate: true,
		MinScore:       0.2,
	})
	if err != nil {
		t.Fatalf("empty Search error: %v", err)
	}
	if len(emptyHits) != 0 {
		t.Fatalf("expected empty result for unrelated query, got: %+v", emptyHits)
	}
}

func TestManifestRebuildAndDeleteCleanup(t *testing.T) {
	ws := t.TempDir()
	ctx := context.Background()

	store, err := Open(ctx, ws, "")
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}

	doc, err := store.IngestReader(
		ctx,
		strings.NewReader("# Recovery Plan\nAlways keep manifest synchronized with managed copies."),
		"recovery.md",
		IngestOptions{CollectionName: "ops", Visibility: VisibilityShared},
	)
	if err != nil {
		t.Fatalf("IngestReader() error: %v", err)
	}
	embedder := &mockEmbedder{
		fn: func(_ context.Context, texts []string, _ string) ([][]float32, error) {
			out := make([][]float32, len(texts))
			for i := range texts {
				out[i] = []float32{0.5, 0.5}
			}
			return out, nil
		},
	}
	if _, _, err := store.BackfillEmbeddings(ctx, embedder, "m1", 10); err != nil {
		t.Fatalf("BackfillEmbeddings() error: %v", err)
	}
	dbPath := store.DBPath()
	managedPath := filepath.Join(store.DocsDir(), filepath.FromSlash(doc.StoredPath))
	if err := store.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}

	// Simulate full restore leaving managed docs + manifest.json while rag.db is removed.
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(dbPath + suffix)
	}
	rebuilt, err := Open(ctx, ws, "")
	if err != nil {
		t.Fatalf("reopen Open() error: %v", err)
	}
	defer func() { _ = rebuilt.Close() }()

	needs, count, err := rebuilt.NeedsRebuild(ctx)
	if err != nil {
		t.Fatalf("NeedsRebuild() error: %v", err)
	}
	if !needs || count != 1 {
		t.Fatalf("expected NeedsRebuild=(true, 1), got (%v, %d)", needs, count)
	}

	report, err := rebuilt.RebuildFromManifest(ctx)
	if err != nil {
		t.Fatalf("RebuildFromManifest() error: %v", err)
	}
	if report.Restored != 1 || report.Failed != 0 {
		t.Fatalf("unexpected rebuild report: %+v", report)
	}

	hits, err := rebuilt.Search(ctx, SearchRequest{Query: "manifest synchronized", IncludePrivate: false})
	if err != nil {
		t.Fatalf("Search after rebuild error: %v", err)
	}
	if len(hits) != 1 || hits[0].DocID != doc.ID {
		t.Fatalf("expected restored doc hit, got: %+v", hits)
	}

	// Ensure embeddings exist on the rebuilt DB before verifying DeleteDocument cascades them.
	if _, _, err := rebuilt.BackfillEmbeddings(ctx, embedder, "m1", 10); err != nil {
		t.Fatalf("BackfillEmbeddings after rebuild error: %v", err)
	}
	stBefore, err := rebuilt.Stats(ctx)
	if err != nil || stBefore.Embeddings == 0 {
		t.Fatalf("expected embeddings before delete, got stats=%+v err=%v", stBefore, err)
	}

	// DeleteDocument must remove FTS rows, embeddings, managed file, and manifest entry.
	if err := rebuilt.DeleteDocument(ctx, doc.ID); err != nil {
		t.Fatalf("DeleteDocument() error: %v", err)
	}
	st, err := rebuilt.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats() error: %v", err)
	}
	if st.Documents != 0 || st.Chunks != 0 || st.Embeddings != 0 {
		t.Fatalf("expected zero rows after delete, got: %+v", st)
	}
	if rebuilt.fts.available {
		var ftsCount int
		if err := rebuilt.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM kb_chunks_fts`).Scan(&ftsCount); err != nil {
			t.Fatalf("count fts rows: %v", err)
		}
		if ftsCount != 0 {
			t.Fatalf("expected 0 fts rows after delete, got %d", ftsCount)
		}
	}
	if _, err := os.Stat(managedPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected managed file removed, stat err: %v", err)
	}
	needs, count, err = rebuilt.NeedsRebuild(ctx)
	if err != nil {
		t.Fatalf("NeedsRebuild after delete: %v", err)
	}
	if needs || count != 0 {
		t.Fatalf("expected empty manifest after delete, got (%v, %d)", needs, count)
	}
}
