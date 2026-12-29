package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/sipeed/picoclaw/cmd/picoclaw/internal"
	"github.com/sipeed/picoclaw/pkg/agent"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/knowledge"
)

const searchEmbedTimeout = 5 * time.Second

// NewKnowledgeCommand returns the `picoclaw knowledge` command group.
func NewKnowledgeCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "knowledge",
		Short: "Manage the standalone local RAG knowledge base",
	}
	cmd.AddCommand(
		newCollectionCommand(),
		newIngestCommand(),
		newListCommand(),
		newDeleteCommand(),
		newSearchCommand(),
		newBackfillCommand(),
		newRebuildCommand(),
		newStatsCommand(),
	)
	return cmd
}

func openStore(ctx context.Context) (*knowledge.Store, *config.Config, error) {
	cfg, err := internal.LoadConfig()
	if err != nil {
		return nil, nil, err
	}
	workspace := strings.TrimSpace(cfg.Agents.Defaults.Workspace)
	if workspace == "" {
		return nil, nil, errors.New("workspace is not configured")
	}
	store, err := knowledge.Open(ctx, workspace, cfg.Tools.Knowledge.EffectiveDBPath())
	if err != nil {
		return nil, nil, err
	}
	return store, cfg, nil
}

func effectiveEmbeddingModel(cfg *config.Config) string {
	if m := strings.TrimSpace(cfg.Tools.Knowledge.EmbeddingModel); m != "" {
		return m
	}
	return strings.TrimSpace(cfg.Memory.EmbeddingModel)
}

func encodeJSON(cmd *cobra.Command, value any) error {
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	return enc.Encode(value)
}

func newCollectionCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "collection",
		Short: "Manage knowledge base collections",
	}
	cmd.AddCommand(
		newCollectionListCommand(),
		newCollectionCreateCommand(),
		newCollectionDeleteCommand(),
	)
	return cmd
}

func newCollectionListCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List knowledge base collections",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			store, _, err := openStore(cmd.Context())
			if err != nil {
				return err
			}
			defer func() { _ = store.Close() }()

			cols, err := store.ListCollections(cmd.Context(), true)
			if err != nil {
				return err
			}
			return encodeJSON(cmd, cols)
		},
	}
}

func newCollectionCreateCommand() *cobra.Command {
	var description string
	var visibility string
	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a knowledge base collection",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = description
			store, _, err := openStore(cmd.Context())
			if err != nil {
				return err
			}
			defer func() { _ = store.Close() }()

			col, err := store.CreateCollection(cmd.Context(), args[0], visibility)
			if err != nil {
				return err
			}
			return encodeJSON(cmd, col)
		},
	}
	cmd.Flags().StringVar(&description, "description", "", "optional collection description (reserved)")
	cmd.Flags().
		StringVar(&visibility, "visibility", knowledge.VisibilityPrivate, "collection visibility: shared or private")
	return cmd
}

func newCollectionDeleteCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete a knowledge base collection and its documents",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, _, err := openStore(cmd.Context())
			if err != nil {
				return err
			}
			defer func() { _ = store.Close() }()

			if err := store.DeleteCollection(cmd.Context(), args[0]); err != nil {
				return err
			}
			return encodeJSON(cmd, map[string]any{"ok": true, "id": strings.TrimSpace(args[0])})
		},
	}
}

func newIngestCommand() *cobra.Command {
	var collection string
	var title string
	var visibility string
	cmd := &cobra.Command{
		Use:   "ingest <file>",
		Short: "Ingest a local document into the knowledge base",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, cfg, err := openStore(cmd.Context())
			if err != nil {
				return err
			}
			defer func() { _ = store.Close() }()

			opts := knowledge.IngestOptions{
				Path:          args[0],
				Title:         strings.TrimSpace(title),
				Visibility:    strings.TrimSpace(visibility),
				MaxFileBytes:  int64(cfg.Tools.Knowledge.EffectiveMaxFileSizeMB()) << 20,
				MaxTotalBytes: int64(cfg.Tools.Knowledge.EffectiveMaxTotalSizeMB()) << 20,
			}

			colRef := strings.TrimSpace(collection)
			if colRef == "" {
				opts.CollectionName = knowledge.DefaultCollectionName
			} else {
				cols, listErr := store.ListCollections(cmd.Context(), true)
				if listErr != nil {
					return listErr
				}
				matchedID := ""
				for _, c := range cols {
					if c.ID == colRef {
						matchedID = c.ID
						break
					}
				}
				if matchedID != "" {
					opts.CollectionID = matchedID
				} else {
					opts.CollectionName = colRef
				}
			}

			doc, err := store.IngestFile(cmd.Context(), opts)
			if err != nil {
				return err
			}
			return encodeJSON(cmd, doc)
		},
	}
	cmd.Flags().StringVar(&collection, "collection", "", "target collection id or name (defaults to 'default')")
	cmd.Flags().StringVar(&title, "title", "", "optional document title")
	cmd.Flags().
		StringVar(&visibility, "visibility", knowledge.VisibilityPrivate, "visibility when creating a new collection: shared or private")
	return cmd
}

