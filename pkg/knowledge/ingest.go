package knowledge

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	htmlcharset "golang.org/x/net/html/charset"

	"github.com/sipeed/picoclaw/pkg/fileutil"
	fstools "github.com/sipeed/picoclaw/pkg/tools/fs"
)

const (
	defaultEmbeddingBatchSize = 16
	maxEmbeddingBatchSize     = 128
	maxSafeFilenameBytes      = 180
)

var supportedTextExtensions = map[string]string{
	".md":       "text/markdown",
	".markdown": "text/markdown",
	".txt":      "text/plain",
	".csv":      "text/csv",
	".json":     "application/json",
	".yaml":     "application/yaml",
	".yml":      "application/yaml",
	".go":       "text/x-go",
	".py":       "text/x-python",
	".js":       "text/javascript",
	".ts":       "text/typescript",
	".tsx":      "text/tsx",
	".jsx":      "text/jsx",
	".rs":       "text/x-rust",
	".java":     "text/x-java",
	".c":        "text/x-c",
	".h":        "text/x-c",
	".cpp":      "text/x-c++",
	".sh":       "text/x-shellscript",
	".sql":      "application/sql",
	".html":     "text/html",
	".xml":      "application/xml",
}

var supportedOfficeExtensions = map[string]string{
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
}

// Embedder matches providers.EmbeddingProvider without importing pkg/providers.
type Embedder interface {
	Embed(ctx context.Context, texts []string, model string) ([][]float32, error)
}

// IngestOptions configures document ingestion.
type IngestOptions struct {
	Path           string       `json:"path"`
	CollectionID   string       `json:"collection_id"`
	CollectionName string       `json:"collection_name"`
	Visibility     string       `json:"visibility"`
	Title          string       `json:"title"`
	MaxFileBytes   int64        `json:"max_file_bytes"`
	MaxTotalBytes  int64        `json:"max_total_bytes"`
	ChunkOptions   ChunkOptions `json:"chunk_options"`
}

type manifestFile struct {
	Version int             `json:"version"`
	Docs    []manifestEntry `json:"docs"`
}

type manifestEntry struct {
	DocID          string `json:"doc_id"`
	CollectionID   string `json:"collection_id"`
	CollectionName string `json:"collection_name"`
	Visibility     string `json:"visibility"`
	Title          string `json:"title"`
	SourceType     string `json:"source_type"`
	SourcePath     string `json:"source_path"`
	StoredRelPath  string `json:"stored_rel_path"`
	MimeType       string `json:"mime_type"`
	SizeBytes      int64  `json:"size_bytes"`
	ContentHash    string `json:"content_hash"`
	CreatedAt      string `json:"created_at"`
}

// IngestFile reads a local file, stores a managed copy, parses/chunks it in
// memory, and persists document + chunk + FTS rows in a short SQLite transaction.
func (s *Store) IngestFile(ctx context.Context, opts IngestOptions) (Document, error) {
	srcPath := strings.TrimSpace(opts.Path)
	if srcPath == "" {
		return Document{}, fmt.Errorf("knowledge: file path is required")
	}
	info, err := os.Stat(srcPath)
	if err != nil {
		return Document{}, fmt.Errorf("knowledge: stat %s: %w", srcPath, err)
	}
	if info.IsDir() {
		return Document{}, fmt.Errorf("knowledge: %s is a directory", srcPath)
	}
	maxFile := opts.MaxFileBytes
	if maxFile <= 0 {
		maxFile = DefaultMaxFileBytes
	}
	if info.Size() > maxFile {
		return Document{}, fmt.Errorf("%w: %d > %d bytes", ErrFileTooLarge, info.Size(), maxFile)
	}
	f, err := os.Open(srcPath)
	if err != nil {
		return Document{}, fmt.Errorf("knowledge: open %s: %w", srcPath, err)
	}
	defer func() { _ = f.Close() }()

	if opts.Title == "" {
		opts.Title = strings.TrimSuffix(filepath.Base(srcPath), filepath.Ext(srcPath))
	}
	opts.Path = srcPath
	return s.IngestReader(ctx, f, filepath.Base(srcPath), opts)
}

