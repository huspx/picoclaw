package api

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/agent"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/knowledge"
)

const (
	knowledgeMultipartOverheadBytes int64 = 1 << 20 // 1 MiB
	knowledgeMaxMultipartMemory     int64 = 8 << 20 // 8 MiB
	knowledgeSearchEmbedTimeout           = 5 * time.Second
	knowledgeBackfillTimeout              = 15 * time.Minute
	knowledgeRebuildTimeout               = 10 * time.Minute
	knowledgeMaxSearchTopK                = 50
	knowledgeMaxFileSizeMBLimit           = 512
	knowledgeMaxTotalSizeMBLimit          = 102400
	knowledgeMinScoreFloor                = 0.01
)

type knowledgeStatsResponse struct {
	Collections         int     `json:"collections"`
	Documents           int     `json:"documents"`
	Chunks              int     `json:"chunks"`
	Embeddings          int     `json:"embeddings"`
	TotalBytes          int64   `json:"total_bytes"`
	FTSTokenizer        string  `json:"fts_tokenizer"`
	FTSMode             string  `json:"fts_mode"`
	NeedsRebuild        bool    `json:"needs_rebuild"`
	PendingRebuildCount int     `json:"pending_rebuild_count"`
	DBExists            bool    `json:"db_exists"`
	Enabled             bool    `json:"enabled"`
	DBPath              string  `json:"db_path"`
	EmbeddingModel      string  `json:"embedding_model"`
	MaxFileSizeMB       int     `json:"max_file_size_mb"`
	MaxTotalSizeMB      int     `json:"max_total_size_mb"`
	TopK                int     `json:"top_k"`
	MinScore            float64 `json:"min_score"`
}

type knowledgeCreateCollectionRequest struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Visibility  string `json:"visibility"`
}

type knowledgeSearchAPIRequest struct {
	Query          string  `json:"query"`
	CollectionID   string  `json:"collection_id,omitempty"`
	TopK           int     `json:"top_k,omitempty"`
	MinScore       float64 `json:"min_score,omitempty"`
	IncludePrivate *bool   `json:"include_private,omitempty"`
}

type knowledgeSearchAPIResponse struct {
	Results        []knowledge.SearchResult `json:"results"`
	UsedEmbeddings bool                     `json:"used_embeddings"`
}

type knowledgeBackfillResponse struct {
	Model     string `json:"model"`
	Processed int    `json:"processed"`
	Remaining int    `json:"remaining"`
}

type knowledgeSettingsResponse struct {
	Enabled                 bool    `json:"enabled"`
	DBPath                  string  `json:"db_path"`
	EmbeddingModel          string  `json:"embedding_model"`
	InheritedEmbeddingModel string  `json:"inherited_embedding_model"`
	EffectiveEmbeddingModel string  `json:"effective_embedding_model"`
	MaxFileSizeMB           int     `json:"max_file_size_mb"`
	MaxTotalSizeMB          int     `json:"max_total_size_mb"`
	TopK                    int     `json:"top_k"`
	MinScore                float64 `json:"min_score"`
}

type knowledgeUpdateSettingsRequest struct {
	DBPath         *string  `json:"db_path"`
	EmbeddingModel *string  `json:"embedding_model"`
	MaxFileSizeMB  *int     `json:"max_file_size_mb"`
	MaxTotalSizeMB *int     `json:"max_total_size_mb"`
	TopK           *int     `json:"top_k"`
	MinScore       *float64 `json:"min_score"`
}

func (h *Handler) registerKnowledgeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/knowledge/settings", h.handleKnowledgeGetSettings)
	mux.HandleFunc("PUT /api/knowledge/settings", h.handleKnowledgeUpdateSettings)
	mux.HandleFunc("GET /api/knowledge/stats", h.handleKnowledgeStats)
	mux.HandleFunc("GET /api/knowledge/collections", h.handleKnowledgeListCollections)
	mux.HandleFunc("POST /api/knowledge/collections", h.handleKnowledgeCreateCollection)
	mux.HandleFunc("DELETE /api/knowledge/collections/{id}", h.handleKnowledgeDeleteCollection)
	mux.HandleFunc("GET /api/knowledge/documents", h.handleKnowledgeListDocuments)
	mux.HandleFunc("POST /api/knowledge/documents/upload", h.handleKnowledgeUploadDocument)
	mux.HandleFunc("DELETE /api/knowledge/documents/{id}", h.handleKnowledgeDeleteDocument)
	mux.HandleFunc("POST /api/knowledge/search", h.handleKnowledgeSearch)
	mux.HandleFunc("POST /api/knowledge/embeddings/backfill", h.handleKnowledgeBackfillEmbeddings)
	mux.HandleFunc("POST /api/knowledge/rebuild", h.handleKnowledgeRebuild)
}

