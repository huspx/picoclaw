package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/memstore"
	"github.com/sipeed/picoclaw/pkg/providers"
)

// ErrMemoryEgressDenied is a non-retryable policy refusal. A provider that is
// not authorized to receive long-term memory must not be called, and a
// fallback chain must not silently route the same request to another
// unlisted provider (FR-28/FR-30, §10.7).
var ErrMemoryEgressDenied = errors.New("memory egress denied")

type memoryEgressDeniedError struct {
	provider     string
	model        string
	purpose      string
	domainID     string
	recipientRef string
	reason       string
}

func (e *memoryEgressDeniedError) Error() string {
	if e.purpose != "" && e.reason == "grant_denied" {
		return fmt.Sprintf("%s: missing processing grant for domain=%q purpose=%q recipient=%q",
			ErrMemoryEgressDenied, e.domainID, e.purpose, e.recipientRef)
	}
	return fmt.Sprintf("%s: provider %q model %q is not in memory.allowed_chat_recipients",
		ErrMemoryEgressDenied, e.provider, e.model)
}

func (e *memoryEgressDeniedError) Unwrap() error {
	return ErrMemoryEgressDenied
}

// NonFallback marks policy denials so fallback chains abort immediately
// without calling any subsequent candidate.
func (e *memoryEgressDeniedError) NonFallback() bool {
	return true
}

// checkMemoryEgress enforces memory.allowed_chat_recipients at the actual
// send point. An empty list is compatibility mode for existing deployments;
// once the owner lists recipients, every model request that can carry memory
// must match one of them.
//
// The legacy path keeps the pre-existing gate (memory enabled and non-zero
// budget). Session-derived content uses checkMemoryEgressFor with
// sessionDerived=true, which cannot be disabled by turning memory off or
// setting its budget to zero.
func (p *Pipeline) checkMemoryEgress(providerName, model string) error {
	return p.checkMemoryEgressFor(providerName, model, false)
}

func (p *Pipeline) checkMemoryEgressFor(providerName, model string, sessionDerived bool) error {
	if p == nil {
		return nil
	}
	return checkMemoryEgressFor(p.Cfg, providerName, model, sessionDerived)
}

func checkMemoryEgressFor(cfg *config.Config, providerName, model string, sessionDerived bool) error {
	if cfg == nil {
		return nil
	}
	if !sessionDerived && (!cfg.Memory.Enabled || cfg.Memory.BudgetTokens <= 0) {
		return nil
	}
	allowed := cfg.Memory.AllowedChatRecipients
	if len(allowed) == 0 {
		return nil
	}
	providerName = strings.TrimSpace(providerName)
	model = strings.TrimSpace(model)
	for _, raw := range allowed {
		a := strings.TrimSpace(raw)
		if a == "" {
			continue
		}
		if strings.EqualFold(a, providerName) ||
			(model != "" && strings.EqualFold(a, providerName+"/"+model)) {
			return nil
		}
	}
	logger.WarnCF("agent", "memory egress denied by recipient allow-list", map[string]any{
		"provider": providerName,
		"model":    model,
	})
	return &memoryEgressDeniedError{
		provider: providerName,
		model:    model,
	}
}

// agentPrimaryRecipient returns the configured provider/model identity used by
// the agent's primary candidate. Background paths that do not carry a
// FallbackCandidate still need the same recipient identity for policy checks.
func agentPrimaryRecipient(agent *AgentInstance) (providerName, model string) {
	if agent == nil {
		return "", ""
	}
	model = strings.TrimSpace(agent.Model)
	if len(agent.Candidates) > 0 {
		candidate := agent.Candidates[0]
		providerName = strings.TrimSpace(candidate.Provider)
		if candidateModel := strings.TrimSpace(candidate.Model); candidateModel != "" {
			model = candidateModel
		}
	}
	return providerName, model
}

