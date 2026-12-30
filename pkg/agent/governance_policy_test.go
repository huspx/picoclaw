package agent

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/memstore"
)

func openAgentPolicyTestStore(t *testing.T) *memstore.Store {
	t.Helper()
	st, err := memstore.Open(filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatalf("memstore.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestResolveTurnMemoryIdentity_WithFallback(t *testing.T) {
	ctx := context.Background()
	st := openAgentPolicyTestStore(t)
	if err := st.EnsureDomain(ctx, memstore.Domain{
		DomainID: "dom_owner", OwnerPrincipalID: "alice", Status: "active",
	}); err != nil {
		t.Fatalf("EnsureDomain: %v", err)
	}
	if err := st.BindActor(ctx, memstore.ActorBinding{
		CanonicalActor:   "telegram:42",
		OwnerPrincipalID: "alice",
		ChannelScope:     "telegram",
	}); err != nil {
		t.Fatalf("BindActor: %v", err)
	}

	cfg := config.DefaultConfig()
	cfg.Memory.Enabled = true
	cfg.Memory.ActorBindingDomainFallback = false

	dom, actor, owner := resolveTurnMemoryIdentity(ctx, cfg, st, "telegram", "c1", "42")
	if dom != memstore.DomainLegacyUnassigned || actor != "telegram:42" || owner != "alice" {
		t.Fatalf("without fallback got (%q, %q, %q)", dom, actor, owner)
	}

	cfg.Memory.ActorBindingDomainFallback = true
	dom, actor, owner = resolveTurnMemoryIdentity(ctx, cfg, st, "telegram", "c1", "42")
	if dom != "dom_owner" || actor != "telegram:42" || owner != "alice" {
		t.Fatalf("with fallback got (%q, %q, %q)", dom, actor, owner)
	}
}

func TestCheckMemoryEgressWithGrant_ModesAndNonFallback(t *testing.T) {
	ctx := context.Background()
	st := openAgentPolicyTestStore(t)
	cfg := config.DefaultConfig()
	cfg.Memory.Enabled = true
	cfg.Memory.ProcessingGrantsMode = memstore.GovernanceModeAudit

	req := memoryEgressRequest{
		DomainID:       memstore.DomainLegacyUnassigned,
		Purpose:        memstore.PurposeChat,
		Provider:       "openai",
		Model:          "gpt-4o",
		SessionDerived: true,
	}

	// Audit mode logs but allows.
	if err := checkMemoryEgressWithGrant(ctx, cfg, st, req); err != nil {
		t.Fatalf("audit mode should allow: %v", err)
	}

	// Enforced mode denies without grant and is non-fallback.
	cfg.Memory.ProcessingGrantsMode = memstore.GovernanceModeEnforced
	err := checkMemoryEgressWithGrant(ctx, cfg, st, req)
	if !errors.Is(err, ErrMemoryEgressDenied) {
		t.Fatalf("enforced mode want ErrMemoryEgressDenied, got %v", err)
	}
	var nf interface{ NonFallback() bool }
	if !errors.As(err, &nf) || !nf.NonFallback() {
		t.Fatalf("expected non-fallback error, got %T", err)
	}

	// Granting provider parent allows immediately.
	if err := st.GrantProcessing(ctx, memstore.ProcessingGrant{
		Purpose:      memstore.PurposeChat,
		RecipientRef: "openai",
	}); err != nil {
		t.Fatalf("GrantProcessing: %v", err)
	}
	if err := checkMemoryEgressWithGrant(ctx, cfg, st, req); err != nil {
		t.Fatalf("expected granted provider to allow, got %v", err)
	}

	// Global allowed_chat_recipients still intersects strictly.
	cfg.Memory.AllowedChatRecipients = []string{"anthropic"}
	if err := checkMemoryEgressWithGrant(ctx, cfg, st, req); !errors.Is(err, ErrMemoryEgressDenied) {
		t.Fatalf("allowed_chat_recipients must remain enforced alongside grants, got %v", err)
	}
}

func TestCheckToolForwardingGuardWithGrant_Decision1A(t *testing.T) {
	ctx := context.Background()
	st := openAgentPolicyTestStore(t)
	secretSnippet := "主人私密住址在西湖区文三路"
	manifest := &memstore.MemoryUseManifest{
		UsedEntries: []memstore.ManifestEntryRef{
			{EntryID: "e1", Audience: "private", Snippet: secretSnippet},
		},
	}

	cfg := config.DefaultConfig()
	cfg.Memory.Enabled = true
	cfg.Memory.ProcessingGrantsMode = memstore.GovernanceModeEnforced

	// Unrelated external tool query is never blocked.
	if err := checkToolForwardingGuardWithGrant(
		ctx, cfg, st, memstore.DomainLegacyUnassigned, false, manifest,
		"mcp_notion", map[string]any{"query": "weather"}, "pico", "c1",
	); err != nil {
		t.Fatalf("unrelated query should allow: %v", err)
	}

	// Private forwarding blocked without grant even if allow_tool_forwarding=true.
	if err := checkToolForwardingGuardWithGrant(
		ctx, cfg, st, memstore.DomainLegacyUnassigned, true, manifest,
		"mcp_notion", map[string]any{"query": secretSnippet}, "pico", "c1",
	); err == nil {
		t.Fatal("enforced mode must deny without grant even when allow_tool_forwarding=true")
	}

	// Grant tool:mcp_notion explicitly -> allowed even when allow_tool_forwarding=false (decision 1A).
	if err := st.GrantProcessing(ctx, memstore.ProcessingGrant{
		Purpose:      memstore.PurposeToolForward,
		RecipientRef: "tool:mcp_notion",
	}); err != nil {
		t.Fatalf("GrantProcessing: %v", err)
	}
	if err := checkToolForwardingGuardWithGrant(
		ctx, cfg, st, memstore.DomainLegacyUnassigned, false, manifest,
		"mcp_notion", map[string]any{"query": secretSnippet}, "pico", "c1",
	); err != nil {
		t.Fatalf("decision 1A: explicit tool_forward grant should allow even when global flag is false: %v", err)
	}

	// Other tool remains denied.
	if err := checkToolForwardingGuardWithGrant(
		ctx, cfg, st, memstore.DomainLegacyUnassigned, false, manifest,
		"web_search", map[string]any{"query": secretSnippet}, "pico", "c1",
	); err == nil {
		t.Fatal("ungranted tool web_search must remain denied")
	}
}