func (h *Handler) loadKnowledgeConfig() (*config.Config, string, string, error) {
	cfg, err := config.LoadConfig(h.configPath)
	if err != nil {
		return nil, "", "", err
	}
	workspace := strings.TrimSpace(cfg.Agents.Defaults.Workspace)
	if workspace == "" {
		return nil, "", "", errors.New("workspace is not configured")
	}
	dbPath := cfg.Tools.Knowledge.EffectiveDBPath()
	return cfg, workspace, dbPath, nil
}

func resolveKnowledgeDBAbsPath(workspace, dbPath string) string {
	p := strings.TrimSpace(dbPath)
	if p == "" {
		p = knowledge.DefaultDBPath
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Clean(filepath.Join(workspace, p))
}

func knowledgeDBExists(workspace, dbPath string) bool {
	info, err := os.Stat(resolveKnowledgeDBAbsPath(workspace, dbPath))
	return err == nil && !info.IsDir()
}

func effectiveKnowledgeEmbeddingModel(cfg *config.Config) string {
	if m := strings.TrimSpace(cfg.Tools.Knowledge.EmbeddingModel); m != "" {
		return m
	}
	return strings.TrimSpace(cfg.Memory.EmbeddingModel)
}

func validateKnowledgeID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if id == "" || id == "." || id == ".." {
		return "", errors.New("invalid id")
	}
	if strings.Contains(id, "..") || strings.ContainsAny(id, `/\`) || strings.ContainsRune(id, '\x00') {
		return "", errors.New("invalid id")
	}
	if filepath.Base(id) != id {
		return "", errors.New("invalid id")
	}
	return id, nil
}

func sanitizeKnowledgeDisplayPath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if filepath.IsAbs(p) || strings.HasPrefix(p, "/") {
		return filepath.Base(p)
	}
	return p
}

func validateKnowledgeDBPath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return config.DefaultKnowledgeDBPath, nil
	}
	if strings.ContainsRune(p, '\x00') {
		return "", errors.New("db_path must not contain null bytes")
	}
	if strings.Contains(p, `\`) {
		return "", errors.New("db_path must not contain backslashes")
	}
	if filepath.IsAbs(p) || strings.HasPrefix(p, "/") {
		return "", errors.New("db_path must be a relative path inside the workspace")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", errors.New("db_path must not contain '..' path segments")
		}
	}
	if strings.HasSuffix(p, "/") {
		return "", errors.New("db_path must not end with '/'")
	}
	cleaned := filepath.ToSlash(filepath.Clean(p))
	if cleaned == "." || cleaned == ".." ||
		strings.HasPrefix(cleaned, "../") ||
		strings.HasPrefix(cleaned, "/") ||
		strings.HasSuffix(cleaned, "/") {
		return "", errors.New("db_path must be a relative path inside the workspace")
	}
	lower := strings.ToLower(cleaned)
	if lower == ".db" || !strings.HasSuffix(lower, ".db") {
		return "", errors.New("db_path must end with .db")
	}
	return cleaned, nil
}

func buildKnowledgeSettingsResponse(cfg *config.Config) knowledgeSettingsResponse {
	kCfg := cfg.Tools.Knowledge
	return knowledgeSettingsResponse{
		Enabled:                 kCfg.Enabled,
		DBPath:                  sanitizeKnowledgeDisplayPath(kCfg.EffectiveDBPath()),
		EmbeddingModel:          strings.TrimSpace(kCfg.EmbeddingModel),
		InheritedEmbeddingModel: strings.TrimSpace(cfg.Memory.EmbeddingModel),
		EffectiveEmbeddingModel: effectiveKnowledgeEmbeddingModel(cfg),
		MaxFileSizeMB:           kCfg.EffectiveMaxFileSizeMB(),
		MaxTotalSizeMB:          kCfg.EffectiveMaxTotalSizeMB(),
		TopK:                    kCfg.EffectiveTopK(),
		MinScore:                kCfg.EffectiveMinScore(),
	}
}

func (h *Handler) handleKnowledgeGetSettings(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.LoadConfig(h.configPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, buildKnowledgeSettingsResponse(cfg))
}

func (h *Handler) handleKnowledgeUpdateSettings(w http.ResponseWriter, r *http.Request) {
	body, err := decodeBody[knowledgeUpdateSettingsRequest](w, r)
	if err != nil {
		status := http.StatusBadRequest
		if isBodyTooLarge(err) {
			status = http.StatusRequestEntityTooLarge
		}
		writeError(w, status, err.Error())
		return
	}

	var normalizedDBPath *string
	if body.DBPath != nil {
		p, pathErr := validateKnowledgeDBPath(*body.DBPath)
		if pathErr != nil {
			writeError(w, http.StatusBadRequest, pathErr.Error())
			return
		}
		normalizedDBPath = &p
	}
	if body.MaxFileSizeMB != nil && (*body.MaxFileSizeMB < 1 || *body.MaxFileSizeMB > knowledgeMaxFileSizeMBLimit) {
		writeError(w, http.StatusBadRequest, "max_file_size_mb must be between 1 and 512")
		return
	}
	if body.MaxTotalSizeMB != nil && (*body.MaxTotalSizeMB < 1 || *body.MaxTotalSizeMB > knowledgeMaxTotalSizeMBLimit) {
		writeError(w, http.StatusBadRequest, "max_total_size_mb must be between 1 and 102400")
		return
	}
	if body.TopK != nil && (*body.TopK < 1 || *body.TopK > knowledgeMaxSearchTopK) {
		writeError(w, http.StatusBadRequest, "top_k must be between 1 and 50")
		return
	}
	if body.MinScore != nil {
		v := *body.MinScore
		if math.IsNaN(v) || math.IsInf(v, 0) || v < knowledgeMinScoreFloor || v > 1.0 {
			writeError(w, http.StatusBadRequest, "min_score must be between 0.01 and 1.0")
			return
		}
	}

	var validationErr error
	var updated knowledgeSettingsResponse
	err = h.updateConfigLocked(r.Context(), func(current *config.Config) error {
		next := current.Tools.Knowledge
		if normalizedDBPath != nil {
			next.DBPath = *normalizedDBPath
		}
		if body.EmbeddingModel != nil {
			next.EmbeddingModel = strings.TrimSpace(*body.EmbeddingModel)
		}
		if body.MaxFileSizeMB != nil {
			next.MaxFileSizeMB = *body.MaxFileSizeMB
		}
		if body.MaxTotalSizeMB != nil {
			next.MaxTotalSizeMB = *body.MaxTotalSizeMB
		}
		if body.TopK != nil {
			next.TopK = *body.TopK
		}
		if body.MinScore != nil {
			next.MinScore = *body.MinScore
		}

		if next.EffectiveMaxTotalSizeMB() < next.EffectiveMaxFileSizeMB() {
			validationErr = errors.New("max_total_size_mb must be greater than or equal to max_file_size_mb")
			return validationErr
		}

		current.Tools.Knowledge = next
		updated = buildKnowledgeSettingsResponse(current)
		return nil
	})
	if validationErr != nil {
		writeError(w, http.StatusBadRequest, validationErr.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func countManifestDocs(workspace string) (int, error) {
	manifestPath := filepath.Join(workspace, "knowledge", "docs", "manifest.json")
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	var manifest struct {
		Docs []json.RawMessage `json:"docs"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return 0, err
	}
	return len(manifest.Docs), nil
}