// IngestReader ingests a document from an io.Reader with size enforcement,
// safe filename sanitization, managed atomic storage, and short DB transactions.
func (s *Store) IngestReader(
	ctx context.Context,
	r io.Reader,
	filename string,
	opts IngestOptions,
) (Document, error) {
	if r == nil {
		return Document{}, fmt.Errorf("knowledge: reader is required")
	}
	safeName, err := sanitizeFilename(filename)
	if err != nil {
		return Document{}, err
	}
	ext := strings.ToLower(filepath.Ext(safeName))
	mimeType, isOffice, ok := classifyExtension(ext)
	if !ok {
		return Document{}, fmt.Errorf("%w: %q", ErrUnsupportedFile, ext)
	}

	maxFile := opts.MaxFileBytes
	if maxFile <= 0 {
		maxFile = DefaultMaxFileBytes
	}
	maxTotal := opts.MaxTotalBytes
	if maxTotal <= 0 {
		maxTotal = DefaultMaxTotalBytes
	}

	raw, err := io.ReadAll(io.LimitReader(r, maxFile+1))
	if err != nil {
		return Document{}, fmt.Errorf("knowledge: read %s: %w", safeName, err)
	}
	if int64(len(raw)) > maxFile {
		return Document{}, fmt.Errorf("%w: exceeds %d byte per-file limit", ErrFileTooLarge, maxFile)
	}

	var doc Document
	if err := s.withLock(ctx, func() error {
		totalBytes, err := s.currentTotalBytes(ctx)
		if err != nil {
			return err
		}
		if totalBytes+int64(len(raw)) > maxTotal {
			return fmt.Errorf("%w: total managed size exceeds %d bytes", ErrFileTooLarge, maxTotal)
		}

		col, err := s.resolveIngestCollection(ctx, opts)
		if err != nil {
			return err
		}

		docID := newID("doc")
		storedRel := path.Join(docID, safeName)
		storedAbs := filepath.Join(s.docsDir, docID, safeName)
		if err := fileutil.WriteFileAtomic(storedAbs, raw, dbFileMode); err != nil {
			return fmt.Errorf("knowledge: save managed file: %w", err)
		}

		text, err := extractDocumentText(storedAbs, ext, raw, mimeType, isOffice)
		if err != nil {
			_ = os.RemoveAll(filepath.Join(s.docsDir, docID))
			return err
		}
		chunks := ChunkText(text, opts.ChunkOptions)
		if len(chunks) == 0 {
			_ = os.RemoveAll(filepath.Join(s.docsDir, docID))
			return fmt.Errorf("knowledge: no extractable text found in %s", safeName)
		}

		title := strings.TrimSpace(opts.Title)
		if title == "" {
			title = strings.TrimSuffix(safeName, filepath.Ext(safeName))
		}
		now := nowRFC3339()
		doc = Document{
			ID:           docID,
			CollectionID: col.ID,
			Title:        title,
			SourceType:   strings.TrimPrefix(ext, "."),
			SourcePath:   strings.TrimSpace(opts.Path),
			StoredPath:   storedRel,
			MimeType:     mimeType,
			SizeBytes:    int64(len(raw)),
			ContentHash:  hashBytes(raw),
			Status:       StatusReady,
			ChunkCount:   len(chunks),
			CreatedAt:    now,
			UpdatedAt:    now,
		}

		if err := s.insertDocumentAndChunks(ctx, doc, chunks); err != nil {
			_ = os.RemoveAll(filepath.Join(s.docsDir, docID))
			return err
		}

		entry := manifestEntry{
			DocID:          doc.ID,
			CollectionID:   col.ID,
			CollectionName: col.Name,
			Visibility:     col.Visibility,
			Title:          doc.Title,
			SourceType:     doc.SourceType,
			SourcePath:     doc.SourcePath,
			StoredRelPath:  storedRel,
			MimeType:       doc.MimeType,
			SizeBytes:      doc.SizeBytes,
			ContentHash:    doc.ContentHash,
			CreatedAt:      doc.CreatedAt,
		}
		if err := s.upsertManifestEntry(entry); err != nil {
			return err
		}
		return nil
	}); err != nil {
		return Document{}, err
	}
	return doc, nil
}

