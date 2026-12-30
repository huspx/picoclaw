package api

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/knowledge"
)

func setupKnowledgeTestHandler(t *testing.T, maxFileSizeMB int) (*Handler, *http.ServeMux, string) {
	t.Helper()
	configPath, cleanup := setupOAuthTestEnv(t)
	t.Cleanup(cleanup)

	workspace := filepath.Join(t.TempDir(), "workspace")
	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	cfg.Agents.Defaults.Workspace = workspace
	cfg.Tools.Knowledge.Enabled = true
	if maxFileSizeMB > 0 {
		cfg.Tools.Knowledge.MaxFileSizeMB = maxFileSizeMB
	}
	if err := config.SaveConfig(configPath, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	h := NewHandler(configPath)
	mux := http.NewServeMux()
	h.registerKnowledgeRoutes(mux)
	return h, mux, workspace
}

func makeMultipartUploadRequest(
	t *testing.T,
	filename string,
	content []byte,
	fields map[string]string,
) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := writer.WriteField(k, v); err != nil {
			t.Fatalf("WriteField(%s): %v", k, err)
		}
	}
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatalf("part.Write: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("writer.Close: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/knowledge/documents/upload", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return req
}

func TestKnowledgeAPI_StatsCollectionsDocumentsSearchAndRebuild(t *testing.T) {
	_, mux, workspace := setupKnowledgeTestHandler(t, 1)

	// 1. Initial stats when rag.db does not exist yet
	req := httptest.NewRequest(http.MethodGet, "/api/knowledge/stats", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/knowledge/stats status=%d body=%s", rec.Code, rec.Body.String())
	}
	var initialStats knowledgeStatsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &initialStats); err != nil {
		t.Fatalf("decode initial stats: %v", err)
	}
	if initialStats.DBExists || initialStats.NeedsRebuild || !initialStats.Enabled {
		t.Fatalf("unexpected initial stats: %+v", initialStats)
	}
	if initialStats.DBPath != knowledge.DefaultDBPath {
		t.Fatalf("unexpected db_path: %q", initialStats.DBPath)
	}
	if filepath.IsAbs(initialStats.DBPath) {
		t.Fatalf("stats must not expose absolute db_path: %q", initialStats.DBPath)
	}

	// 2. Create collection (shared) with optional description
	createBody, _ := json.Marshal(map[string]any{
		"name":        "product-docs",
		"description": "Public product references",
		"visibility":  "shared",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/knowledge/collections", bytes.NewReader(createBody))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/knowledge/collections status=%d body=%s", rec.Code, rec.Body.String())
	}
	var createdCol knowledge.Collection
	if err := json.Unmarshal(rec.Body.Bytes(), &createdCol); err != nil {
		t.Fatalf("decode created collection: %v", err)
	}
	if createdCol.Name != "product-docs" || createdCol.Visibility != knowledge.VisibilityShared {
		t.Fatalf("unexpected created collection: %+v", createdCol)
	}

	// Duplicate name returns 409
	req = httptest.NewRequest(http.MethodPost, "/api/knowledge/collections", bytes.NewReader(createBody))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate collection, got %d body=%s", rec.Code, rec.Body.String())
	}

	// List collections
	req = httptest.NewRequest(http.MethodGet, "/api/knowledge/collections", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/knowledge/collections status=%d body=%s", rec.Code, rec.Body.String())
	}
	var listCols struct {
		Collections []knowledge.Collection `json:"collections"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listCols); err != nil {
		t.Fatalf("decode collections: %v", err)
	}
	if len(listCols.Collections) != 1 {
		t.Fatalf("expected 1 collection, got %d", len(listCols.Collections))
	}

	// 3. Upload document into created collection
	docContent := []byte("# PicoClaw Guide\n\nPicoClaw supports standalone local RAG search with SQLite FTS5.\n")
	req = makeMultipartUploadRequest(t, "guide.md", docContent, map[string]string{
		"collection_id": createdCol.ID,
		"title":         "PicoClaw Guide",
	})
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/knowledge/documents/upload status=%d body=%s", rec.Code, rec.Body.String())
	}
	var uploaded knowledge.Document
	if err := json.Unmarshal(rec.Body.Bytes(), &uploaded); err != nil {
		t.Fatalf("decode uploaded doc: %v", err)
	}
	if uploaded.CollectionID != createdCol.ID || uploaded.ChunkCount == 0 {
		t.Fatalf("unexpected uploaded document: %+v", uploaded)
	}

	// Upload exceeding 1 MiB limit is rejected with 413
	oversized := bytes.Repeat([]byte("a"), (1<<20)+128)
	req = makeMultipartUploadRequest(t, "huge.txt", oversized, map[string]string{
		"collection_id": createdCol.ID,
	})
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized upload, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 4. List documents filtered by collection_id
	req = httptest.NewRequest(http.MethodGet, "/api/knowledge/documents?collection_id="+createdCol.ID, nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/knowledge/documents status=%d body=%s", rec.Code, rec.Body.String())
	}
	var listDocs struct {
		Documents []knowledge.Document `json:"documents"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listDocs); err != nil {
		t.Fatalf("decode documents: %v", err)
	}
	if len(listDocs.Documents) != 1 || listDocs.Documents[0].ID != uploaded.ID {
		t.Fatalf("unexpected documents list: %+v", listDocs.Documents)
	}

	// 5. Search (keyword fallback since no embedding model configured)
	searchBody, _ := json.Marshal(map[string]any{
		"query":         "standalone local RAG",
		"collection_id": createdCol.ID,
		"top_k":         5,
	})
	req = httptest.NewRequest(http.MethodPost, "/api/knowledge/search", bytes.NewReader(searchBody))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/knowledge/search status=%d body=%s", rec.Code, rec.Body.String())
	}
	var searchResp knowledgeSearchAPIResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &searchResp); err != nil {
		t.Fatalf("decode search response: %v", err)
	}
	if searchResp.UsedEmbeddings || len(searchResp.Results) == 0 {
		t.Fatalf("unexpected search response: %+v", searchResp)
	}

	// 6. Simulate full restore excluding rag.db -> stats reports needs_rebuild
	dbFile := filepath.Join(workspace, knowledge.DefaultDBPath)
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(dbFile + suffix)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/knowledge/stats", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/knowledge/stats (missing db) status=%d body=%s", rec.Code, rec.Body.String())
	}
	var rebuildStats knowledgeStatsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &rebuildStats); err != nil {
		t.Fatalf("decode rebuild stats: %v", err)
	}
	if rebuildStats.DBExists || !rebuildStats.NeedsRebuild || rebuildStats.PendingRebuildCount != 1 {
		t.Fatalf("expected needs_rebuild=true pending=1, got %+v", rebuildStats)
	}

	// 7. Rebuild from manifest restores the document
	req = httptest.NewRequest(http.MethodPost, "/api/knowledge/rebuild", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/knowledge/rebuild status=%d body=%s", rec.Code, rec.Body.String())
	}
	var report knowledge.RebuildReport
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode rebuild report: %v", err)
	}
	if report.TotalManifestDocs != 1 || report.Restored != 1 || report.Failed != 0 {
		t.Fatalf("unexpected rebuild report: %+v", report)
	}

	// 8. Delete document and then delete collection
	req = httptest.NewRequest(http.MethodDelete, "/api/knowledge/documents/"+uploaded.ID, nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/knowledge/documents/{id} status=%d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/knowledge/collections/"+createdCol.ID, nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/knowledge/collections/{id} status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Deleting again returns 404
	req = httptest.NewRequest(http.MethodDelete, "/api/knowledge/collections/"+createdCol.ID, nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 deleting missing collection, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Sanity check Backfill returns 400 when no embedding model is configured
	req = httptest.NewRequest(http.MethodPost, "/api/knowledge/embeddings/backfill", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for backfill without embedding model, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestKnowledgeAPI_GetAndUpdateSettings(t *testing.T) {
	h, mux, _ := setupKnowledgeTestHandler(t, 0)

	cfg, err := config.LoadConfig(h.configPath)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	cfg.Memory.EmbeddingModel = "text-embedding-3-small"
	cfg.Tools.Knowledge.ChatScope = &config.ToolChatScope{Private: true, Group: false}
	if err := config.SaveConfig(h.configPath, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	// 1. GET returns defaults and inherited embedding model
	req := httptest.NewRequest(http.MethodGet, "/api/knowledge/settings", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/knowledge/settings status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got knowledgeSettingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode initial settings: %v", err)
	}
	if !got.Enabled ||
		got.DBPath != config.DefaultKnowledgeDBPath ||
		got.EmbeddingModel != "" ||
		got.InheritedEmbeddingModel != "text-embedding-3-small" ||
		got.EffectiveEmbeddingModel != "text-embedding-3-small" ||
		got.MaxFileSizeMB != config.DefaultKnowledgeMaxFileSizeMB ||
		got.MaxTotalSizeMB != config.DefaultKnowledgeMaxTotalSizeMB ||
		got.TopK != config.DefaultKnowledgeTopK ||
		got.MinScore != config.DefaultKnowledgeMinScore {
		t.Fatalf("unexpected initial settings: %+v", got)
	}

	// 2. PUT updates fields, persists to disk, and preserves Enabled/ChatScope
	putSettings := func(payload map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		raw, marshalErr := json.Marshal(payload)
		if marshalErr != nil {
			t.Fatalf("marshal payload %v: %v", payload, marshalErr)
		}
		putReq := httptest.NewRequest(http.MethodPut, "/api/knowledge/settings", bytes.NewReader(raw))
		putRec := httptest.NewRecorder()
		mux.ServeHTTP(putRec, putReq)
		return putRec
	}

	rec = putSettings(map[string]any{
		"db_path":           " knowledge/custom.db ",
		"embedding_model":   "  custom-embed  ",
		"max_file_size_mb":  32,
		"max_total_size_mb": 64,
		"top_k":             8,
		"min_score":         0.35,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/knowledge/settings status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode updated settings: %v", err)
	}
	if !got.Enabled ||
		got.DBPath != "knowledge/custom.db" ||
		got.EmbeddingModel != "custom-embed" ||
		got.InheritedEmbeddingModel != "text-embedding-3-small" ||
		got.EffectiveEmbeddingModel != "custom-embed" ||
		got.MaxFileSizeMB != 32 ||
		got.MaxTotalSizeMB != 64 ||
		got.TopK != 8 ||
		got.MinScore != 0.35 {
		t.Fatalf("unexpected updated settings: %+v", got)
	}

	// Verify persistence and preserved Enabled/ChatScope
	reloaded, err := config.LoadConfig(h.configPath)
	if err != nil {
		t.Fatalf("LoadConfig after update: %v", err)
	}
	if !reloaded.Tools.Knowledge.Enabled ||
		reloaded.Tools.Knowledge.ChatScope == nil ||
		!reloaded.Tools.Knowledge.ChatScope.Private ||
		reloaded.Tools.Knowledge.ChatScope.Group {
		t.Fatalf("expected Enabled=true and ChatScope={true,false}, got enabled=%v scope=%+v",
			reloaded.Tools.Knowledge.Enabled, reloaded.Tools.Knowledge.ChatScope)
	}
	if reloaded.Tools.Knowledge.DBPath != "knowledge/custom.db" ||
		reloaded.Tools.Knowledge.EmbeddingModel != "custom-embed" ||
		reloaded.Tools.Knowledge.MaxFileSizeMB != 32 ||
		reloaded.Tools.Knowledge.MaxTotalSizeMB != 64 ||
		reloaded.Tools.Knowledge.TopK != 8 ||
		reloaded.Tools.Knowledge.MinScore != 0.35 {
		t.Fatalf("unexpected persisted knowledge config: %+v", reloaded.Tools.Knowledge)
	}

	// 3. Partial PUT only changes specified field
	rec = putSettings(map[string]any{"top_k": 12})
	if rec.Code != http.StatusOK {
		t.Fatalf("partial PUT status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode partial updated settings: %v", err)
	}
	if got.TopK != 12 ||
		got.DBPath != "knowledge/custom.db" ||
		got.EmbeddingModel != "custom-embed" ||
		got.MaxFileSizeMB != 32 ||
		got.MaxTotalSizeMB != 64 ||
		got.MinScore != 0.35 {
		t.Fatalf("partial PUT altered unrelated fields: %+v", got)
	}

	// 4. Clearing embedding_model restores inheritance and clearing db_path resets default
	rec = putSettings(map[string]any{
		"embedding_model": "   ",
		"db_path":         "   ",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("clear PUT status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode cleared settings: %v", err)
	}
	if got.EmbeddingModel != "" ||
		got.InheritedEmbeddingModel != "text-embedding-3-small" ||
		got.EffectiveEmbeddingModel != "text-embedding-3-small" ||
		got.DBPath != config.DefaultKnowledgeDBPath {
		t.Fatalf("unexpected settings after clear: %+v", got)
	}

	// 5. Invalid payloads return 400 with JSON error and do not persist changes
	invalidCases := []struct {
		name    string
		payload map[string]any
	}{
		{name: "abs path", payload: map[string]any{"db_path": "/etc/rag.db"}},
		{name: "leading slash", payload: map[string]any{"db_path": "/rag.db"}},
		{name: "parent traversal", payload: map[string]any{"db_path": "../rag.db"}},
		{name: "nested traversal", payload: map[string]any{"db_path": "knowledge/../rag.db"}},
		{name: "backslash path", payload: map[string]any{"db_path": `knowledge\rag.db`}},
		{name: "leading backslash", payload: map[string]any{"db_path": `\rag.db`}},
		{name: "null byte path", payload: map[string]any{"db_path": "knowledge/rag\x00.db"}},
		{name: "non-db suffix", payload: map[string]any{"db_path": "knowledge/rag.sqlite"}},
		{name: "bare dot-db", payload: map[string]any{"db_path": ".db"}},
		{name: "bare dot-DB", payload: map[string]any{"db_path": ".DB"}},
		{name: "trailing slash", payload: map[string]any{"db_path": "knowledge/rag.db/"}},
		{name: "top_k too low", payload: map[string]any{"top_k": 0}},
		{name: "top_k too high", payload: map[string]any{"top_k": 51}},
		{name: "min_score zero", payload: map[string]any{"min_score": 0}},
		{name: "min_score below floor", payload: map[string]any{"min_score": 0.009}},
		{name: "min_score above max", payload: map[string]any{"min_score": 1.01}},
		{name: "max_file_size_mb too low", payload: map[string]any{"max_file_size_mb": 0}},
		{name: "max_file_size_mb too high", payload: map[string]any{"max_file_size_mb": 513}},
		{name: "max_total_size_mb too low", payload: map[string]any{"max_total_size_mb": 0}},
		{name: "max_total_size_mb too high", payload: map[string]any{"max_total_size_mb": 102401}},
		{
			name:    "total less than file explicit",
			payload: map[string]any{"max_file_size_mb": 100, "max_total_size_mb": 50},
		},
		{name: "file exceeds current total", payload: map[string]any{"max_file_size_mb": 128}},
		{name: "total below current file", payload: map[string]any{"max_total_size_mb": 16}},
		{name: "unknown field enabled", payload: map[string]any{"enabled": false}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			badRec := putSettings(tc.payload)
			if badRec.Code != http.StatusBadRequest {
				t.Fatalf("case %q: expected 400, got %d body=%s", tc.name, badRec.Code, badRec.Body.String())
			}
			var errResp struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(badRec.Body.Bytes(), &errResp); err != nil || errResp.Error == "" {
				t.Fatalf("case %q: expected JSON error body, got %q", tc.name, badRec.Body.String())
			}
		})
	}

	// Ensure rejected writes did not mutate persisted settings
	afterInvalid, err := config.LoadConfig(h.configPath)
	if err != nil {
		t.Fatalf("LoadConfig after invalid cases: %v", err)
	}
	if !afterInvalid.Tools.Knowledge.Enabled ||
		afterInvalid.Tools.Knowledge.DBPath != config.DefaultKnowledgeDBPath ||
		afterInvalid.Tools.Knowledge.EmbeddingModel != "" ||
		afterInvalid.Tools.Knowledge.MaxFileSizeMB != 32 ||
		afterInvalid.Tools.Knowledge.MaxTotalSizeMB != 64 ||
		afterInvalid.Tools.Knowledge.TopK != 12 ||
		afterInvalid.Tools.Knowledge.MinScore != 0.35 {
		t.Fatalf("invalid requests mutated persisted config: %+v", afterInvalid.Tools.Knowledge)
	}
}
