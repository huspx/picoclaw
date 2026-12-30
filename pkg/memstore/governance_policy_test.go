package memstore

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func openGovernancePolicyTestStore(t *testing.T) *Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "memory.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestActorBindings_ConflictAndChannelScope(t *testing.T) {
	ctx := context.Background()
	st := openGovernancePolicyTestStore(t)

	// Bind telegram:100 globally to owner alice.
	if err := st.BindActor(ctx, ActorBinding{
		CanonicalActor:   "Telegram:100",
		OwnerPrincipalID: "alice",
	}); err != nil {
		t.Fatalf("BindActor(alice global): %v", err)
	}

	// Re-binding the same actor to a different owner in an overlapping scope fails closed.
	err := st.BindActor(ctx, ActorBinding{
		CanonicalActor:   "telegram:100",
		OwnerPrincipalID: "bob",
		ChannelScope:     "telegram",
	})
	if !errors.Is(err, ErrActorBindingConflict) {
		t.Fatalf("expected ErrActorBindingConflict, got %v", err)
	}

	// Same actor in disjoint channel scopes can be bound to different owners.
	if err := st.BindActor(ctx, ActorBinding{
		CanonicalActor:   "shared_alias",
		OwnerPrincipalID: "alice",
		ChannelScope:     "telegram",
	}); err != nil {
		t.Fatalf("BindActor(alice telegram): %v", err)
	}
	if err := st.BindActor(ctx, ActorBinding{
		CanonicalActor:   "shared_alias",
		OwnerPrincipalID: "bob",
		ChannelScope:     "discord",
	}); err != nil {
		t.Fatalf("BindActor(bob discord): %v", err)
	}
	gotTG, err := st.ResolveOwnerForChannel(ctx, "shared_alias", "telegram")
	if err != nil || gotTG != "alice" {
		t.Fatalf("telegram owner = %q err=%v, want alice", gotTG, err)
	}
	gotDC, err := st.ResolveOwnerForChannel(ctx, "shared_alias", "discord")
	if err != nil || gotDC != "bob" {
		t.Fatalf("discord owner = %q err=%v, want bob", gotDC, err)
	}

	// Revoke alice's global binding, then bob can bind it explicitly.
	n, err := st.RevokeActorBinding(ctx, "telegram:100", "alice")
	if err != nil || n != 1 {
		t.Fatalf("RevokeActorBinding = (%d, %v), want (1, nil)", n, err)
	}
	if got, err := st.ResolveOwner(ctx, "telegram:100"); err != nil || got != "" {
		t.Fatalf("revoked actor resolved to %q err=%v, want empty", got, err)
	}
	if err := st.BindActor(ctx, ActorBinding{
		CanonicalActor:   "telegram:100",
		OwnerPrincipalID: "bob",
	}); err != nil {
		t.Fatalf("BindActor(bob after revoke): %v", err)
	}
	if got, err := st.ResolveOwner(ctx, "telegram:100"); err != nil || got != "bob" {
		t.Fatalf("rebound owner = %q err=%v, want bob", got, err)
	}
}

func TestResolveUniqueDomainForOwner(t *testing.T) {
	ctx := context.Background()
	st := openGovernancePolicyTestStore(t)

	if err := st.EnsureDomain(ctx, Domain{
		DomainID: "dom_alice_1", OwnerPrincipalID: "alice", Status: "active",
	}); err != nil {
		t.Fatalf("EnsureDomain(dom_alice_1): %v", err)
	}
	got, err := st.ResolveUniqueDomainForOwner(ctx, "alice")
	if err != nil || got != "dom_alice_1" {
		t.Fatalf("unique domain = %q err=%v, want dom_alice_1", got, err)
	}

	// Adding a second active domain makes resolution ambiguous -> fail-closed empty.
	if err := st.EnsureDomain(ctx, Domain{
		DomainID: "dom_alice_2", OwnerPrincipalID: "alice", Status: "active",
	}); err != nil {
		t.Fatalf("EnsureDomain(dom_alice_2): %v", err)
	}
	got, err = st.ResolveUniqueDomainForOwner(ctx, "alice")
	if err != nil || got != "" {
		t.Fatalf("ambiguous domains returned %q err=%v, want empty", got, err)
	}
}

