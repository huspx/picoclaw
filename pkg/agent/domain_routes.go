// PicoClaw - Ultra-lightweight personal AI agent

package agent

import (
	"context"
	"strings"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/identity"
	"github.com/sipeed/picoclaw/pkg/memstore"
)

// resolveActorID returns the canonical actor identifier for memory operations.
// When identity links match channel+senderID, the linked canonical name is
// returned; otherwise it falls back to "platform:id" (or raw senderID).
func resolveActorID(channel, senderID string, links map[string][]string) string {
	senderID = strings.TrimSpace(senderID)
	if senderID == "" {
		return ""
	}
	if linked := identity.ResolveLinkedID(channel, senderID, links); linked != "" {
		return strings.ToLower(linked)
	}
	if canonical := identity.BuildCanonicalID(channel, senderID); canonical != "" {
		return canonical
	}
	return senderID
}

// resolveTurnMemoryIdentity derives the host-owned domain, canonical actor and
// bound owner principal for one inbound turn. Model parameters never supply
// any of these fields.
func resolveTurnMemoryIdentity(
	ctx context.Context,
	cfg *config.Config,
	store *memstore.Store,
	channel, chatID, senderID string,
) (domainID, actorID, ownerPrincipalID string) {
	domainID = memstore.DomainLegacyUnassigned
	if cfg == nil {
		return domainID, "", ""
	}
	domainID = resolveDomainRoute(cfg.Memory.DomainRoutes, channel, chatID)
	channel = strings.TrimSpace(channel)
	senderID = strings.TrimSpace(senderID)
	actorID = resolveActorID(channel, senderID, cfg.Session.IdentityLinks)
	if store == nil || store.PendingMigration() {
		return domainID, actorID, ""
	}
	if senderID != "" {
		// Try exact platform:id first, then the linked canonical name if different.
		candidates := make([]string, 0, 2)
		if canonical := identity.BuildCanonicalID(channel, senderID); canonical != "" {
			candidates = append(candidates, canonical)
		}
		if actorID != "" && (len(candidates) == 0 || !strings.EqualFold(actorID, candidates[0])) {
			candidates = append(candidates, actorID)
		}
		for _, candidate := range candidates {
			owner, err := store.ResolveOwnerForChannel(ctx, candidate, channel)
			if err == nil && strings.TrimSpace(owner) != "" {
				ownerPrincipalID = strings.TrimSpace(owner)
				actorID = memstore.NormalizeCanonicalActor(candidate)
				break
			}
		}
	}
	if domainID == memstore.DomainLegacyUnassigned &&
		cfg.Memory.ActorBindingDomainFallback &&
		ownerPrincipalID != "" {
		if unique, err := store.ResolveUniqueDomainForOwner(ctx, ownerPrincipalID); err == nil && unique != "" {
			domainID = unique
		}
	}
	return domainID, actorID, ownerPrincipalID
}

// resolveDomainRoute picks the memory domain for one inbound request from the
// owner-configured routes. Precedence: exact channel+chat_id, then a
// channel-wide route, then the isolated legacy_unassigned partition. The
// model never supplies a domain: routing is host configuration only.
func resolveDomainRoute(routes []config.DomainRoute, channel, chatID string) string {
	channel = strings.TrimSpace(channel)
	chatID = strings.TrimSpace(chatID)
	if channel == "" {
		return memstore.DomainLegacyUnassigned
	}
	channelWide := ""
	for _, route := range routes {
		if !strings.EqualFold(strings.TrimSpace(route.Channel), channel) {
			continue
		}
		domain := strings.TrimSpace(route.DomainID)
		if domain == "" {
			continue
		}
		routeChat := strings.TrimSpace(route.ChatID)
		switch {
		case routeChat == "":
			if channelWide == "" {
				channelWide = domain
			}
		case chatID != "" && routeChat == chatID:
			// Exact match wins immediately.
			return domain
		}
	}
	if channelWide != "" {
		return channelWide
	}
	return memstore.DomainLegacyUnassigned
}
