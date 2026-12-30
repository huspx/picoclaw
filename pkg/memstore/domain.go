package memstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/logger"
)

// Trusted chat kinds. The host derives these from the adapter, never from
// model output.
const (
	ChatKindPrivate = "private"
	ChatKindGroup   = "group"
	ChatKindPublic  = "public"
	ChatKindAdmin   = "admin"
)

// WebChatChannelType is the trusted adapter type allowed to originate
// model-driven boundary change proposals.
const WebChatChannelType = "pico"

// Processing purposes bound by memory_processing_grants.
const (
	PurposeChat        = "chat"
	PurposeToolForward = "tool_forward"
	PurposeSummary     = "summary"
	PurposeExtraction  = "llm_extraction"
	PurposeEmbedding   = "embedding"
	PurposeProactive   = "proactive"
)

// Data scopes supported by memory_processing_grants.
const (
	DataScopeLongTerm = "long_term"
	DataScopeSession  = "session"
	DataScopeAll      = "all"
)

var (
	// ErrActorBindingConflict is returned when BindActor would silently attach
	// an already-bound canonical actor (in an overlapping channel scope) to a
	// different owner principal without revoking the previous binding first.
	ErrActorBindingConflict = errors.New(
		"memstore: canonical actor is already bound to another owner in an overlapping channel scope; revoke the existing binding first",
	)
	// ErrActorDomainDenied is returned in enforced actor_binding_mode when the
	// caller's resolved owner principal does not match the target domain owner.
	ErrActorDomainDenied = errors.New(
		"memstore: actor principal does not own the target memory domain",
	)
	// ErrInvalidProcessingPurpose is returned when a grant purpose is outside
	// the supported allowlist.
	ErrInvalidProcessingPurpose = errors.New("memstore: unsupported processing grant purpose")
	// ErrInvalidDataScope is returned when a grant data_scope is outside the
	// supported allowlist.
	ErrInvalidDataScope = errors.New("memstore: unsupported processing grant data_scope")
)

// ValidProcessingPurposes lists all supported memory_processing_grants purposes.
func ValidProcessingPurposes() []string {
	return []string{
		PurposeChat,
		PurposeToolForward,
		PurposeSummary,
		PurposeExtraction,
		PurposeEmbedding,
		PurposeProactive,
	}
}

// IsValidProcessingPurpose reports whether p is a supported grant purpose.
func IsValidProcessingPurpose(p string) bool {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case PurposeChat, PurposeToolForward, PurposeSummary,
		PurposeExtraction, PurposeEmbedding, PurposeProactive:
		return true
	default:
		return false
	}
}

// NormalizeDataScope normalizes a processing grant data_scope value.
func NormalizeDataScope(s string) string {
	v := strings.ToLower(strings.TrimSpace(s))
	if v == "" {
		return DataScopeLongTerm
	}
	return v
}

// IsValidDataScope reports whether s is a supported data_scope value.
func IsValidDataScope(s string) bool {
	switch NormalizeDataScope(s) {
	case DataScopeLongTerm, DataScopeSession, DataScopeAll:
		return true
	default:
		return false
	}
}

