// Package knowledge provides a standalone SQLite-backed RAG knowledge base
// engine completely isolated from memory.db Schema v4.
package knowledge

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"

	"github.com/sipeed/picoclaw/pkg/resourcelock"
)

const (
	// DefaultDBPath is the default path of the knowledge SQLite database,
	// resolved relative to the workspace directory.
	DefaultDBPath = "knowledge/rag.db"

	// DefaultCollectionName is created on demand when callers do not specify a collection.
	DefaultCollectionName = "default"

	// VisibilityPrivate restricts documents to private/owner contexts.
	VisibilityPrivate = "private"
	// VisibilityShared allows documents to be queried in shared/group contexts.
	VisibilityShared = "shared"

	// StatusReady marks a document that has been parsed and indexed.
	StatusReady  = "ready"
	StatusFailed = "failed"

	// DefaultMaxFileBytes caps a single ingested document (20 MiB).
	DefaultMaxFileBytes int64 = 20 << 20
	// DefaultMaxTotalBytes caps total managed document storage (512 MiB).
	DefaultMaxTotalBytes int64 = 512 << 20

	defaultBusyTimeoutMS = 5000
	dbDirMode            = 0o700
	dbFileMode           = 0o600
	lockTimeout          = 30 * time.Second
	manifestFileName     = "manifest.json"
	manifestVersion      = 1
)

var (
	// ErrNotFound is returned when a requested collection, document, or chunk
	// does not exist (or is hidden by visibility filtering).
	ErrNotFound = errors.New("knowledge: not found")
	// ErrInvalidVisibility is returned when visibility is not "private" or "shared".
	ErrInvalidVisibility = errors.New("knowledge: visibility must be 'private' or 'shared'")
	// ErrUnsupportedFile is returned for unsupported extensions or binary content.
	ErrUnsupportedFile = errors.New("knowledge: unsupported file type")
	// ErrFileTooLarge is returned when a file exceeds MaxFileBytes or MaxTotalBytes.
	ErrFileTooLarge = errors.New("knowledge: file size exceeds limit")
	// ErrInvalidPath is returned when a filename or manifest relative path is unsafe.
	ErrInvalidPath = errors.New("knowledge: invalid path")
)

type ftsPlan struct {
	available bool
	tokenizer string
}

// Collection groups documents under a shared visibility boundary.
type Collection struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Visibility string `json:"visibility"`
	DocCount   int    `json:"doc_count"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

// Document describes one ingested knowledge base source file.
type Document struct {
	ID           string `json:"id"`
	CollectionID string `json:"collection_id"`
	Title        string `json:"title"`
	SourceType   string `json:"source_type"`
	SourcePath   string `json:"source_path"`
	StoredPath   string `json:"stored_path"`
	MimeType     string `json:"mime_type"`
	SizeBytes    int64  `json:"size_bytes"`
	ContentHash  string `json:"content_hash"`
	Status       string `json:"status"`
	ChunkCount   int    `json:"chunk_count"`
	ErrorMsg     string `json:"error_msg,omitempty"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
}

// ChunkDetail exposes a single chunk together with parent document metadata.
type ChunkDetail struct {
	ChunkID        string `json:"chunk_id"`
	DocID          string `json:"doc_id"`
	CollectionID   string `json:"collection_id"`
	CollectionName string `json:"collection_name"`
	Visibility     string `json:"visibility"`
	Title          string `json:"title"`
	SourcePath     string `json:"source_path"`
	ChunkIndex     int    `json:"chunk_index"`
	Heading        string `json:"heading"`
	Text           string `json:"text"`
	ContentHash    string `json:"content_hash"`
	TokenEstimate  int    `json:"token_estimate"`
}

// Stats summarizes the current state of the knowledge base store.
type Stats struct {
	Collections  int    `json:"collections"`
	Documents    int    `json:"documents"`
	Chunks       int    `json:"chunks"`
	Embeddings   int    `json:"embeddings"`
	TotalBytes   int64  `json:"total_bytes"`
	FTSTokenizer string `json:"fts_tokenizer"`
	DBPath       string `json:"db_path"`
	DocsDir      string `json:"docs_dir"`
}

// RebuildReport describes the outcome of RebuildFromManifest.
type RebuildReport struct {
	TotalManifestDocs int      `json:"total_manifest_docs"`
	Restored          int      `json:"restored"`
	Skipped           int      `json:"skipped"`
	Failed            int      `json:"failed"`
	Errors            []string `json:"errors,omitempty"`
}

// Store owns the standalone knowledge base SQLite database and managed doc store.
type Store struct {
	workspace    string
	dbPath       string
	docsDir      string
	lockDir      string
	manifestPath string
	fts          ftsPlan

	mu     sync.Mutex
	db     *sql.DB
	closed bool
}