func (s *Store) resolveIngestCollection(ctx context.Context, opts IngestOptions) (Collection, error) {
	if id := strings.TrimSpace(opts.CollectionID); id != "" {
		return s.getCollectionByID(ctx, id)
	}
	name := strings.TrimSpace(opts.CollectionName)
	if name == "" {
		name = DefaultCollectionName
	}
	return s.EnsureCollection(ctx, name, opts.Visibility)
}

func (s *Store) insertDocumentAndChunks(ctx context.Context, doc Document, chunks []Chunk) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("knowledge: begin ingest tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO kb_documents (
			id, collection_id, title, source_type, source_path, stored_path,
			mime_type, size_bytes, content_hash, status, chunk_count, error_msg,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		doc.ID, doc.CollectionID, doc.Title, doc.SourceType, doc.SourcePath, doc.StoredPath,
		doc.MimeType, doc.SizeBytes, doc.ContentHash, doc.Status, doc.ChunkCount, doc.ErrorMsg,
		doc.CreatedAt, doc.UpdatedAt,
	); err != nil {
		return fmt.Errorf("knowledge: insert document: %w", err)
	}

	chunkStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO kb_chunks (id, doc_id, chunk_index, heading, text, content_hash, token_estimate)
		VALUES (?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("knowledge: prepare chunk insert: %w", err)
	}
	defer func() { _ = chunkStmt.Close() }()

	var ftsStmt *sql.Stmt
	if s.fts.available {
		ftsStmt, err = tx.PrepareContext(ctx, `
			INSERT INTO kb_chunks_fts (chunk_id, heading, text) VALUES (?, ?, ?)`)
		if err != nil {
			return fmt.Errorf("knowledge: prepare fts insert: %w", err)
		}
		defer func() { _ = ftsStmt.Close() }()
	}

	for _, ch := range chunks {
		chunkID := fmt.Sprintf("%s_c%04d", doc.ID, ch.Index)
		if _, err := chunkStmt.ExecContext(
			ctx, chunkID, doc.ID, ch.Index, ch.Heading, ch.Text, ch.ContentHash, ch.TokenEstimate,
		); err != nil {
			return fmt.Errorf("knowledge: insert chunk %d: %w", ch.Index, err)
		}
		if ftsStmt != nil {
			if _, err := ftsStmt.ExecContext(ctx, chunkID, ch.Heading, ch.Text); err != nil {
				return fmt.Errorf("knowledge: insert fts chunk %d: %w", ch.Index, err)
			}
		}
	}

	if err := chunkStmt.Close(); err != nil {
		return fmt.Errorf("knowledge: close chunk stmt: %w", err)
	}
	if ftsStmt != nil {
		if err := ftsStmt.Close(); err != nil {
			return fmt.Errorf("knowledge: close fts stmt: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("knowledge: commit ingest tx: %w", err)
	}
	return nil
}

type pendingEmbeddingChunk struct {
	id          string
	heading     string
	text        string
	contentHash string
}

func (s *Store) queryPendingEmbeddings(
	ctx context.Context,
	model string,
	batchSize int,
) ([]pendingEmbeddingChunk, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT ch.id, ch.heading, ch.text, ch.content_hash
		FROM kb_chunks ch
		LEFT JOIN kb_chunk_embeddings e
			ON e.chunk_id = ch.id AND e.model = ?
		WHERE e.chunk_id IS NULL OR e.content_hash != ch.content_hash
		ORDER BY ch.doc_id ASC, ch.chunk_index ASC
		LIMIT ?`, model, batchSize)
	if err != nil {
		return nil, fmt.Errorf("knowledge: query pending embeddings: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var batch []pendingEmbeddingChunk
	for rows.Next() {
		var item pendingEmbeddingChunk
		if err := rows.Scan(&item.id, &item.heading, &item.text, &item.contentHash); err != nil {
			return nil, fmt.Errorf("knowledge: scan pending embedding: %w", err)
		}
		batch = append(batch, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("knowledge: iterate pending embeddings: %w", err)
	}
	return batch, nil
}

// BackfillEmbeddings fetches missing or stale chunk embeddings outside any SQLite
// transaction and writes them back in a short transaction guarded by content_hash.
func (s *Store) BackfillEmbeddings(
	ctx context.Context,
	embedder Embedder,
	model string,
	batchSize int,
) (processed, remaining int, err error) {
	if embedder == nil {
		return 0, 0, fmt.Errorf("knowledge: embedder is required")
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return 0, 0, fmt.Errorf("knowledge: embedding model is required")
	}
	if batchSize <= 0 {
		batchSize = defaultEmbeddingBatchSize
	}
	if batchSize > maxEmbeddingBatchSize {
		batchSize = maxEmbeddingBatchSize
	}

	// Query and close rows completely before issuing any remote HTTP call.
	batch, err := s.queryPendingEmbeddings(ctx, model, batchSize)
	if err != nil {
		return 0, 0, err
	}
	if len(batch) == 0 {
		return 0, 0, nil
	}

	texts := make([]string, len(batch))
	for i, item := range batch {
		if item.heading != "" {
			texts[i] = item.heading + "\n" + item.text
		} else {
			texts[i] = item.text
		}
	}

	// Execute remote HTTP embedding call strictly outside any SQLite transaction.
	vectors, err := embedder.Embed(ctx, texts, model)
	if err != nil {
		return 0, 0, fmt.Errorf("knowledge: embed batch: %w", err)
	}
	if len(vectors) != len(batch) {
		return 0, 0, fmt.Errorf("knowledge: embed batch returned %d vectors for %d texts", len(vectors), len(batch))
	}

	now := nowRFC3339()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, fmt.Errorf("knowledge: begin embedding tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO kb_chunk_embeddings (chunk_id, model, dim, vector, content_hash, updated_at)
		SELECT ch.id, ?, ?, ?, ch.content_hash, ?
		FROM kb_chunks ch
		WHERE ch.id = ? AND ch.content_hash = ?
		ON CONFLICT(chunk_id, model) DO UPDATE SET
			dim = excluded.dim,
			vector = excluded.vector,
			content_hash = excluded.content_hash,
			updated_at = excluded.updated_at`)
	if err != nil {
		return 0, 0, fmt.Errorf("knowledge: prepare embedding upsert: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	for i, item := range batch {
		vec := vectors[i]
		if len(vec) == 0 {
			continue
		}
		res, err := stmt.ExecContext(ctx, model, len(vec), encodeVector(vec), now, item.id, item.contentHash)
		if err != nil {
			return processed, 0, fmt.Errorf("knowledge: upsert embedding for %s: %w", item.id, err)
		}
		if n, err := res.RowsAffected(); err == nil && n > 0 {
			processed++
		}
	}

	if err := stmt.Close(); err != nil {
		return 0, 0, fmt.Errorf("knowledge: close embedding stmt: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return 0, 0, fmt.Errorf("knowledge: commit embeddings: %w", err)
	}

	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM kb_chunks ch
		LEFT JOIN kb_chunk_embeddings e
			ON e.chunk_id = ch.id AND e.model = ?
		WHERE e.chunk_id IS NULL OR e.content_hash != ch.content_hash`, model).Scan(&remaining); err != nil {
		return processed, 0, fmt.Errorf("knowledge: count remaining embeddings: %w", err)
	}
	return processed, remaining, nil
}

// DeleteDocument removes a document, its chunks, FTS entries, embeddings,
// managed file directory, and manifest entry.
func (s *Store) DeleteDocument(ctx context.Context, docID string) error {
	docID = strings.TrimSpace(docID)
	if docID == "" {
		return ErrNotFound
	}
	return s.withLock(ctx, func() error {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("knowledge: begin delete document tx: %w", err)
		}
		defer func() { _ = tx.Rollback() }()

		if s.fts.available {
			if _, err := tx.ExecContext(ctx, `
				DELETE FROM kb_chunks_fts
				WHERE chunk_id IN (SELECT id FROM kb_chunks WHERE doc_id = ?)`, docID); err != nil {
				return fmt.Errorf("knowledge: delete document fts: %w", err)
			}
		}

		res, err := tx.ExecContext(ctx, `DELETE FROM kb_documents WHERE id = ?`, docID)
		if err != nil {
			return fmt.Errorf("knowledge: delete document: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("knowledge: delete document rows affected: %w", err)
		}
		if affected == 0 {
			return ErrNotFound
		}

		if err := tx.Commit(); err != nil {
			return fmt.Errorf("knowledge: commit delete document: %w", err)
		}

		_ = os.RemoveAll(filepath.Join(s.docsDir, docID))
		return s.removeDocsFromManifest([]string{docID})
	})
}

// ListDocuments lists documents filtered by optional collectionID and visibility.
func (s *Store) ListDocuments(ctx context.Context, collectionID string, includePrivate bool) ([]Document, error) {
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
	query := `
		SELECT d.id, d.collection_id, d.title, d.source_type, d.source_path, d.stored_path,
		       d.mime_type, d.size_bytes, d.content_hash, d.status, d.chunk_count, d.error_msg,
		       d.created_at, d.updated_at
		FROM kb_documents d
		JOIN kb_collections c ON c.id = d.collection_id`
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY d.updated_at DESC, d.id ASC"

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("knowledge: list documents: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := []Document{}
	for rows.Next() {
		var d Document
		if err := rows.Scan(
			&d.ID, &d.CollectionID, &d.Title, &d.SourceType, &d.SourcePath, &d.StoredPath,
			&d.MimeType, &d.SizeBytes, &d.ContentHash, &d.Status, &d.ChunkCount, &d.ErrorMsg,
			&d.CreatedAt, &d.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("knowledge: scan document: %w", err)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("knowledge: iterate documents: %w", err)
	}
	return out, nil
}

// GetChunk returns full details for a single chunk while enforcing visibility filtering.
func (s *Store) GetChunk(ctx context.Context, chunkID string, includePrivate bool) (*ChunkDetail, error) {
	chunkID = strings.TrimSpace(chunkID)
	if chunkID == "" {
		return nil, ErrNotFound
	}
	query := `
		SELECT ch.id, ch.doc_id, d.collection_id, c.name, c.visibility, d.title, d.source_path,
		       ch.chunk_index, ch.heading, ch.text, ch.content_hash, ch.token_estimate
		FROM kb_chunks ch
		JOIN kb_documents d ON d.id = ch.doc_id
		JOIN kb_collections c ON c.id = d.collection_id
		WHERE ch.id = ?`
	args := []any{chunkID}
	if !includePrivate {
		query += " AND c.visibility = ?"
		args = append(args, VisibilityShared)
	}

	var detail ChunkDetail
	err := s.db.QueryRowContext(ctx, query, args...).Scan(
		&detail.ChunkID, &detail.DocID, &detail.CollectionID, &detail.CollectionName,
		&detail.Visibility, &detail.Title, &detail.SourcePath, &detail.ChunkIndex,
		&detail.Heading, &detail.Text, &detail.ContentHash, &detail.TokenEstimate,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("knowledge: get chunk: %w", err)
	}
	return &detail, nil
}

// Stats reports counts and storage totals across the knowledge base.
func (s *Store) Stats(ctx context.Context) (Stats, error) {
	st := Stats{
		FTSTokenizer: s.fts.tokenizer,
		DBPath:       s.dbPath,
		DocsDir:      s.docsDir,
	}
	queries := []struct {
		sql  string
		dest any
	}{
		{`SELECT COUNT(*) FROM kb_collections`, &st.Collections},
		{`SELECT COUNT(*) FROM kb_documents`, &st.Documents},
		{`SELECT COUNT(*) FROM kb_chunks`, &st.Chunks},
		{`SELECT COUNT(*) FROM kb_chunk_embeddings`, &st.Embeddings},
		{`SELECT COALESCE(SUM(size_bytes), 0) FROM kb_documents`, &st.TotalBytes},
	}
	for _, q := range queries {
		if err := s.db.QueryRowContext(ctx, q.sql).Scan(q.dest); err != nil {
			return Stats{}, fmt.Errorf("knowledge: stats query: %w", err)
		}
	}
	return st, nil
}

// NeedsRebuild returns true when manifest.json lists documents while kb_documents is empty.
func (s *Store) NeedsRebuild(ctx context.Context) (bool, int, error) {
	m, err := s.readManifest()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, 0, nil
		}
		return false, 0, err
	}
	if len(m.Docs) == 0 {
		return false, 0, nil
	}
	var docCount int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM kb_documents`).Scan(&docCount); err != nil {
		return false, 0, fmt.Errorf("knowledge: count documents: %w", err)
	}
	return docCount == 0, len(m.Docs), nil
}

// RebuildFromManifest re-parses and re-indexes managed document copies recorded
// in docs/manifest.json into SQLite (useful after a full restore that excluded rag.db).
func (s *Store) RebuildFromManifest(ctx context.Context) (RebuildReport, error) {
	var report RebuildReport
	err := s.withLock(ctx, func() error {
		m, err := s.readManifest()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		report.TotalManifestDocs = len(m.Docs)
		for _, entry := range m.Docs {
			if err := s.rebuildOneEntry(ctx, entry, &report); err != nil {
				report.Failed++
				report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", entry.DocID, err))
			}
		}
		return nil
	})
	return report, err
}

func (s *Store) rebuildOneEntry(ctx context.Context, entry manifestEntry, report *RebuildReport) error {
	var exists int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM kb_documents WHERE id = ?`, entry.DocID).Scan(&exists); err != nil {
		return err
	}
	if exists > 0 {
		report.Skipped++
		return nil
	}

	absPath, err := s.resolveSafeManagedPath(entry.StoredRelPath)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return fmt.Errorf("read managed file: %w", err)
	}
	ext := strings.ToLower(filepath.Ext(absPath))
	mimeType, isOffice, ok := classifyExtension(ext)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnsupportedFile, ext)
	}
	if entry.MimeType != "" {
		mimeType = entry.MimeType
	}
	text, err := extractDocumentText(absPath, ext, raw, mimeType, isOffice)
	if err != nil {
		return err
	}
	chunks := ChunkText(text, DefaultChunkOptions())
	if len(chunks) == 0 {
		return fmt.Errorf("no extractable text found")
	}
	if err := s.ensureCollectionByID(ctx, entry.CollectionID, entry.CollectionName, entry.Visibility); err != nil {
		return err
	}
	col, err := s.getCollectionByName(ctx, entry.CollectionName)
	if err != nil {
		return err
	}
	createdAt := entry.CreatedAt
	if createdAt == "" {
		createdAt = nowRFC3339()
	}
	doc := Document{
		ID:           entry.DocID,
		CollectionID: col.ID,
		Title:        entry.Title,
		SourceType:   entry.SourceType,
		SourcePath:   entry.SourcePath,
		StoredPath:   entry.StoredRelPath,
		MimeType:     mimeType,
		SizeBytes:    int64(len(raw)),
		ContentHash:  hashBytes(raw),
		Status:       StatusReady,
		ChunkCount:   len(chunks),
		CreatedAt:    createdAt,
		UpdatedAt:    nowRFC3339(),
	}
	if err := s.insertDocumentAndChunks(ctx, doc, chunks); err != nil {
		return err
	}
	report.Restored++
	return nil
}

func (s *Store) resolveSafeManagedPath(rel string) (string, error) {
	rel = strings.TrimSpace(strings.ReplaceAll(rel, `\`, "/"))
	if rel == "" || strings.HasPrefix(rel, "/") || strings.ContainsRune(rel, '\x00') {
		return "", ErrInvalidPath
	}
	cleaned := path.Clean(rel)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", ErrInvalidPath
	}
	joined := filepath.Clean(filepath.Join(s.docsDir, filepath.FromSlash(cleaned)))
	docsClean := filepath.Clean(s.docsDir)
	if !strings.HasPrefix(joined, docsClean+string(os.PathSeparator)) {
		return "", ErrInvalidPath
	}
	return joined, nil
}

func (s *Store) currentTotalBytes(ctx context.Context) (int64, error) {
	var total int64
	if err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(size_bytes), 0) FROM kb_documents`).Scan(&total); err != nil {
		return 0, fmt.Errorf("knowledge: query total bytes: %w", err)
	}
	return total, nil
}

