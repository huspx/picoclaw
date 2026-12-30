package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/sipeed/picoclaw/pkg/memstore"
)

func (h *Handler) handleMemoryActorBindings(w http.ResponseWriter, r *http.Request) {
	svc, _, _, err := h.memoryService()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	owner := strings.TrimSpace(r.URL.Query().Get("owner"))
	includeRevoked := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("include_revoked")), "true") ||
		strings.TrimSpace(r.URL.Query().Get("include_revoked")) == "1"
	bindings, err := svc.ListActorBindings(r.Context(), dashboardMemoryContext(), owner)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !includeRevoked {
		filtered := make([]memstore.ActorBinding, 0, len(bindings))
		for _, b := range bindings {
			if !b.Revoked {
				filtered = append(filtered, b)
			}
		}
		bindings = filtered
	}
	writeJSON(w, http.StatusOK, map[string]any{"bindings": bindings})
}

func (h *Handler) handleMemoryBindActor(w http.ResponseWriter, r *http.Request) {
	svc, _, _, err := h.memoryService()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	in, err := decodeBody[struct {
		CanonicalActor   string `json:"canonical_actor"`
		OwnerPrincipalID string `json:"owner_principal_id"`
		ChannelScope     string `json:"channel_scope"`
	}](w, r)
	if err != nil {
		status := http.StatusBadRequest
		if isBodyTooLarge(err) {
			status = http.StatusRequestEntityTooLarge
		}
		writeError(w, status, err.Error())
		return
	}
	binding := memstore.ActorBinding{
		CanonicalActor:   in.CanonicalActor,
		OwnerPrincipalID: in.OwnerPrincipalID,
		ChannelScope:     in.ChannelScope,
	}
	if err := svc.BindActor(r.Context(), dashboardMemoryContext(), binding); err != nil {
		if errors.Is(err, memstore.ErrActorBindingConflict) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	bindings, err := svc.ListActorBindings(r.Context(), dashboardMemoryContext(), in.OwnerPrincipalID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	normActor := memstore.NormalizeCanonicalActor(in.CanonicalActor)
	for _, b := range bindings {
		if b.CanonicalActor == normActor && b.OwnerPrincipalID == strings.TrimSpace(in.OwnerPrincipalID) {
			writeJSON(w, http.StatusCreated, b)
			return
		}
	}
	writeJSON(w, http.StatusCreated, binding)
}

func (h *Handler) handleMemoryRevokeActorBinding(w http.ResponseWriter, r *http.Request) {
	svc, _, _, err := h.memoryService()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	in, err := decodeBody[struct {
		CanonicalActor   string `json:"canonical_actor"`
		OwnerPrincipalID string `json:"owner_principal_id"`
	}](w, r)
	if err != nil {
		status := http.StatusBadRequest
		if isBodyTooLarge(err) {
			status = http.StatusRequestEntityTooLarge
		}
		writeError(w, status, err.Error())
		return
	}
	n, err := svc.RevokeActorBinding(r.Context(), dashboardMemoryContext(), in.CanonicalActor, in.OwnerPrincipalID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": n})
}

func (h *Handler) handleMemoryProcessingGrants(w http.ResponseWriter, r *http.Request) {
	svc, _, _, err := h.memoryService()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	owner := strings.TrimSpace(r.URL.Query().Get("owner"))
	purpose := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("purpose")))
	domainID := strings.TrimSpace(r.URL.Query().Get("domain_id"))
	includeRevoked := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("include_revoked")), "true") ||
		strings.TrimSpace(r.URL.Query().Get("include_revoked")) == "1"
	grants, err := svc.ListProcessingGrants(r.Context(), dashboardMemoryContext(), owner)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	filtered := make([]memstore.ProcessingGrant, 0, len(grants))
	for _, g := range grants {
		if !includeRevoked && g.Revoked {
			continue
		}
		if purpose != "" && !strings.EqualFold(g.Purpose, purpose) {
			continue
		}
		if domainID != "" && g.DomainID != domainID {
			continue
		}
		filtered = append(filtered, g)
	}
	writeJSON(w, http.StatusOK, map[string]any{"grants": filtered})
}

func (h *Handler) handleMemoryGrantProcessing(w http.ResponseWriter, r *http.Request) {
	svc, _, _, err := h.memoryService()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	in, err := decodeBody[struct {
		OwnerPrincipalID string `json:"owner_principal_id"`
		DomainID         string `json:"domain_id"`
		Purpose          string `json:"purpose"`
		RecipientRef     string `json:"recipient_ref"`
		DataScope        string `json:"data_scope"`
	}](w, r)
	if err != nil {
		status := http.StatusBadRequest
		if isBodyTooLarge(err) {
			status = http.StatusRequestEntityTooLarge
		}
		writeError(w, status, err.Error())
		return
	}
	grant := memstore.ProcessingGrant{
		OwnerPrincipalID: in.OwnerPrincipalID,
		DomainID:         in.DomainID,
		Purpose:          in.Purpose,
		RecipientRef:     in.RecipientRef,
		DataScope:        in.DataScope,
	}
	if err := svc.GrantProcessing(r.Context(), dashboardMemoryContext(), grant); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	grants, err := svc.ListProcessingGrants(
		r.Context(),
		dashboardMemoryContext(),
		strings.TrimSpace(in.OwnerPrincipalID),
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	normPurpose := strings.ToLower(strings.TrimSpace(in.Purpose))
	normRecipient := memstore.NormalizeRecipientRef(in.RecipientRef)
	for _, g := range grants {
		if g.OwnerPrincipalID == strings.TrimSpace(in.OwnerPrincipalID) &&
			g.DomainID == strings.TrimSpace(in.DomainID) &&
			g.Purpose == normPurpose &&
			g.RecipientRef == normRecipient {
			writeJSON(w, http.StatusCreated, g)
			return
		}
	}
	writeJSON(w, http.StatusCreated, grant)
}

func (h *Handler) handleMemoryRevokeProcessingGrant(w http.ResponseWriter, r *http.Request) {
	svc, _, _, err := h.memoryService()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid grant id")
		return
	}
	n, err := svc.RevokeProcessingByID(r.Context(), dashboardMemoryContext(), id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": n})
}

func (h *Handler) handleMemorySimulateProcessingGrant(w http.ResponseWriter, r *http.Request) {
	svc, _, _, err := h.memoryService()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	in, err := decodeBody[struct {
		DomainID     string `json:"domain_id"`
		Purpose      string `json:"purpose"`
		RecipientRef string `json:"recipient_ref"`
	}](w, r)
	if err != nil {
		status := http.StatusBadRequest
		if isBodyTooLarge(err) {
			status = http.StatusRequestEntityTooLarge
		}
		writeError(w, status, err.Error())
		return
	}
	if !memstore.IsValidProcessingPurpose(in.Purpose) {
		writeError(w, http.StatusBadRequest, memstore.ErrInvalidProcessingPurpose.Error())
		return
	}
	if strings.TrimSpace(in.RecipientRef) == "" {
		writeError(w, http.StatusBadRequest, "recipient_ref is required")
		return
	}
	result, err := svc.EvaluateProcessingGrant(r.Context(), in.DomainID, in.Purpose, in.RecipientRef)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, result)
}