// messagesCarryMemoryContext reports whether the assembled prompt includes
// long-term memory or conversation-summary blocks. Those calls must remain
// subject to recipient policy even when memory.enabled is false or the memory
// budget is zero.
func messagesCarryMemoryContext(messages []providers.Message) bool {
	for _, msg := range messages {
		for _, part := range msg.SystemParts {
			switch part.PromptSlot {
			case string(PromptSlotMemory), string(PromptSlotSummary):
				return true
			}
		}
	}
	return false
}

// memoryEgressRequest describes one real outbound memory send-point check.
type memoryEgressRequest struct {
	DomainID       string
	Purpose        string
	Provider       string
	Model          string
	RecipientRef   string
	SessionDerived bool
}

func formatProviderRecipientRef(providerName, model string) string {
	p := strings.ToLower(strings.TrimSpace(providerName))
	m := strings.ToLower(strings.TrimSpace(model))
	if p == "" {
		return m
	}
	if m == "" {
		return p
	}
	return p + "/" + m
}

func formatChannelRecipientRef(channel, chatID string) string {
	ch := strings.ToLower(strings.TrimSpace(channel))
	id := strings.ToLower(strings.TrimSpace(chatID))
	if ch == "" {
		return ""
	}
	if id == "" {
		return "channel:" + ch
	}
	return "channel:" + ch + ":" + id
}

func formatToolRecipientRef(toolName string) string {
	name := strings.ToLower(strings.TrimSpace(toolName))
	if name == "" {
		return ""
	}
	return "tool:" + name
}

func (al *AgentLoop) memoryStoreForAgent(agent *AgentInstance) *memstore.Store {
	if al == nil {
		return nil
	}
	cfg := al.GetConfig()
	if cfg == nil || !cfg.Memory.Enabled {
		return nil
	}
	workspace := ""
	if agent != nil {
		workspace = strings.TrimSpace(agent.Workspace)
	}
	if workspace == "" {
		workspace = strings.TrimSpace(cfg.Agents.Defaults.Workspace)
	}
	if workspace == "" {
		return nil
	}
	st, err := memstore.OpenForWorkspace(workspace, memstoreConfigFrom(cfg.Memory))
	if err != nil {
		return nil
	}
	return st
}