func (s *Store) readManifest() (manifestFile, error) {
	data, err := os.ReadFile(s.manifestPath)
	if err != nil {
		return manifestFile{}, err
	}
	var m manifestFile
	if err := json.Unmarshal(data, &m); err != nil {
		return manifestFile{}, fmt.Errorf("knowledge: parse manifest: %w", err)
	}
	if m.Version == 0 {
		m.Version = manifestVersion
	}
	return m, nil
}

func (s *Store) writeManifest(m manifestFile) error {
	m.Version = manifestVersion
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("knowledge: marshal manifest: %w", err)
	}
	return fileutil.WriteFileAtomic(s.manifestPath, append(data, '\n'), dbFileMode)
}

func (s *Store) upsertManifestEntry(entry manifestEntry) error {
	m, err := s.readManifest()
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		m = manifestFile{Version: manifestVersion}
	}
	replaced := false
	for i, existing := range m.Docs {
		if existing.DocID == entry.DocID {
			m.Docs[i] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		m.Docs = append(m.Docs, entry)
	}
	return s.writeManifest(m)
}

func (s *Store) removeDocsFromManifest(docIDs []string) error {
	m, err := s.readManifest()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	drop := make(map[string]struct{}, len(docIDs))
	for _, id := range docIDs {
		drop[id] = struct{}{}
	}
	kept := make([]manifestEntry, 0, len(m.Docs))
	for _, entry := range m.Docs {
		if _, remove := drop[entry.DocID]; !remove {
			kept = append(kept, entry)
		}
	}
	m.Docs = kept
	return s.writeManifest(m)
}