func TestProcessingGrants_ValidationMatchingAndDecision2A(t *testing.T) {
	ctx := context.Background()
	st := openGovernancePolicyTestStore(t)

	if err := st.EnsureDomain(
		ctx,
		Domain{DomainID: "dom_alice", OwnerPrincipalID: "alice", Status: "active"},
	); err != nil {
		t.Fatalf("EnsureDomain: %v", err)
	}

	if err := st.GrantProcessing(ctx, ProcessingGrant{
		Purpose:      "invalid_purpose",
		RecipientRef: "openai/gpt-4o",
	}); !errors.Is(err, ErrInvalidProcessingPurpose) {
		t.Fatalf("expected ErrInvalidProcessingPurpose, got %v", err)
	}

	if err := st.GrantProcessing(ctx, ProcessingGrant{
		Purpose:      PurposeChat,
		RecipientRef: "openai/gpt-4o",
		DataScope:    "bad_scope",
	}); !errors.Is(err, ErrInvalidDataScope) {
		t.Fatalf("expected ErrInvalidDataScope, got %v", err)
	}

	// Installation-level grant (owner="") matches legacy_unassigned, never named owner domain.
	if err := st.GrantProcessing(ctx, ProcessingGrant{
		OwnerPrincipalID: "",
		DomainID:         "",
		Purpose:          PurposeChat,
		RecipientRef:     "openai",
	}); err != nil {
		t.Fatalf("GrantProcessing(install): %v", err)
	}
	st.SetProcessingGrantsMode(GovernanceModeEnforced)

	legacyCheck, err := st.EvaluateProcessingGrant(ctx, DomainLegacyUnassigned, PurposeChat, "openai/gpt-4o")
	if err != nil || !legacyCheck.Allowed || legacyCheck.MatchedRecipient != "openai" {
		t.Fatalf("legacy_unassigned should match install-level provider grant: %+v err=%v", legacyCheck, err)
	}

	aliceCheck, err := st.EvaluateProcessingGrant(ctx, "dom_alice", PurposeChat, "openai/gpt-4o")
	if err != nil || aliceCheck.Allowed {
		t.Fatalf("named owner domain must NOT fall back to install-level grant: %+v err=%v", aliceCheck, err)
	}

	// Grant specifically for alice + exact channel recipient for proactive.
	if err := st.GrantProcessing(ctx, ProcessingGrant{
		OwnerPrincipalID: "alice",
		DomainID:         "dom_alice",
		Purpose:          PurposeProactive,
		RecipientRef:     "channel:telegram",
	}); err != nil {
		t.Fatalf("GrantProcessing(alice proactive): %v", err)
	}
	proactiveCheck, err := st.EvaluateProcessingGrant(ctx, "dom_alice", PurposeProactive, "channel:telegram:42")
	if err != nil || !proactiveCheck.Allowed || proactiveCheck.MatchedGrantID <= 0 {
		t.Fatalf("proactive channel parent grant should match: %+v err=%v", proactiveCheck, err)
	}

	// Revoke by ID takes effect immediately.
	n, err := st.RevokeProcessingByID(ctx, proactiveCheck.MatchedGrantID)
	if err != nil || n != 1 {
		t.Fatalf("RevokeProcessingByID = (%d, %v), want (1, nil)", n, err)
	}
	afterRevoke, err := st.EvaluateProcessingGrant(ctx, "dom_alice", PurposeProactive, "channel:telegram:42")
	if err != nil || afterRevoke.Allowed {
		t.Fatalf("revoked grant must deny immediately: %+v err=%v", afterRevoke, err)
	}
}