func (h *Handler) handleKnowledgeStats(w http.ResponseWriter, r *http.Request) {
	cfg, workspace, dbPath, err := h.loadKnowledgeConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	kCfg := cfg.Tools.Knowledge
	resp := knowledgeStatsResponse{
		Enabled:        kCfg.Enabled,
		DBPath:         sanitizeKnowledgeDisplayPath(dbPath),
		EmbeddingModel: effectiveKnowledgeEmbeddingModel(cfg),
		MaxFileSizeMB:  kCfg.EffectiveMaxFileSizeMB(),
		MaxTotalSizeMB: kCfg.EffectiveMaxTotalSizeMB(),
		TopK:           kCfg.EffectiveTopK(),
		MinScore:       kCfg.EffectiveMinScore(),
	}

	if !knowledgeDBExists(workspace, dbPath) {
		pendingCount, manifestErr := countManifestDocs(workspace)
		if manifestErr != nil {
			writeError(w, http.StatusInternalServerError, "failed to read knowledge manifest")
			return
		}
		resp.DBExists = false
		resp.NeedsRebuild = pendingCount > 0
		resp.PendingRebuildCount = pendingCount
		writeJSON(w, http.StatusOK, resp)
		return
	}

	store, err := knowledge.Open(r.Context(), workspace, dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer func() { _ = store.Close() }()

	st, err := store.Stats(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	needsRebuild, manifestCount, err := store.NeedsRebuild(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	resp.DBExists = true
	resp.Collections = st.Collections
	resp.Documents = st.Documents
	resp.Chunks = st.Chunks
	resp.Embeddings = st.Embeddings
	resp.TotalBytes = st.TotalBytes
	resp.FTSTokenizer = st.FTSTokenizer
	resp.FTSMode = st.FTSTokenizer
	resp.NeedsRebuild = needsRebuild
	if needsRebuild {
		resp.PendingRebuildCount = manifestCount
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleKnowledgeListCollections(w http.ResponseWriter, r *http.Request) {
	_, workspace, dbPath, err := h.loadKnowledgeConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !knowledgeDBExists(workspace, dbPath) {
		writeJSON(w, http.StatusOK, map[string]any{"collections": []knowledge.Collection{}})
		return
	}
	store, err := knowledge.Open(r.Context(), workspace, dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer func() { _ = store.Close() }()

	cols, err := store.ListCollections(r.Context(), true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if cols == nil {
		cols = []knowledge.Collection{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"collections": cols})
}

func (h *Handler) handleKnowledgeCreateCollection(w http.ResponseWriter, r *http.Request) {
	body, err := decodeBody[knowledgeCreateCollectionRequest](w, r)
	if err != nil {
		status := http.StatusBadRequest
		if isBodyTooLarge(err) {
			status = http.StatusRequestEntityTooLarge
		}
		writeError(w, status, err.Error())
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "collection name is required")
		return
	}
	_, workspace, dbPath, err := h.loadKnowledgeConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	store, err := knowledge.Open(r.Context(), workspace, dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer func() { _ = store.Close() }()

	col, err := store.CreateCollection(r.Context(), name, body.Visibility)
	if err != nil {
		switch {
		case errors.Is(err, knowledge.ErrInvalidVisibility):
			writeError(w, http.StatusBadRequest, err.Error())
		case strings.Contains(strings.ToUpper(err.Error()), "UNIQUE CONSTRAINT"):
			writeError(w, http.StatusConflict, "collection name already exists")
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusCreated, col)
}

func (h *Handler) handleKnowledgeDeleteResource(
	w http.ResponseWriter,
	r *http.Request,
	resourceLabel string,
	deleteFn func(context.Context, *knowledge.Store, string) error,
) {
	id, err := validateKnowledgeID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid "+resourceLabel+" id")
		return
	}
	_, workspace, dbPath, err := h.loadKnowledgeConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !knowledgeDBExists(workspace, dbPath) {
		writeError(w, http.StatusNotFound, knowledge.ErrNotFound.Error())
		return
	}
	store, err := knowledge.Open(r.Context(), workspace, dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer func() { _ = store.Close() }()

	if err := deleteFn(r.Context(), store, id); err != nil {
		if errors.Is(err, knowledge.ErrNotFound) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (h *Handler) handleKnowledgeDeleteCollection(w http.ResponseWriter, r *http.Request) {
	h.handleKnowledgeDeleteResource(w, r, "collection", func(ctx context.Context, s *knowledge.Store, id string) error {
		return s.DeleteCollection(ctx, id)
	})
}

func (h *Handler) handleKnowledgeListDocuments(w http.ResponseWriter, r *http.Request) {
	collectionID := strings.TrimSpace(r.URL.Query().Get("collection_id"))
	if collectionID != "" {
		validated, err := validateKnowledgeID(collectionID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid collection_id")
			return
		}
		collectionID = validated
	}
	_, workspace, dbPath, err := h.loadKnowledgeConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !knowledgeDBExists(workspace, dbPath) {
		writeJSON(w, http.StatusOK, map[string]any{"documents": []knowledge.Document{}})
		return
	}
	store, err := knowledge.Open(r.Context(), workspace, dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer func() { _ = store.Close() }()

	docs, err := store.ListDocuments(r.Context(), collectionID, true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if docs == nil {
		docs = []knowledge.Document{}
	}
	for i := range docs {
		docs[i].SourcePath = sanitizeKnowledgeDisplayPath(docs[i].SourcePath)
	}
	writeJSON(w, http.StatusOK, map[string]any{"documents": docs})
}

func (h *Handler) handleKnowledgeUploadDocument(w http.ResponseWriter, r *http.Request) {
	cfg, workspace, dbPath, err := h.loadKnowledgeConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	maxFileBytes := int64(cfg.Tools.Knowledge.EffectiveMaxFileSizeMB()) << 20
	maxTotalBytes := int64(cfg.Tools.Knowledge.EffectiveMaxTotalSizeMB()) << 20

	r.Body = http.MaxBytesReader(w, r.Body, maxFileBytes+knowledgeMultipartOverheadBytes)
	maxMem := knowledgeMaxMultipartMemory
	if maxFileBytes < maxMem {
		maxMem = maxFileBytes
	}
	if err := r.ParseMultipartForm(maxMem); err != nil {
		status := http.StatusBadRequest
		if isBodyTooLarge(err) {
			status = http.StatusRequestEntityTooLarge
		}
		writeError(w, status, "invalid upload form: "+err.Error())
		return
	}
	if r.MultipartForm != nil {
		defer func() { _ = r.MultipartForm.RemoveAll() }()
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "document file field 'file' is required")
		return
	}
	defer func() { _ = file.Close() }()

	filename := ""
	if header != nil {
		filename = header.Filename
	}
	collectionID := strings.TrimSpace(r.FormValue("collection_id"))
	title := strings.TrimSpace(r.FormValue("title"))
	visibility := strings.TrimSpace(r.FormValue("visibility"))

	opts := knowledge.IngestOptions{
		Visibility:    visibility,
		Title:         title,
		MaxFileBytes:  maxFileBytes,
		MaxTotalBytes: maxTotalBytes,
	}
	if collectionID == "" || collectionID == knowledge.DefaultCollectionName {
		opts.CollectionName = knowledge.DefaultCollectionName
	} else {
		validated, err := validateKnowledgeID(collectionID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid collection_id")
			return
		}
		opts.CollectionID = validated
	}

	store, err := knowledge.Open(r.Context(), workspace, dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer func() { _ = store.Close() }()

	doc, err := store.IngestReader(r.Context(), file, filename, opts)
	if err != nil {
		switch {
		case errors.Is(err, knowledge.ErrFileTooLarge):
			writeError(w, http.StatusRequestEntityTooLarge, err.Error())
		case errors.Is(err, knowledge.ErrNotFound):
			writeError(w, http.StatusNotFound, "collection not found")
		case errors.Is(err, knowledge.ErrUnsupportedFile),
			errors.Is(err, knowledge.ErrInvalidPath),
			errors.Is(err, knowledge.ErrInvalidVisibility),
			strings.Contains(err.Error(), "no extractable text"):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	doc.SourcePath = sanitizeKnowledgeDisplayPath(doc.SourcePath)
	writeJSON(w, http.StatusCreated, doc)
}

func (h *Handler) handleKnowledgeDeleteDocument(w http.ResponseWriter, r *http.Request) {
	h.handleKnowledgeDeleteResource(w, r, "document", func(ctx context.Context, s *knowledge.Store, id string) error {
		return s.DeleteDocument(ctx, id)
	})
}

func (h *Handler) handleKnowledgeSearch(w http.ResponseWriter, r *http.Request) {
	body, err := decodeBody[knowledgeSearchAPIRequest](w, r)
	if err != nil {
		status := http.StatusBadRequest
		if isBodyTooLarge(err) {
			status = http.StatusRequestEntityTooLarge
		}
		writeError(w, status, err.Error())
		return
	}
	query := strings.TrimSpace(body.Query)
	if query == "" {
		writeError(w, http.StatusBadRequest, "query is required")
		return
	}
	collectionID := strings.TrimSpace(body.CollectionID)
	if collectionID != "" {
		validated, err := validateKnowledgeID(collectionID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid collection_id")
			return
		}
		collectionID = validated
	}

	cfg, workspace, dbPath, err := h.loadKnowledgeConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !knowledgeDBExists(workspace, dbPath) {
		writeJSON(w, http.StatusOK, knowledgeSearchAPIResponse{
			Results:        []knowledge.SearchResult{},
			UsedEmbeddings: false,
		})
		return
	}

	includePrivate := true
	if body.IncludePrivate != nil {
		includePrivate = *body.IncludePrivate
	}
	topK := body.TopK
	if topK <= 0 {
		topK = cfg.Tools.Knowledge.EffectiveTopK()
	}
	if topK > knowledgeMaxSearchTopK {
		topK = knowledgeMaxSearchTopK
	}
	minScore := body.MinScore
	if minScore <= 0 {
		minScore = cfg.Tools.Knowledge.EffectiveMinScore()
	}
	if minScore > 1 {
		minScore = 1
	}

	req := knowledge.SearchRequest{
		Query:          query,
		CollectionID:   collectionID,
		IncludePrivate: includePrivate,
		TopK:           topK,
		MinScore:       minScore,
	}

	usedEmbeddings := false
	if embModel := effectiveKnowledgeEmbeddingModel(cfg); embModel != "" {
		if modelCfg, _, resolvedModelID, ok := agent.ResolveEmbeddingTarget(cfg, embModel); ok {
			if embedder, embErr := agent.CreateEmbeddingProvider(modelCfg, embModel); embErr == nil {
				callCtx, cancel := context.WithTimeout(r.Context(), knowledgeSearchEmbedTimeout)
				vecs, vecErr := embedder.Embed(callCtx, []string{query}, resolvedModelID)
				cancel()
				if vecErr == nil && len(vecs) == 1 && len(vecs[0]) > 0 {
					req.EmbeddingModel = resolvedModelID
					req.QueryVector = vecs[0]
					usedEmbeddings = true
				}
			}
		}
	}

	store, err := knowledge.Open(r.Context(), workspace, dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer func() { _ = store.Close() }()

	results, err := store.Search(r.Context(), req)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if results == nil {
		results = []knowledge.SearchResult{}
	}
	for i := range results {
		results[i].SourcePath = sanitizeKnowledgeDisplayPath(results[i].SourcePath)
	}
	writeJSON(w, http.StatusOK, knowledgeSearchAPIResponse{
		Results:        results,
		UsedEmbeddings: usedEmbeddings,
	})
}

func (h *Handler) handleKnowledgeBackfillEmbeddings(w http.ResponseWriter, r *http.Request) {
	if !h.embeddingBackfillMu.TryLock() {
		writeError(w, http.StatusConflict, "embedding backfill is already running")
		return
	}
	defer h.embeddingBackfillMu.Unlock()

	cfg, workspace, dbPath, err := h.loadKnowledgeConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	embModel := effectiveKnowledgeEmbeddingModel(cfg)
	if embModel == "" {
		writeError(
			w,
			http.StatusBadRequest,
			"no embedding model configured (set tools.knowledge.embedding_model or memory.embedding_model)",
		)
		return
	}
	modelCfg, _, resolvedModelID, ok := agent.ResolveEmbeddingTarget(cfg, embModel)
	if !ok {
		writeError(w, http.StatusBadRequest, "configured embedding model was not found in model_list")
		return
	}
	embedder, err := agent.CreateEmbeddingProvider(modelCfg, embModel)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if !knowledgeDBExists(workspace, dbPath) {
		writeJSON(w, http.StatusOK, knowledgeBackfillResponse{
			Model:     resolvedModelID,
			Processed: 0,
			Remaining: 0,
		})
		return
	}

	store, err := knowledge.Open(r.Context(), workspace, dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer func() { _ = store.Close() }()

	ctx, cancel := context.WithTimeout(r.Context(), knowledgeBackfillTimeout)
	defer cancel()

	totalProcessed := 0
	var remaining int
	for {
		processed, rem, backfillErr := store.BackfillEmbeddings(ctx, embedder, resolvedModelID, 0)
		totalProcessed += processed
		remaining = rem
		if backfillErr != nil {
			writeError(w, http.StatusInternalServerError, backfillErr.Error())
			return
		}
		if remaining == 0 || processed == 0 {
			break
		}
	}
	writeJSON(w, http.StatusOK, knowledgeBackfillResponse{
		Model:     resolvedModelID,
		Processed: totalProcessed,
		Remaining: remaining,
	})
}

func (h *Handler) handleKnowledgeRebuild(w http.ResponseWriter, r *http.Request) {
	_, workspace, dbPath, err := h.loadKnowledgeConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	store, err := knowledge.Open(r.Context(), workspace, dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer func() { _ = store.Close() }()

	ctx, cancel := context.WithTimeout(r.Context(), knowledgeRebuildTimeout)
	defer cancel()

	report, err := store.RebuildFromManifest(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, report)
}