func classifyExtension(ext string) (mimeType string, isOffice, ok bool) {
	if m, found := supportedTextExtensions[ext]; found {
		return m, false, true
	}
	if m, found := supportedOfficeExtensions[ext]; found {
		return m, true, true
	}
	return "", false, false
}

func sanitizeFilename(raw string) (string, error) {
	name := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	if strings.ContainsRune(name, '\x00') {
		return "", ErrInvalidPath
	}
	base := path.Base(name)
	if base == "" || base == "." || base == ".." || base == "/" {
		return "", ErrInvalidPath
	}
	var b strings.Builder
	b.Grow(len(base))
	for _, r := range base {
		switch {
		case unicode.IsControl(r), r == '/', r == '\\', r == ':', r == '*', r == '?', r == '"',
			r == '<', r == '>', r == '|':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	cleaned := strings.Trim(b.String(), " .")
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "", ErrInvalidPath
	}
	ext := filepath.Ext(cleaned)
	if len(cleaned) > maxSafeFilenameBytes {
		stem := strings.TrimSuffix(cleaned, ext)
		maxStem := maxSafeFilenameBytes - len(ext)
		if maxStem < 1 {
			return "", ErrInvalidPath
		}
		cleaned = truncateBytesUTF8(stem, maxStem) + ext
	}
	return cleaned, nil
}

func truncateBytesUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func extractDocumentText(filePath, ext string, raw []byte, mimeType string, isOffice bool) (string, error) {
	if isOffice {
		return fstools.ExtractOfficeText(filePath)
	}
	return decodeTextBytes(raw, ext, mimeType)
}

func decodeTextBytes(raw []byte, ext, mimeType string) (string, error) {
	if len(raw) == 0 {
		return "", fmt.Errorf("empty document")
	}
	hasUTF16BOM := len(raw) >= 2 &&
		((raw[0] == 0xFF && raw[1] == 0xFE) || (raw[0] == 0xFE && raw[1] == 0xFF))
	if !hasUTF16BOM && bytes.IndexByte(raw, 0x00) >= 0 {
		return "", fmt.Errorf("%w: binary file contains NUL bytes", ErrUnsupportedFile)
	}
	// Strip UTF-8 BOM if present.
	if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		raw = raw[3:]
	}
	if !hasUTF16BOM && utf8.Valid(raw) {
		return string(raw), nil
	}

	var (
		reader io.Reader
		err    error
	)
	if !hasUTF16BOM && ext != ".html" && ext != ".xml" && looksLikeGBK(raw) {
		reader, err = htmlcharset.NewReaderLabel("gb18030", bytes.NewReader(raw))
	} else {
		reader, err = htmlcharset.NewReader(bytes.NewReader(raw), mimeType)
	}
	if err != nil {
		return "", fmt.Errorf("decode text charset: %w", err)
	}
	decoded, err := io.ReadAll(reader)
	if err != nil {
		return "", fmt.Errorf("read decoded text: %w", err)
	}
	if bytes.IndexByte(decoded, 0x00) >= 0 {
		return "", fmt.Errorf("%w: decoded text contains NUL bytes", ErrUnsupportedFile)
	}
	return string(decoded), nil
}