func newListCommand() *cobra.Command {
	var collection string
	var includePrivate bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List documents in the knowledge base",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			store, _, err := openStore(cmd.Context())
			if err != nil {
				return err
			}
			defer func() { _ = store.Close() }()

			docs, err := store.ListDocuments(cmd.Context(), strings.TrimSpace(collection), includePrivate)
			if err != nil {
				return err
			}
			return encodeJSON(cmd, docs)
		},
	}
	cmd.Flags().StringVar(&collection, "collection", "", "filter by collection id")
	cmd.Flags().BoolVar(&includePrivate, "include-private", false, "include documents in private collections")
	return cmd
}

func newDeleteCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "delete <doc-id>",
		Short: "Delete a document from the knowledge base",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, _, err := openStore(cmd.Context())
			if err != nil {
				return err
			}
			defer func() { _ = store.Close() }()

			if err := store.DeleteDocument(cmd.Context(), args[0]); err != nil {
				return err
			}
			return encodeJSON(cmd, map[string]any{"ok": true, "id": strings.TrimSpace(args[0])})
		},
	}
}

func newSearchCommand() *cobra.Command {
	var collection string
	var topK int
	var minScore float64
	var includePrivate bool
	cmd := &cobra.Command{
		Use:   "search <query>",
		Short: "Search chunks in the knowledge base",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, cfg, err := openStore(cmd.Context())
			if err != nil {
				return err
			}
			defer func() { _ = store.Close() }()

			effectiveTopK := topK
			if effectiveTopK <= 0 {
				effectiveTopK = cfg.Tools.Knowledge.EffectiveTopK()
			}
			effectiveMinScore := minScore
			if effectiveMinScore <= 0 {
				effectiveMinScore = cfg.Tools.Knowledge.EffectiveMinScore()
			}

			req := knowledge.SearchRequest{
				Query:          args[0],
				CollectionID:   strings.TrimSpace(collection),
				IncludePrivate: includePrivate,
				TopK:           effectiveTopK,
				MinScore:       effectiveMinScore,
			}

			usedEmbeddings := false
			if embModel := effectiveEmbeddingModel(cfg); embModel != "" {
				if modelCfg, _, resolvedModelID, ok := agent.ResolveEmbeddingTarget(cfg, embModel); ok {
					if embedder, embErr := agent.CreateEmbeddingProvider(modelCfg, embModel); embErr == nil {
						callCtx, cancel := context.WithTimeout(cmd.Context(), searchEmbedTimeout)
						vecs, vecErr := embedder.Embed(callCtx, []string{args[0]}, resolvedModelID)
						cancel()
						if vecErr == nil && len(vecs) == 1 && len(vecs[0]) > 0 {
							req.EmbeddingModel = resolvedModelID
							req.QueryVector = vecs[0]
							usedEmbeddings = true
						}
					}
				}
			}

			results, err := store.Search(cmd.Context(), req)
			if err != nil {
				return err
			}
			return encodeJSON(cmd, map[string]any{
				"results":         results,
				"used_embeddings": usedEmbeddings,
			})
		},
	}
	cmd.Flags().StringVar(&collection, "collection", "", "filter by collection id")
	cmd.Flags().IntVar(&topK, "top-k", 0, "maximum results to return (defaults to config tools.knowledge.top_k)")
	cmd.Flags().
		Float64Var(&minScore, "min-score", 0, "minimum score threshold (defaults to config tools.knowledge.min_score)")
	cmd.Flags().BoolVar(&includePrivate, "include-private", false, "include chunks from private collections")
	return cmd
}

func newBackfillCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "backfill",
		Short: "Backfill semantic embeddings for pending knowledge base chunks",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			store, cfg, err := openStore(cmd.Context())
			if err != nil {
				return err
			}
			defer func() { _ = store.Close() }()

			embModel := effectiveEmbeddingModel(cfg)
			if embModel == "" {
				return errors.New(
					"no embedding model configured (set tools.knowledge.embedding_model or memory.embedding_model)",
				)
			}
			modelCfg, _, resolvedModelID, ok := agent.ResolveEmbeddingTarget(cfg, embModel)
			if !ok {
				return fmt.Errorf("embedding model %q was not found in model_list", embModel)
			}
			embedder, err := agent.CreateEmbeddingProvider(modelCfg, embModel)
			if err != nil {
				return err
			}

			totalProcessed := 0
			var remaining int
			for {
				processed, rem, backfillErr := store.BackfillEmbeddings(cmd.Context(), embedder, resolvedModelID, 0)
				totalProcessed += processed
				remaining = rem
				if backfillErr != nil {
					return backfillErr
				}
				if remaining == 0 || processed == 0 {
					break
				}
			}
			return encodeJSON(cmd, map[string]any{
				"model":     resolvedModelID,
				"processed": totalProcessed,
				"remaining": remaining,
			})
		},
	}
}

func newRebuildCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "rebuild",
		Short: "Rebuild the knowledge base SQLite index from managed docs/manifest.json",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			store, _, err := openStore(cmd.Context())
			if err != nil {
				return err
			}
			defer func() { _ = store.Close() }()

			report, err := store.RebuildFromManifest(cmd.Context())
			if err != nil {
				return err
			}
			return encodeJSON(cmd, report)
		},
	}
}

func newStatsCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "stats",
		Short: "Show knowledge base statistics and rebuild status",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := internal.LoadConfig()
			if err != nil {
				return err
			}
			workspace := strings.TrimSpace(cfg.Agents.Defaults.Workspace)
			if workspace == "" {
				return errors.New("workspace is not configured")
			}
			dbPath := cfg.Tools.Knowledge.EffectiveDBPath()
			resolved := dbPath
			if !filepath.IsAbs(resolved) {
				resolved = filepath.Join(workspace, resolved)
			}
			info, statErr := os.Stat(resolved)
			if statErr != nil || info.IsDir() {
				pending := countManifestDocs(workspace)
				return encodeJSON(cmd, map[string]any{
					"db_exists":             false,
					"collections":           0,
					"documents":             0,
					"chunks":                0,
					"embeddings":            0,
					"total_bytes":           0,
					"fts_tokenizer":         "",
					"fts_mode":              "",
					"needs_rebuild":         pending > 0,
					"pending_rebuild_count": pending,
				})
			}

			store, err := knowledge.Open(cmd.Context(), workspace, dbPath)
			if err != nil {
				return err
			}
			defer func() { _ = store.Close() }()

			st, err := store.Stats(cmd.Context())
			if err != nil {
				return err
			}
			needsRebuild, manifestCount, err := store.NeedsRebuild(cmd.Context())
			if err != nil {
				return err
			}
			pending := 0
			if needsRebuild {
				pending = manifestCount
			}
			return encodeJSON(cmd, map[string]any{
				"db_exists":             true,
				"collections":           st.Collections,
				"documents":             st.Documents,
				"chunks":                st.Chunks,
				"embeddings":            st.Embeddings,
				"total_bytes":           st.TotalBytes,
				"fts_tokenizer":         st.FTSTokenizer,
				"fts_mode":              st.FTSTokenizer,
				"db_path":               st.DBPath,
				"docs_dir":              st.DocsDir,
				"needs_rebuild":         needsRebuild,
				"pending_rebuild_count": pending,
			})
		},
	}
}

func countManifestDocs(workspace string) int {
	data, err := os.ReadFile(filepath.Join(workspace, "knowledge", "docs", "manifest.json"))
	if err != nil {
		return 0
	}
	var manifest struct {
		Docs []json.RawMessage `json:"docs"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return 0
	}
	return len(manifest.Docs)
}