func TestMemoryService_ActorDomainAccessAndOwnerOnlyPolicyWrites(t *testing.T) {
	ctx := context.Background()
	st := openGovernancePolicyTestStore(t)
	if err := st.EnsureDomain(
		ctx,
		Domain{DomainID: "dom_alice", OwnerPrincipalID: "alice", Status: "active"},
	); err != nil {
		t.Fatalf("EnsureDomain: %v", err)
	}

	admin := MemoryContext{DomainID: DomainLegacyUnassigned, ChatKind: ChatKindAdmin, Purpose: "dashboard"}
	chatAlice := MemoryContext{
		DomainID:         "dom_alice",
		OwnerPrincipalID: "alice",
		ActorID:          "telegram:1",
		Channel:          "telegram",
		ChatKind:         ChatKindPrivate,
		Purpose:          PurposeChat,
	}
	chatBob := MemoryContext{
		DomainID:         "dom_alice",
		OwnerPrincipalID: "bob",
		ActorID:          "telegram:2",
		Channel:          "telegram",
		ChatKind:         ChatKindPrivate,
		Purpose:          PurposeChat,
	}

	svcEnforced := NewMemoryService(st, Config{Enabled: true, ActorBindingMode: GovernanceModeEnforced})
	st.SetActorBindingMode(GovernanceModeEnforced)

	// Model/chat paths cannot mutate actor bindings or processing grants.
	if err := svcEnforced.BindActor(ctx, chatAlice, ActorBinding{
		CanonicalActor: "telegram:9", OwnerPrincipalID: "alice",
	}); !errors.Is(err, ErrOwnerApprovalRequired) {
		t.Fatalf("chat BindActor want ErrOwnerApprovalRequired, got %v", err)
	}
	if err := svcEnforced.GrantProcessing(ctx, chatAlice, ProcessingGrant{
		Purpose: PurposeChat, RecipientRef: "openai",
	}); !errors.Is(err, ErrOwnerApprovalRequired) {
		t.Fatalf("chat GrantProcessing want ErrOwnerApprovalRequired, got %v", err)
	}

	// Admin succeeds.
	if err := svcEnforced.BindActor(ctx, admin, ActorBinding{
		CanonicalActor: "telegram:1", OwnerPrincipalID: "alice",
	}); err != nil {
		t.Fatalf("admin BindActor failed: %v", err)
	}

	// Matching owner can write/read; non-owner is denied in enforced mode.
	if _, err := svcEnforced.Add(ctx, chatAlice, AddInput{
		Text: "alice private fact", Layer: LayerProfile, Realm: RealmReal, Audience: "private",
	}); err != nil {
		t.Fatalf("owner Add failed: %v", err)
	}
	if _, err := svcEnforced.Add(ctx, chatBob, AddInput{
		Text: "bob intrude", Layer: LayerProfile, Realm: RealmReal, Audience: "private",
	}); !errors.Is(err, ErrActorDomainDenied) {
		t.Fatalf("non-owner Add want ErrActorDomainDenied, got %v", err)
	}
	if _, err := svcEnforced.Search(
		ctx,
		chatBob,
		SearchOptions{Query: "alice", Limit: 5},
	); !errors.Is(
		err,
		ErrActorDomainDenied,
	) {
		t.Fatalf("non-owner Search want ErrActorDomainDenied, got %v", err)
	}

	// Audit mode allows but does not fail.
	st.SetActorBindingMode(GovernanceModeAudit)
	if _, err := svcEnforced.Search(ctx, chatBob, SearchOptions{Query: "alice", Limit: 5}); err != nil {
		t.Fatalf("audit mode should allow read, got %v", err)
	}
}

func TestMigrate_PolicyTablesNonRepairable(t *testing.T) {
	ctx := context.Background()
	st := openGovernancePolicyTestStore(t)

	for _, table := range []string{"memory_actor_bindings", "memory_processing_grants"} {
		t.Run(table, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "memory.db")
			s2, err := Open(path)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			defer func() { _ = s2.Close() }()
			if _, err := s2.db.ExecContext(ctx, "DROP TABLE "+table); err != nil {
				t.Fatalf("DROP TABLE %s: %v", table, err)
			}
			_, err = s2.ApplyMigration(ctx)
			if err == nil || !strings.Contains(err.Error(), "non_repairable") {
				t.Fatalf("expected non_repairable error when %s is missing, got %v", table, err)
			}
		})
	}
	_ = st
}
