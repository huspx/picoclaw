package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/routing"
)

type agentsDefaultsSummary struct {
	Workspace      string   `json:"workspace"`
	ModelName      string   `json:"model_name"`
	ModelFallbacks []string `json:"model_fallbacks"`
}

type agentRefSummary struct {
	Channels      []string `json:"channels"`
	DispatchRules []string `json:"dispatch_rules"`
}

type agentsResponse struct {
	Agents        []config.AgentConfig       `json:"agents"`
	ImplicitMain  bool                       `json:"implicit_main"`
	Defaults      agentsDefaultsSummary      `json:"defaults"`
	DispatchRules []config.DispatchRule      `json:"dispatch_rules"`
	References    map[string]agentRefSummary `json:"references"`
}

type updateAgentsRequest struct {
	Agents        []config.AgentConfig  `json:"agents"`
	DispatchRules []config.DispatchRule `json:"dispatch_rules"`
}

func (h *Handler) registerAgentRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/agents", h.handleGetAgents)
	mux.HandleFunc("PUT /api/agents", h.handleUpdateAgents)
}

func buildAgentsResponse(cfg *config.Config) agentsResponse {
	agents := make([]config.AgentConfig, 0, len(cfg.Agents.List))
	agents = append(agents, cfg.Agents.List...)

	rules := make([]config.DispatchRule, 0)
	if cfg.Agents.Dispatch != nil && len(cfg.Agents.Dispatch.Rules) > 0 {
		rules = append(rules, cfg.Agents.Dispatch.Rules...)
	}

	refs := make(map[string]agentRefSummary)
	ensureRef := func(id string) agentRefSummary {
		key := routing.NormalizeAgentID(id)
		r, ok := refs[key]
		if !ok {
			r = agentRefSummary{
				Channels:      []string{},
				DispatchRules: []string{},
			}
		}
		return r
	}

	channelNames := make([]string, 0, len(cfg.Channels))
	for name := range cfg.Channels {
		channelNames = append(channelNames, name)
	}
	sort.Strings(channelNames)
	for _, chName := range channelNames {
		bc := cfg.Channels[chName]
		if bc == nil {
			continue
		}
		if aid := strings.TrimSpace(bc.AgentID); aid != "" {
			key := routing.NormalizeAgentID(aid)
			r := ensureRef(key)
			r.Channels = append(r.Channels, chName)
			refs[key] = r
		}
	}

	for i, rule := range rules {
		aid := strings.TrimSpace(rule.Agent)
		if aid == "" {
			continue
		}
		key := routing.NormalizeAgentID(aid)
		label := strings.TrimSpace(rule.Name)
		if label == "" {
			label = fmt.Sprintf("rule #%d", i+1)
		}
		r := ensureRef(key)
		r.DispatchRules = append(r.DispatchRules, label)
		refs[key] = r
	}

	fallbacks := make([]string, 0, len(cfg.Agents.Defaults.ModelFallbacks))
	fallbacks = append(fallbacks, cfg.Agents.Defaults.ModelFallbacks...)

	return agentsResponse{
		Agents:       agents,
		ImplicitMain: len(cfg.Agents.List) == 0,
		Defaults: agentsDefaultsSummary{
			Workspace:      cfg.Agents.Defaults.Workspace,
			ModelName:      cfg.Agents.Defaults.GetModelName(),
			ModelFallbacks: fallbacks,
		},
		DispatchRules: rules,
		References:    refs,
	}
}

func (h *Handler) handleGetAgents(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.LoadConfig(h.configPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to load config: %v", err))
		return
	}
	writeJSON(w, http.StatusOK, buildAgentsResponse(cfg))
}

func (h *Handler) handleUpdateAgents(w http.ResponseWriter, r *http.Request) {
	body, err := readBodyWithLimit(w, r, defaultMaxJSONBodyBytes)
	if err != nil {
		writeBodyDecodeError(w, err)
		return
	}

	var req updateAgentsRequest
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON: %v", err))
		return
	}

	var validationErrs []string
	var updated agentsResponse
	err = h.updateConfigLocked(r.Context(), func(cfg *config.Config) error {
		next := *cfg
		next.Agents.List = append([]config.AgentConfig(nil), req.Agents...)
		if len(req.DispatchRules) > 0 {
			next.Agents.Dispatch = &config.DispatchConfig{
				Rules: append([]config.DispatchRule(nil), req.DispatchRules...),
			}
		} else {
			next.Agents.Dispatch = nil
		}

		if errs := validateConfig(&next); len(errs) > 0 {
			validationErrs = errs
			return errConfigValidationFailed
		}
		*cfg = next
		updated = buildAgentsResponse(cfg)
		return nil
	})
	if validationErrs != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "validation_error",
			"errors": validationErrs,
		})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to save config: %v", err))
		return
	}
	writeJSON(w, http.StatusOK, updated)
}