// Open opens or creates the standalone knowledge base SQLite database.
// Relative dbPath values are resolved against workspace.
func Open(ctx context.Context, workspace, dbPath string) (*Store, error) {
	ws := strings.TrimSpace(workspace)
	if ws == "" {
		return nil, fmt.Errorf("knowledge: workspace is required")
	}
	absWS, err := filepath.Abs(ws)
	if err != nil {
		return nil, fmt.Errorf("knowledge: resolve workspace: %w", err)
	}
	resolvedDB := strings.TrimSpace(dbPath)
	if resolvedDB == "" {
		resolvedDB = DefaultDBPath
	}
	if !filepath.IsAbs(resolvedDB) {
		resolvedDB = filepath.Join(absWS, resolvedDB)
	}
	resolvedDB = filepath.Clean(resolvedDB)

	kbRoot := filepath.Join(absWS, "knowledge")
	docsDir := filepath.Join(kbRoot, "docs")
	lockDir := filepath.Join(kbRoot, ".locks")

	for _, dir := range []string{filepath.Dir(resolvedDB), docsDir, lockDir} {
		if err := os.MkdirAll(dir, dbDirMode); err != nil {
			return nil, fmt.Errorf("knowledge: create dir %s: %w", dir, err)
		}
	}

	db, err := sql.Open("sqlite", resolvedDB)
	if err != nil {
		return nil, fmt.Errorf("knowledge: open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	for _, pragma := range []string{
		fmt.Sprintf("PRAGMA busy_timeout=%d", defaultBusyTimeoutMS),
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA foreign_keys=ON",
	} {
		if _, err := db.ExecContext(ctx, pragma); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("knowledge: %s: %w", pragma, err)
		}
	}

	fts := detectFTS(ctx, db)
	if err := initSchema(ctx, db, fts); err != nil {
		_ = db.Close()
		return nil, err
	}

	if err := ensureFileMode(resolvedDB, dbFileMode); err != nil {
		_ = db.Close()
		return nil, err
	}

	return &Store{
		workspace:    absWS,
		dbPath:       resolvedDB,
		docsDir:      docsDir,
		lockDir:      lockDir,
		manifestPath: filepath.Join(docsDir, manifestFileName),
		fts:          fts,
		db:           db,
	}, nil
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	db := s.db
	s.mu.Unlock()
	if db == nil {
		return nil
	}
	if err := db.Close(); err != nil {
		return fmt.Errorf("knowledge: close sqlite: %w", err)
	}
	return nil
}

// DBPath returns the resolved SQLite database file path.
func (s *Store) DBPath() string {
	return s.dbPath
}

// DocsDir returns the directory containing managed document copies.
func (s *Store) DocsDir() string {
	return s.docsDir
}

// FTSTokenizer returns the active FTS5 tokenizer ("trigram", "unicode61", or "none").
func (s *Store) FTSTokenizer() string {
	return s.fts.tokenizer
}

func (s *Store) withLock(ctx context.Context, fn func() error) error {
	handle, err := resourcelock.Acquire(
		ctx,
		s.lockDir,
		lockTimeout,
		resourcelock.ScopedPathSpec("knowledge-write", s.dbPath, resourcelock.Exclusive),
	)
	if err != nil {
		return fmt.Errorf("knowledge: acquire lock: %w", err)
	}
	defer func() { _ = handle.ReleaseErr() }()
	return fn()
}

func ensureFileMode(path string, mode os.FileMode) error {
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("knowledge: stat database: %w", err)
	}
	if err := os.Chmod(path, mode); err != nil {
		return fmt.Errorf("knowledge: chmod database: %w", err)
	}
	return nil
}

// detectFTS probes FTS5 and the trigram tokenizer, falling back to unicode61 or none.
func detectFTS(ctx context.Context, db *sql.DB) ftsPlan {
	var enabled int
	if err := db.QueryRowContext(ctx,
		`SELECT sqlite_compileoption_used('ENABLE_FTS5')`).Scan(&enabled); err != nil || enabled != 1 {
		return ftsPlan{tokenizer: "none"}
	}
	if _, err := db.ExecContext(ctx,
		`CREATE VIRTUAL TABLE IF NOT EXISTS _kb_trigram_probe USING fts5(content, tokenize="trigram")`); err == nil {
		_, _ = db.ExecContext(ctx, `DROP TABLE IF EXISTS _kb_trigram_probe`)
		return ftsPlan{available: true, tokenizer: "trigram"}
	}
	return ftsPlan{available: true, tokenizer: "unicode61"}
}