// looksLikeGBK checks whether non-UTF-8 bytes consist predominantly of valid
// GBK/GB18030 double-byte sequences paired with ASCII.
func looksLikeGBK(data []byte) bool {
	var pairs, invalid int
	for i := 0; i < len(data); i++ {
		b := data[i]
		if b < 0x80 {
			continue
		}
		if b >= 0x81 && b <= 0xFE && i+1 < len(data) {
			next := data[i+1]
			if next >= 0x40 && next <= 0xFE && next != 0x7F {
				pairs++
				i++
				continue
			}
		}
		invalid++
	}
	return pairs > 0 && invalid == 0
}

func encodeVector(vec []float32) []byte {
	buf := make([]byte, 4*len(vec))
	for i, v := range vec {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(v))
	}
	return buf
}

func decodeVector(blob []byte) []float32 {
	if len(blob)%4 != 0 {
		return nil
	}
	out := make([]float32, len(blob)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(blob[i*4:]))
	}
	return out
}

func vectorNorm(v []float32) float64 {
	var sum float64
	for i := range v {
		x := float64(v[i])
		sum += x * x
	}
	return math.Sqrt(sum)
}

func cosineSimilarityBlob(query []float32, queryNorm float64, blob []byte) float64 {
	if len(query) == 0 || queryNorm == 0 || len(blob) != len(query)*4 {
		return 0
	}
	var dot, nb float64
	for i := range query {
		vb := float64(math.Float32frombits(binary.LittleEndian.Uint32(blob[i*4:])))
		dot += float64(query[i]) * vb
		nb += vb * vb
	}
	if nb == 0 {
		return 0
	}
	return dot / (queryNorm * math.Sqrt(nb))
}

func cosineSimilarity(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		va, vb := float64(a[i]), float64(b[i])
		dot += va * vb
		na += va * va
		nb += vb * vb
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}