// NormalizeCanonicalActor normalizes a canonical actor identifier for storage
// and lookup.
func NormalizeCanonicalActor(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// NormalizeChannelScope normalizes a channel scope identifier. Empty means all
// channels.
func NormalizeChannelScope(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// NormalizeRecipientRef normalizes a processing grant recipient reference.
func NormalizeRecipientRef(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// MemoryContext is the trusted caller context for every memory read or write.
// The host builds it from the real channel and session; model parameters can
// never widen it.
type MemoryContext struct {
	DomainID         string `json:"domain_id"`
	OwnerPrincipalID string `json:"owner_principal_id,omitempty"`
	ActorID          string `json:"actor_id,omitempty"` // canonical platform:id
	Channel          string `json:"channel,omitempty"`
	ChannelType      string `json:"channel_type,omitempty"`
	ChatKind         string `json:"chat_kind,omitempty"`
	SessionKey       string `json:"session_key,omitempty"`
	Purpose          string `json:"purpose,omitempty"`
	Timezone         string `json:"timezone,omitempty"`
	Now              int64  `json:"now,omitempty"`
}

// LegacyContext is the conservative context for maintenance code paths that
// predate ownership (CLI repair, migration tests). It reads only the isolated
// legacy domain, so an empty context can never behave like an administrator.
func LegacyContext() MemoryContext {
	return MemoryContext{
		DomainID: DomainLegacyUnassigned,
		ChatKind: ChatKindAdmin,
		Purpose:  "maintenance",
	}
}

// Normalize fills safe defaults. An empty domain never means "all domains".
func (mc MemoryContext) Normalize() MemoryContext {
	mc.DomainID = strings.TrimSpace(mc.DomainID)
	if mc.DomainID == "" {
		mc.DomainID = DomainLegacyUnassigned
	}
	if mc.Now == 0 {
		mc.Now = time.Now().UnixMilli()
	}
	return mc
}

// AllowsPrivate reports whether this context may read audience=private rows.
// Group and public chats are restricted to shared memory even on a private
// channel: "QQ is private" must not expose group members to personal memory.
func (mc MemoryContext) AllowsPrivate() bool {
	switch mc.ChatKind {
	case ChatKindPrivate, ChatKindAdmin, "":
		return true // "" keeps CLI/maintenance compatibility
	default:
		return false
	}
}

// Visibility is the read filter derived from a context.
type Visibility struct {
	DomainID       string
	IncludePrivate bool
	AllowedRealms  map[string]bool
	GroupScope     string
}

// VisibilityFor derives the read filter. fictional material stays out of work
// and group contexts; real material stays out of role-play unless inject is on.
func VisibilityFor(mc MemoryContext, cfg Config) Visibility {
	mc = mc.Normalize()
	v := Visibility{
		DomainID:       mc.DomainID,
		IncludePrivate: mc.AllowsPrivate(),
		AllowedRealms:  map[string]bool{RealmReal: true, RealmUnknown: true},
	}
	switch mc.ChatKind {
	case ChatKindGroup, ChatKindPublic:
		// Shared chats only see real facts that were explicitly marked public.
		v.AllowedRealms[RealmWork] = false
	case ChatKindAdmin, "":
		v.AllowedRealms[RealmFictional] = true
		v.AllowedRealms[RealmWork] = true
	}
	if cfg.InjectFictional && mc.ChatKind != ChatKindGroup && mc.ChatKind != ChatKindPublic {
		v.AllowedRealms[RealmFictional] = true
	}
	return v
}

// EntryVisible applies the channel/audience check to one entry. It is the
// post-read guard used by tools that already filtered in SQL.
func EntryVisible(e Entry, channel string, privateChannels []string) bool {
	return audienceAllowed(e.Audience, channel, privateChannels)
}

// secretTerms are never stored, even when the user asks: they cannot be
// rotated or audited from a memory row.
var secretTerms = []string{
	"密码", "验证码", "api key", "apikey", "secret key", "私钥",
	"银行卡号", "信用卡号", "身份证号", "cvv", "pin code", "口令",
	"password", "passwd", "client_secret", "refresh_token", "access_token",
	"bearer ", "private key", "-----begin ", "ghp_", "github_pat_", "xoxb-",
}

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bsk-[a-z0-9_-]{20,}`),
	regexp.MustCompile(`(?i)\bakia[a-z0-9]{16}\b`),
}

// sensitiveTerms raise the protection level of a write. They never lower it:
// the classifier can only make an entry more protected.
var sensitiveTerms = []string{
	"api key", "apikey", "token",
	"身份证", "银行卡", "护照号", "住址", "家庭住址", "定位",
	"自杀", "自残", "抑郁", "确诊", "病历", "用药", "怀孕",
}

// SensitivityForText returns "secret" for credentials, "sensitive" for
// health/location material, and "normal" otherwise. Automatic classification
// only escalates; it never marks something as safe.
func SensitivityForText(text string) string {
	lower := strings.ToLower(text)
	for _, term := range secretTerms {
		if strings.Contains(lower, term) {
			return SensitivitySecret
		}
	}
	for _, pattern := range secretPatterns {
		if pattern.MatchString(lower) {
			return SensitivitySecret
		}
	}
	for _, term := range sensitiveTerms {
		if strings.Contains(lower, term) {
			return SensitivitySensitive
		}
	}
	return SensitivityNormal
}

// Domain is one permission partition: owner plus normalized scope.
type Domain struct {
	DomainID         string `json:"domain_id"`
	OwnerPrincipalID string `json:"owner_principal_id,omitempty"`
	ScopeKey         string `json:"scope_key,omitempty"`
	Status           string `json:"status"`
	PolicyEpoch      int64  `json:"policy_epoch"`
	CreatedAt        int64  `json:"created_at"`
	UpdatedAt        int64  `json:"updated_at"`
}

// EnsureDomain creates or updates a domain. Only trusted management entry
// points may call it.
func (s *Store) EnsureDomain(ctx context.Context, d Domain) error {
	d.DomainID = strings.TrimSpace(d.DomainID)
	if d.DomainID == "" {
		return fmt.Errorf("memstore: domain id is required")
	}
	if d.Status == "" {
		d.Status = "active"
	}
	if d.PolicyEpoch <= 0 {
		d.PolicyEpoch = 1
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO memory_domains(domain_id,owner_principal_id,scope_key,status,policy_epoch,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?)
		 ON CONFLICT(domain_id) DO UPDATE SET
		   owner_principal_id=excluded.owner_principal_id,
		   scope_key=excluded.scope_key,
		   status=excluded.status,
		   policy_epoch=memory_domains.policy_epoch+1,
		   updated_at=excluded.updated_at`,
		d.DomainID, d.OwnerPrincipalID, d.ScopeKey, d.Status, d.PolicyEpoch, now, now)
	if err != nil {
		return err
	}
	return s.bumpRevisionLocked(ctx)
}

// GetDomain loads one domain.
func (s *Store) GetDomain(ctx context.Context, domainID string) (*Domain, error) {
	var d Domain
	err := s.db.QueryRowContext(ctx,
		`SELECT domain_id,owner_principal_id,scope_key,status,policy_epoch,created_at,updated_at
		 FROM memory_domains WHERE domain_id=?`, domainID).
		Scan(&d.DomainID, &d.OwnerPrincipalID, &d.ScopeKey, &d.Status, &d.PolicyEpoch, &d.CreatedAt, &d.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("memstore: domain %q not found", domainID)
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// ListDomains returns all domains for the dashboard.
func (s *Store) ListDomains(ctx context.Context) ([]Domain, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT domain_id,owner_principal_id,scope_key,status,policy_epoch,created_at,updated_at
		 FROM memory_domains ORDER BY domain_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Domain{}
	for rows.Next() {
		var d Domain
		if err := rows.Scan(&d.DomainID, &d.OwnerPrincipalID, &d.ScopeKey, &d.Status,
			&d.PolicyEpoch, &d.CreatedAt, &d.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ActorBinding maps a canonical channel identity to an owner. Bindings are
// revoked, never silently transferred.
type ActorBinding struct {
	ID               int64  `json:"id,omitempty"`
	CanonicalActor   string `json:"canonical_actor"`
	OwnerPrincipalID string `json:"owner_principal_id"`
	ChannelScope     string `json:"channel_scope,omitempty"`
	BindingRevision  int64  `json:"binding_revision"`
	Revoked          bool   `json:"revoked"`
	CreatedAt        int64  `json:"created_at"`
	UpdatedAt        int64  `json:"updated_at"`
}

// BindActor creates or re-activates a binding and increments its revision.
// It refuses to silently transfer an active canonical actor to a different
// owner principal in an overlapping channel scope.
func (s *Store) BindActor(ctx context.Context, b ActorBinding) error {
	b.CanonicalActor = NormalizeCanonicalActor(b.CanonicalActor)
	b.OwnerPrincipalID = strings.TrimSpace(b.OwnerPrincipalID)
	b.ChannelScope = NormalizeChannelScope(b.ChannelScope)
	if b.CanonicalActor == "" || b.OwnerPrincipalID == "" {
		return fmt.Errorf("memstore: canonical actor and owner are required")
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Refuse overlapping active bindings for a different owner principal so
	// ownership is never transferred implicitly.
	var conflictOwner, conflictScope string
	err = tx.QueryRowContext(ctx,
		`SELECT owner_principal_id, channel_scope FROM memory_actor_bindings
		 WHERE revoked=0
		   AND LOWER(canonical_actor)=?
		   AND owner_principal_id<>?
		   AND (channel_scope='' OR ?='' OR LOWER(channel_scope)=?)
		 LIMIT 1`,
		b.CanonicalActor, b.OwnerPrincipalID, b.ChannelScope, b.ChannelScope).
		Scan(&conflictOwner, &conflictScope)
	if err == nil {
		return fmt.Errorf("%w: actor=%q existing_owner=%q scope=%q",
			ErrActorBindingConflict, b.CanonicalActor, conflictOwner, conflictScope)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO memory_actor_bindings
		 (canonical_actor,owner_principal_id,channel_scope,binding_revision,revoked,created_at,updated_at)
		 VALUES(?,?,?,1,0,?,?)
		 ON CONFLICT(canonical_actor,owner_principal_id) DO UPDATE SET
		   channel_scope=excluded.channel_scope,
		   binding_revision=memory_actor_bindings.binding_revision+1,
		   revoked=0,
		   updated_at=excluded.updated_at`,
		b.CanonicalActor, b.OwnerPrincipalID, b.ChannelScope, now, now); err != nil {
		return err
	}
	var rev int64
	_ = tx.QueryRowContext(ctx,
		`SELECT binding_revision FROM memory_actor_bindings
		 WHERE canonical_actor=? AND owner_principal_id=?`,
		b.CanonicalActor, b.OwnerPrincipalID).Scan(&rev)
	if err := s.logOperation(ctx, tx, OperationLog{
		Operation:      "bind_actor",
		TargetEntryID:  b.CanonicalActor,
		Reason:         fmt.Sprintf("owner=%s scope=%s", b.OwnerPrincipalID, b.ChannelScope),
		ReasonCode:     "actor_binding_set",
		AffectedCount:  1,
		CreatedAt:      now,
		PolicyRevision: rev,
	}); err != nil {
		return err
	}
	if err := s.bumpRevision(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

// RevokeActorBinding revokes a binding and bumps its revision so old grants
// and queued work that reference the revision become invalid.
func (s *Store) RevokeActorBinding(ctx context.Context, canonicalActor, owner string) (int, error) {
	canonicalActor = NormalizeCanonicalActor(canonicalActor)
	owner = strings.TrimSpace(owner)
	if canonicalActor == "" || owner == "" {
		return 0, fmt.Errorf("memstore: canonical actor and owner are required")
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx,
		`UPDATE memory_actor_bindings
		 SET revoked=1, binding_revision=binding_revision+1, updated_at=?
		 WHERE LOWER(canonical_actor)=? AND owner_principal_id=? AND revoked=0`,
		now, canonicalActor, owner)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		var rev int64
		_ = tx.QueryRowContext(ctx,
			`SELECT binding_revision FROM memory_actor_bindings
			 WHERE LOWER(canonical_actor)=? AND owner_principal_id=? ORDER BY binding_revision DESC LIMIT 1`,
			canonicalActor, owner).Scan(&rev)
		if err := s.logOperation(ctx, tx, OperationLog{
			Operation:      "revoke_actor_binding",
			TargetEntryID:  canonicalActor,
			Reason:         fmt.Sprintf("owner=%s", owner),
			ReasonCode:     "actor_binding_revoked",
			AffectedCount:  int(n),
			CreatedAt:      now,
			PolicyRevision: rev,
		}); err != nil {
			return 0, err
		}
		if err := s.bumpRevision(ctx, tx); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int(n), nil
}

// ListActorBindings returns bindings for one owner, or all when owner is "".
func (s *Store) ListActorBindings(ctx context.Context, owner string) ([]ActorBinding, error) {
	q := `SELECT id,canonical_actor,owner_principal_id,channel_scope,binding_revision,revoked,created_at,updated_at
	      FROM memory_actor_bindings`
	args := []any{}
	if strings.TrimSpace(owner) != "" {
		q += ` WHERE owner_principal_id=?`
		args = append(args, strings.TrimSpace(owner))
	}
	q += ` ORDER BY updated_at DESC, id DESC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ActorBinding{}
	for rows.Next() {
		var b ActorBinding
		var revoked int
		if err := rows.Scan(&b.ID, &b.CanonicalActor, &b.OwnerPrincipalID, &b.ChannelScope,
			&b.BindingRevision, &revoked, &b.CreatedAt, &b.UpdatedAt); err != nil {
			return nil, err
		}
		b.Revoked = revoked == 1
		out = append(out, b)
	}
	return out, rows.Err()
}

// ResolveOwner returns the owner for a canonical actor across any channel, or
// "" when the actor is unbound. Unbound actors never fall back to an
// administrator view.
func (s *Store) ResolveOwner(ctx context.Context, canonicalActor string) (string, error) {
	return s.ResolveOwnerForChannel(ctx, canonicalActor, "")
}

// ResolveOwnerForChannel resolves the owner principal for a canonical actor on
// one channel. Exact channel_scope matches take precedence over global
// (empty-scope) bindings; unbound actors always return "".
func (s *Store) ResolveOwnerForChannel(ctx context.Context, canonicalActor, channel string) (string, error) {
	canonicalActor = NormalizeCanonicalActor(canonicalActor)
	if canonicalActor == "" {
		return "", nil
	}
	channel = NormalizeChannelScope(channel)
	var owner string
	var err error
	if channel == "" {
		err = s.db.QueryRowContext(ctx,
			`SELECT owner_principal_id FROM memory_actor_bindings
			 WHERE LOWER(canonical_actor)=? AND revoked=0
			 ORDER BY CASE WHEN channel_scope='' THEN 0 ELSE 1 END, binding_revision DESC LIMIT 1`,
			canonicalActor).Scan(&owner)
	} else {
		err = s.db.QueryRowContext(ctx,
			`SELECT owner_principal_id FROM memory_actor_bindings
			 WHERE LOWER(canonical_actor)=? AND revoked=0
			   AND (LOWER(channel_scope)=? OR channel_scope='')
			 ORDER BY CASE WHEN LOWER(channel_scope)=? AND channel_scope<>'' THEN 0 ELSE 1 END, binding_revision DESC LIMIT 1`,
			canonicalActor, channel, channel).Scan(&owner)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return owner, err
}

// ResolveUniqueDomainForOwner returns the domain ID owned by ownerPrincipalID
// only when there is exactly one active matching domain. Zero or multiple
// domains return "" (fail-closed, never guessing).
func (s *Store) ResolveUniqueDomainForOwner(ctx context.Context, ownerPrincipalID string) (string, error) {
	ownerPrincipalID = strings.TrimSpace(ownerPrincipalID)
	if ownerPrincipalID == "" {
		return "", nil
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT domain_id FROM memory_domains
		 WHERE status='active' AND owner_principal_id=?
		 LIMIT 2`,
		ownerPrincipalID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return "", err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if len(ids) == 1 {
		return ids[0], nil
	}
	return "", nil
}

// ProcessingGrant authorizes one purpose toward one concrete recipient.
// "Cloud is allowed" is not a grant; the recipient reference is resolved by
// the host, never by the model.
type ProcessingGrant struct {
	ID               int64  `json:"id,omitempty"`
	OwnerPrincipalID string `json:"owner_principal_id,omitempty"`
	DomainID         string `json:"domain_id,omitempty"`
	Purpose          string `json:"purpose"`
	RecipientRef     string `json:"recipient_ref"`
	DataScope        string `json:"data_scope,omitempty"`
	PolicyRevision   int64  `json:"policy_revision"`
	Revoked          bool   `json:"revoked"`
	CreatedAt        int64  `json:"created_at"`
	UpdatedAt        int64  `json:"updated_at"`
}

// ProcessingGrantCheckResult describes the outcome of a grant check for audit
// logging and dashboard dry-run simulation.
type ProcessingGrantCheckResult struct {
	Allowed          bool   `json:"allowed"`
	Mode             string `json:"mode,omitempty"`
	DomainID         string `json:"domain_id"`
	Purpose          string `json:"purpose"`
	RecipientRef     string `json:"recipient_ref"`
	EffectiveOwner   string `json:"effective_owner"`
	MatchedGrantID   int64  `json:"matched_grant_id,omitempty"`
	MatchedRecipient string `json:"matched_recipient,omitempty"`
	PolicyRevision   int64  `json:"policy_revision,omitempty"`
	Reason           string `json:"reason"`
}

// GrantProcessing records a processing grant.
func (s *Store) GrantProcessing(ctx context.Context, g ProcessingGrant) error {
	g.OwnerPrincipalID = strings.TrimSpace(g.OwnerPrincipalID)
	g.DomainID = strings.TrimSpace(g.DomainID)
	g.Purpose = strings.ToLower(strings.TrimSpace(g.Purpose))
	g.RecipientRef = NormalizeRecipientRef(g.RecipientRef)
	g.DataScope = NormalizeDataScope(g.DataScope)
	if g.Purpose == "" || g.RecipientRef == "" {
		return fmt.Errorf("memstore: purpose and recipient_ref are required")
	}
	if !IsValidProcessingPurpose(g.Purpose) {
		return fmt.Errorf("%w: %q", ErrInvalidProcessingPurpose, g.Purpose)
	}
	if !IsValidDataScope(g.DataScope) {
		return fmt.Errorf("%w: %q", ErrInvalidDataScope, g.DataScope)
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO memory_processing_grants
		 (owner_principal_id,domain_id,purpose,recipient_ref,data_scope,policy_revision,revoked,created_at,updated_at)
		 VALUES(?,?,?,?,?,1,0,?,?)
		 ON CONFLICT(owner_principal_id,domain_id,purpose,recipient_ref) DO UPDATE SET
		   data_scope=excluded.data_scope,
		   policy_revision=memory_processing_grants.policy_revision+1,
		   revoked=0,
		   updated_at=excluded.updated_at`,
		g.OwnerPrincipalID, g.DomainID, g.Purpose, g.RecipientRef, g.DataScope, now, now); err != nil {
		return err
	}
	var rev int64
	_ = tx.QueryRowContext(ctx,
		`SELECT policy_revision FROM memory_processing_grants
		 WHERE owner_principal_id=? AND domain_id=? AND purpose=? AND recipient_ref=?`,
		g.OwnerPrincipalID, g.DomainID, g.Purpose, g.RecipientRef).Scan(&rev)
	if err := s.logOperation(ctx, tx, OperationLog{
		Operation:      "grant_processing",
		TargetEntryID:  g.Purpose + ":" + g.RecipientRef,
		Reason:         fmt.Sprintf("owner=%s domain=%s scope=%s", g.OwnerPrincipalID, g.DomainID, g.DataScope),
		ReasonCode:     "processing_grant_set",
		AffectedCount:  1,
		CreatedAt:      now,
		PolicyRevision: rev,
	}); err != nil {
		return err
	}
	if err := s.bumpRevision(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

// RevokeProcessing revokes grants for one purpose. An empty recipient revokes
// every recipient for that purpose.
func (s *Store) RevokeProcessing(ctx context.Context, owner, domain, purpose, recipient string) (int, error) {
	owner = strings.TrimSpace(owner)
	domain = strings.TrimSpace(domain)
	purpose = strings.ToLower(strings.TrimSpace(purpose))
	recipient = NormalizeRecipientRef(recipient)
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	q := `UPDATE memory_processing_grants SET revoked=1, policy_revision=policy_revision+1, updated_at=?
	      WHERE revoked=0 AND owner_principal_id=? AND purpose=?`
	args := []any{now, owner, purpose}
	if domain != "" {
		q += ` AND domain_id=?`
		args = append(args, domain)
	}
	if recipient != "" {
		q += ` AND recipient_ref=?`
		args = append(args, recipient)
	}
	res, err := tx.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		if err := s.logOperation(ctx, tx, OperationLog{
			Operation:     "revoke_processing_grant",
			TargetEntryID: purpose + ":" + recipient,
			Reason:        fmt.Sprintf("owner=%s domain=%s", owner, domain),
			ReasonCode:    "processing_grant_revoked",
			AffectedCount: int(n),
			CreatedAt:     now,
		}); err != nil {
			return 0, err
		}
		if err := s.bumpRevision(ctx, tx); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int(n), nil
}

// RevokeProcessingByID revokes a single grant by primary key ID.
func (s *Store) RevokeProcessingByID(ctx context.Context, id int64) (int, error) {
	if id <= 0 {
		return 0, fmt.Errorf("memstore: valid grant id is required")
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var owner, domain, purpose, recipient string
	var rev int64
	err = tx.QueryRowContext(ctx,
		`SELECT owner_principal_id, domain_id, purpose, recipient_ref, policy_revision
		 FROM memory_processing_grants WHERE id=? AND revoked=0`, id).
		Scan(&owner, &domain, &purpose, &recipient, &rev)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE memory_processing_grants
		 SET revoked=1, policy_revision=policy_revision+1, updated_at=?
		 WHERE id=? AND revoked=0`,
		now, id)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		if err := s.logOperation(ctx, tx, OperationLog{
			Operation:      "revoke_processing_grant",
			TargetEntryID:  purpose + ":" + recipient,
			Reason:         fmt.Sprintf("id=%d owner=%s domain=%s", id, owner, domain),
			ReasonCode:     "processing_grant_revoked",
			AffectedCount:  int(n),
			CreatedAt:      now,
			PolicyRevision: rev + 1,
		}); err != nil {
			return 0, err
		}
		if err := s.bumpRevision(ctx, tx); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int(n), nil
}

// ListProcessingGrants returns grants for the dashboard.
func (s *Store) ListProcessingGrants(ctx context.Context, owner string) ([]ProcessingGrant, error) {
	q := `SELECT id,owner_principal_id,domain_id,purpose,recipient_ref,data_scope,policy_revision,revoked,created_at,updated_at
	      FROM memory_processing_grants`
	args := []any{}
	if strings.TrimSpace(owner) != "" {
		q += ` WHERE owner_principal_id=?`
		args = append(args, strings.TrimSpace(owner))
	}
	q += ` ORDER BY updated_at DESC, id DESC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProcessingGrant{}
	for rows.Next() {
		var g ProcessingGrant
		var revoked int
		if err := rows.Scan(&g.ID, &g.OwnerPrincipalID, &g.DomainID, &g.Purpose, &g.RecipientRef,
			&g.DataScope, &g.PolicyRevision, &revoked, &g.CreatedAt, &g.UpdatedAt); err != nil {
			return nil, err
		}
		g.Revoked = revoked == 1
		out = append(out, g)
	}
	return out, rows.Err()
}

// recipientCandidates returns ordered recipient match candidates (exact first,
// then parent prefix) for one processing purpose.
func recipientCandidates(purpose, recipient string) []string {
	ref := NormalizeRecipientRef(recipient)
	if ref == "" {
		return nil
	}
	out := []string{ref}
	switch purpose {
	case PurposeChat, PurposeEmbedding, PurposeExtraction, PurposeSummary:
		if idx := strings.Index(ref, "/"); idx > 0 {
			parent := strings.TrimSpace(ref[:idx])
			if parent != "" && parent != ref {
				out = append(out, parent)
			}
		}
	case PurposeToolForward, PurposeProactive:
		if strings.HasPrefix(ref, "channel:") {
			rest := strings.TrimPrefix(ref, "channel:")
			if idx := strings.Index(rest, ":"); idx > 0 {
				parent := "channel:" + rest[:idx]
				if parent != ref {
					out = append(out, parent)
				}
			}
		}
	}
	return out
}

// CheckProcessingGrant checks whether a live grant authorizes purpose toward
// recipient for the exact effective owner and domain (exact domain preferred
// over wildcard domain_id=”).
func (s *Store) CheckProcessingGrant(
	ctx context.Context,
	owner, domain, purpose, recipient string,
) (ProcessingGrantCheckResult, error) {
	owner = strings.TrimSpace(owner)
	domain = strings.TrimSpace(domain)
	purpose = strings.ToLower(strings.TrimSpace(purpose))
	normRecipient := NormalizeRecipientRef(recipient)
	res := ProcessingGrantCheckResult{
		DomainID:       domain,
		Purpose:        purpose,
		RecipientRef:   normRecipient,
		EffectiveOwner: owner,
	}
	if !IsValidProcessingPurpose(purpose) {
		res.Reason = "invalid_purpose"
		return res, nil
	}
	candidates := recipientCandidates(purpose, normRecipient)
	if len(candidates) == 0 {
		res.Reason = "empty_recipient"
		return res, nil
	}
	for _, candidate := range candidates {
		var id, rev int64
		var matchedRecipient string
		err := s.db.QueryRowContext(ctx,
			`SELECT id, recipient_ref, policy_revision FROM memory_processing_grants
			 WHERE revoked=0 AND owner_principal_id=? AND purpose=? AND LOWER(recipient_ref)=?
			   AND (domain_id='' OR domain_id=?)
			 ORDER BY CASE WHEN domain_id=? AND domain_id<>'' THEN 0 ELSE 1 END, policy_revision DESC, id DESC
			 LIMIT 1`,
			owner, purpose, candidate, domain, domain).
			Scan(&id, &matchedRecipient, &rev)
		if err == nil {
			res.Allowed = true
			res.MatchedGrantID = id
			res.MatchedRecipient = matchedRecipient
			res.PolicyRevision = rev
			res.Reason = "matched_grant"
			return res, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return res, err
		}
	}
	res.Reason = "no_matching_grant"
	return res, nil
}

// EvaluateProcessingGrant resolves the effective owner from the target domain
// (decision 2A: empty domain owner matches installation-level grants with
// owner_principal_id=”; named domain owner strictly matches only that owner)
// and evaluates the live grant table according to the store's grants mode.
func (s *Store) EvaluateProcessingGrant(
	ctx context.Context,
	domainID, purpose, recipient string,
) (ProcessingGrantCheckResult, error) {
	domainID = strings.TrimSpace(domainID)
	if domainID == "" {
		domainID = DomainLegacyUnassigned
	}
	mode := s.ProcessingGrantsMode()
	effectiveOwner := ""
	if d, err := s.GetDomain(ctx, domainID); err == nil && d != nil {
		effectiveOwner = strings.TrimSpace(d.OwnerPrincipalID)
	}
	check, err := s.CheckProcessingGrant(ctx, effectiveOwner, domainID, purpose, recipient)
	check.Mode = mode
	if err != nil {
		return check, err
	}
	if mode == GovernanceModeOff {
		check.Allowed = true
		check.Reason = "grants_mode_off"
		return check, nil
	}
	return check, nil
}

// HasProcessingGrant reports whether a live grant exists for purpose+recipient.
// Memory egress must call it at the actual send point, not only at turn start.
func (s *Store) HasProcessingGrant(ctx context.Context, owner, domain, purpose, recipient string) (bool, error) {
	res, err := s.CheckProcessingGrant(ctx, owner, domain, purpose, recipient)
	return res.Allowed, err
}

// CheckActorDomainAccess enforces memory_actor_bindings ownership checks
// against domains that declare a non-empty owner_principal_id.
// In "off" mode it allows immediately; in "audit" mode it logs a content-free
// warning and allows; in "enforced" mode it returns ErrActorDomainDenied.
func (s *Store) CheckActorDomainAccess(ctx context.Context, mc MemoryContext) error {
	mode := s.ActorBindingMode()
	if mode == GovernanceModeOff {
		return nil
	}
	mc = mc.Normalize()
	if mc.ChatKind == ChatKindAdmin {
		return nil
	}
	var domainOwner string
	err := s.db.QueryRowContext(ctx,
		`SELECT owner_principal_id FROM memory_domains WHERE domain_id=?`,
		mc.DomainID).Scan(&domainOwner)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		logger.WarnCF("memory", "actor domain lookup failed", map[string]any{
			"mode":      mode,
			"domain_id": mc.DomainID,
			"error":     err.Error(),
		})
		if mode == GovernanceModeEnforced {
			return fmt.Errorf("%w: domain=%q", ErrActorDomainDenied, mc.DomainID)
		}
		return nil
	}
	domainOwner = strings.TrimSpace(domainOwner)
	if domainOwner == "" {
		return nil
	}
	callerOwner := strings.TrimSpace(mc.OwnerPrincipalID)
	if callerOwner != "" && callerOwner == domainOwner {
		return nil
	}
	logger.WarnCF("memory", "actor domain ownership mismatch", map[string]any{
		"mode":        mode,
		"domain_id":   mc.DomainID,
		"chat_kind":   mc.ChatKind,
		"purpose":     mc.Purpose,
		"actor_bound": callerOwner != "",
		"channel":     mc.Channel,
	})
	if mode == GovernanceModeEnforced {
		return fmt.Errorf("%w: domain=%q", ErrActorDomainDenied, mc.DomainID)
	}
	return nil
}

// bumpRevisionLocked increments meta revision without holding a transaction.
func (s *Store) bumpRevisionLocked(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx,
		`UPDATE meta SET value = CAST(CAST(value AS INTEGER)+1 AS TEXT) WHERE key='revision'`); err != nil {
		return err
	}
	s.revision.Add(1)
	return nil
}