func initSchema(ctx context.Context, db *sql.DB, fts ftsPlan) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS kb_collections (
			id TEXT PRIMARY KEY,
			name TEXT UNIQUE NOT NULL,
			visibility TEXT NOT NULL CHECK(visibility IN ('private', 'shared')),
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS kb_documents (
			id TEXT PRIMARY KEY,
			collection_id TEXT NOT NULL REFERENCES kb_collections(id) ON DELETE CASCADE,
			title TEXT NOT NULL,
			source_type TEXT NOT NULL,
			source_path TEXT NOT NULL DEFAULT '',
			stored_path TEXT NOT NULL DEFAULT '',
			mime_type TEXT NOT NULL DEFAULT '',
			size_bytes INTEGER NOT NULL DEFAULT 0,
			content_hash TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'ready',
			chunk_count INTEGER NOT NULL DEFAULT 0,
			error_msg TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_kb_documents_collection ON kb_documents(collection_id)`,
		`CREATE INDEX IF NOT EXISTS idx_kb_documents_hash ON kb_documents(content_hash)`,
		`CREATE TABLE IF NOT EXISTS kb_chunks (
			id TEXT PRIMARY KEY,
			doc_id TEXT NOT NULL REFERENCES kb_documents(id) ON DELETE CASCADE,
			chunk_index INTEGER NOT NULL,
			heading TEXT NOT NULL DEFAULT '',
			text TEXT NOT NULL,
			content_hash TEXT NOT NULL,
			token_estimate INTEGER NOT NULL,
			UNIQUE(doc_id, chunk_index)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_kb_chunks_doc ON kb_chunks(doc_id)`,
		`CREATE TABLE IF NOT EXISTS kb_chunk_embeddings (
			chunk_id TEXT NOT NULL REFERENCES kb_chunks(id) ON DELETE CASCADE,
			model TEXT NOT NULL,
			dim INTEGER NOT NULL,
			vector BLOB NOT NULL,
			content_hash TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			PRIMARY KEY(chunk_id, model)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_kb_embeddings_model ON kb_chunk_embeddings(model)`,
	}
	if fts.available {
		// Standalone FTS5 content table keeps deletion/reindexing explicit and avoids
		// SQLite foreign-key cascade skipping AFTER DELETE triggers.
		stmts = append(stmts, fmt.Sprintf(
			`CREATE VIRTUAL TABLE IF NOT EXISTS kb_chunks_fts USING fts5(chunk_id UNINDEXED, heading, text, tokenize="%s")`,
			fts.tokenizer,
		))
	}
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("knowledge: init schema: %w", err)
		}
	}
	return nil
}

func validateVisibility(visibility string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(visibility))
	if v == "" {
		return VisibilityPrivate, nil
	}
	if v != VisibilityPrivate && v != VisibilityShared {
		return "", ErrInvalidVisibility
	}
	return v, nil
}

func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

func newID(prefix string) string {
	return prefix + "_" + strings.ReplaceAll(uuid.NewString(), "-", "")
}

// EnsureCollection returns the collection with the given name, creating it with
// visibility (defaulting to "private") if it does not yet exist.
func (s *Store) EnsureCollection(ctx context.Context, name, visibility string) (Collection, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = DefaultCollectionName
	}
	vis, err := validateVisibility(visibility)
	if err != nil {
		return Collection{}, err
	}
	col, err := s.getCollectionByName(ctx, name)
	if err == nil {
		return col, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Collection{}, err
	}
	now := nowRFC3339()
	id := newID("col")
	if _, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO kb_collections(id, name, visibility, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?)`,
		id, name, vis, now, now,
	); err != nil {
		return Collection{}, fmt.Errorf("knowledge: ensure collection: %w", err)
	}
	return s.getCollectionByName(ctx, name)
}

func (s *Store) ensureCollectionByID(ctx context.Context, id, name, visibility string) error {
	vis, err := validateVisibility(visibility)
	if err != nil {
		return err
	}
	now := nowRFC3339()
	if _, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO kb_collections(id, name, visibility, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?)`,
		id, name, vis, now, now,
	); err != nil {
		return fmt.Errorf("knowledge: ensure collection by id: %w", err)
	}
	return nil
}

// CreateCollection explicitly creates a new named collection.
func (s *Store) CreateCollection(ctx context.Context, name, visibility string) (Collection, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Collection{}, fmt.Errorf("knowledge: collection name is required")
	}
	vis, err := validateVisibility(visibility)
	if err != nil {
		return Collection{}, err
	}
	now := nowRFC3339()
	id := newID("col")
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO kb_collections(id, name, visibility, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?)`,
		id, name, vis, now, now,
	); err != nil {
		return Collection{}, fmt.Errorf("knowledge: create collection %q: %w", name, err)
	}
	return Collection{
		ID:         id,
		Name:       name,
		Visibility: vis,
		DocCount:   0,
		CreatedAt:  now,
		UpdatedAt:  now,
	}, nil
}

func (s *Store) getCollectionByName(ctx context.Context, name string) (Collection, error) {
	var col Collection
	err := s.db.QueryRowContext(ctx, `
		SELECT c.id, c.name, c.visibility, COUNT(d.id), c.created_at, c.updated_at
		FROM kb_collections c
		LEFT JOIN kb_documents d ON d.collection_id = c.id
		WHERE c.name = ?
		GROUP BY c.id
	`, name).Scan(&col.ID, &col.Name, &col.Visibility, &col.DocCount, &col.CreatedAt, &col.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Collection{}, ErrNotFound
		}
		return Collection{}, fmt.Errorf("knowledge: get collection by name: %w", err)
	}
	return col, nil
}