// checkMemoryEgressWithGrant enforces both the global
// memory.allowed_chat_recipients allow-list (for model recipients) and
// memory_processing_grants (when processing_grants_mode is "audit" or
// "enforced") at the actual send point. Grants are read directly from SQLite
// WAL so revocations take effect immediately.
func checkMemoryEgressWithGrant(
	ctx context.Context,
	cfg *config.Config,
	store *memstore.Store,
	req memoryEgressRequest,
) error {
	if cfg == nil {
		return nil
	}
	if !req.SessionDerived && (!cfg.Memory.Enabled || cfg.Memory.BudgetTokens <= 0) {
		return nil
	}
	if req.Purpose != memstore.PurposeToolForward && req.Purpose != memstore.PurposeProactive {
		if err := checkMemoryEgressFor(cfg, req.Provider, req.Model, req.SessionDerived); err != nil {
			return err
		}
	}
	mode := memstore.NormalizeGovernanceMode(cfg.Memory.ProcessingGrantsMode)
	if mode == memstore.GovernanceModeOff {
		return nil
	}
	recipientRef := strings.TrimSpace(req.RecipientRef)
	if recipientRef == "" {
		recipientRef = formatProviderRecipientRef(req.Provider, req.Model)
	}
	domainID := strings.TrimSpace(req.DomainID)
	if domainID == "" {
		domainID = memstore.DomainLegacyUnassigned
	}
	if store == nil {
		workspace := strings.TrimSpace(cfg.Agents.Defaults.Workspace)
		if workspace != "" {
			if st, err := memstore.OpenForWorkspace(workspace, memstoreConfigFrom(cfg.Memory)); err == nil {
				store = st
			}
		}
	}
	if store == nil || store.PendingMigration() {
		logger.WarnCF("memory", "memory processing grant check unavailable", map[string]any{
			"mode":      mode,
			"domain_id": domainID,
			"purpose":   req.Purpose,
			"recipient": recipientRef,
		})
		if mode == memstore.GovernanceModeEnforced {
			return &memoryEgressDeniedError{
				provider:     req.Provider,
				model:        req.Model,
				purpose:      req.Purpose,
				domainID:     domainID,
				recipientRef: recipientRef,
				reason:       "grant_denied",
			}
		}
		return nil
	}
	store.SetProcessingGrantsMode(mode)
	check, err := store.EvaluateProcessingGrant(ctx, domainID, req.Purpose, recipientRef)
	if err != nil {
		logger.WarnCF("memory", "memory processing grant evaluation failed", map[string]any{
			"mode":      mode,
			"domain_id": domainID,
			"purpose":   req.Purpose,
			"recipient": recipientRef,
			"error":     err.Error(),
		})
		if mode == memstore.GovernanceModeEnforced {
			return &memoryEgressDeniedError{
				provider:     req.Provider,
				model:        req.Model,
				purpose:      req.Purpose,
				domainID:     domainID,
				recipientRef: recipientRef,
				reason:       "grant_denied",
			}
		}
		return nil
	}
	if check.Allowed {
		return nil
	}
	logger.WarnCF("memory", "memory processing grant denied", map[string]any{
		"mode":            mode,
		"domain_id":       domainID,
		"purpose":         req.Purpose,
		"recipient":       recipientRef,
		"effective_owner": check.EffectiveOwner,
		"reason":          check.Reason,
	})
	if mode == memstore.GovernanceModeEnforced {
		return &memoryEgressDeniedError{
			provider:     req.Provider,
			model:        req.Model,
			purpose:      req.Purpose,
			domainID:     domainID,
			recipientRef: recipientRef,
			reason:       "grant_denied",
		}
	}
	return nil
}

// checkActiveCandidateEgress is the guard used by paths that only know the
// selected candidate list (streaming, retries).
func (p *Pipeline) checkActiveCandidateEgress(exec *turnExecution) error {
	return p.checkActiveCandidateEgressFor(exec, false)
}

func (p *Pipeline) checkActiveCandidateEgressFor(exec *turnExecution, sessionDerived bool) error {
	if exec == nil || len(exec.activeCandidates) == 0 {
		return nil
	}
	primary := exec.activeCandidates[0]
	return p.checkMemoryEgressFor(primary.Provider, primary.Model, sessionDerived)
}

// checkSingleTargetEgressFor enforces egress policy for direct single-provider
// calls (streaming and non-fallback Chat). It covers both activeCandidates[0]
// and standalone activeModelConfig targets when no candidates are attached.
func (p *Pipeline) checkSingleTargetEgressFor(exec *turnExecution, sessionDerived bool) error {
	return p.checkSingleTargetEgressWithGrant(context.Background(), exec, sessionDerived)
}

func (p *Pipeline) checkSingleTargetEgressWithGrant(
	ctx context.Context,
	exec *turnExecution,
	sessionDerived bool,
) error {
	if p == nil || exec == nil {
		return nil
	}
	var providerName, model string
	if len(exec.activeCandidates) > 0 {
		providerName = exec.activeCandidates[0].Provider
		model = exec.activeCandidates[0].Model
	} else if exec.activeModelConfig != nil {
		providerName = exec.activeModelConfig.Provider
		model = exec.llmModel
	} else {
		return nil
	}
	var store *memstore.Store
	if p.al != nil {
		store = p.al.memoryStoreForAgent(exec.agent)
	}
	return checkMemoryEgressWithGrant(ctx, p.Cfg, store, memoryEgressRequest{
		DomainID:       exec.domainID,
		Purpose:        memstore.PurposeChat,
		Provider:       providerName,
		Model:          model,
		SessionDerived: sessionDerived,
	})
}