func (s *Store) getCollectionByID(ctx context.Context, id string) (Collection, error) {
	var col Collection
	err := s.db.QueryRowContext(ctx, `
		SELECT c.id, c.name, c.visibility, COUNT(d.id), c.created_at, c.updated_at
		FROM kb_collections c
		LEFT JOIN kb_documents d ON d.collection_id = c.id
		WHERE c.id = ?
		GROUP BY c.id
	`, id).Scan(&col.ID, &col.Name, &col.Visibility, &col.DocCount, &col.CreatedAt, &col.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Collection{}, ErrNotFound
		}
		return Collection{}, fmt.Errorf("knowledge: get collection by id: %w", err)
	}
	return col, nil
}

// ListCollections returns collections visible under includePrivate.
func (s *Store) ListCollections(ctx context.Context, includePrivate bool) ([]Collection, error) {
	query := `
		SELECT c.id, c.name, c.visibility, COUNT(d.id), c.created_at, c.updated_at
		FROM kb_collections c
		LEFT JOIN kb_documents d ON d.collection_id = c.id`
	var args []any
	if !includePrivate {
		query += ` WHERE c.visibility = ?`
		args = append(args, VisibilityShared)
	}
	query += ` GROUP BY c.id ORDER BY c.name ASC`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("knowledge: list collections: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := []Collection{}
	for rows.Next() {
		var col Collection
		if err := rows.Scan(
			&col.ID, &col.Name, &col.Visibility, &col.DocCount, &col.CreatedAt, &col.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("knowledge: scan collection: %w", err)
		}
		out = append(out, col)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("knowledge: iterate collections: %w", err)
	}
	return out, nil
}

// DeleteCollection removes a collection, all its documents, chunks, FTS entries,
// embeddings, managed document files, and manifest entries.
func (s *Store) DeleteCollection(ctx context.Context, collectionID string) error {
	collectionID = strings.TrimSpace(collectionID)
	if collectionID == "" {
		return ErrNotFound
	}
	return s.withLock(ctx, func() error {
		docIDs, err := s.collectionDocIDs(ctx, collectionID)
		if err != nil {
			return err
		}

		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("knowledge: begin delete collection tx: %w", err)
		}
		defer func() { _ = tx.Rollback() }()

		if s.fts.available {
			if _, err := tx.ExecContext(ctx, `
				DELETE FROM kb_chunks_fts
				WHERE chunk_id IN (
					SELECT ch.id FROM kb_chunks ch
					JOIN kb_documents d ON d.id = ch.doc_id
					WHERE d.collection_id = ?
				)
			`, collectionID); err != nil {
				return fmt.Errorf("knowledge: delete collection fts: %w", err)
			}
		}

		res, err := tx.ExecContext(ctx, `DELETE FROM kb_collections WHERE id = ?`, collectionID)
		if err != nil {
			return fmt.Errorf("knowledge: delete collection: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("knowledge: delete collection rows affected: %w", err)
		}
		if affected == 0 {
			return ErrNotFound
		}

		if err := tx.Commit(); err != nil {
			return fmt.Errorf("knowledge: commit delete collection: %w", err)
		}

		for _, docID := range docIDs {
			_ = os.RemoveAll(filepath.Join(s.docsDir, docID))
		}
		if len(docIDs) > 0 {
			if err := s.removeDocsFromManifest(docIDs); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) collectionDocIDs(ctx context.Context, collectionID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM kb_documents WHERE collection_id = ?`, collectionID)
	if err != nil {
		return nil, fmt.Errorf("knowledge: query collection docs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("knowledge: scan doc id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("knowledge: iterate doc ids: %w", err)
	}
	return ids, nil
}
