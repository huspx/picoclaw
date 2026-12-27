package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

func TestAgentsAPI_GetAndUpdate(t *testing.T) {
	configPath, cleanup := setupOAuthTestEnv(t)
	defer cleanup()

	h := NewHandler(configPath)
	mux := http.NewServeMux()
	h.registerAgentRoutes(mux)

	// Initial empty agents.list reports implicit_main = true
	req := httptest.NewRequest(http.MethodGet, "/api/agents", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/agents status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var initial agentsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &initial); err != nil {
		t.Fatalf("decode initial response: %v", err)
	}
	if !initial.ImplicitMain || len(initial.Agents) != 0 {
		t.Fatalf("expected implicit_main with empty list, got %+v", initial)
	}

	// Update with two agents + dispatch rule
	payload := map[string]any{
		"agents": []map[string]any{
			{
				"id":      "main",
				"default": true,
				"name":    "Main",
				"subagents": map[string]any{
					"allow_agents": []string{"*"},
				},
			},
			{
				"id":   "coder",
				"name": "Coder",
				"model": map[string]any{
					"primary":   "gpt-4o",
					"fallbacks": []string{"gpt-4o-mini"},
				},
			},
		},
		"dispatch_rules": []map[string]any{
			{
				"name":  "code-channel",
				"agent": "coder",
				"when": map[string]any{
					"channel": "telegram",
				},
			},
		},
	}
	body, _ := json.Marshal(payload)
	req = httptest.NewRequest(http.MethodPut, "/api/agents", bytes.NewReader(body))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/agents status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var saved agentsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil {
		t.Fatalf("decode saved response: %v", err)
	}
	if saved.ImplicitMain || len(saved.Agents) != 2 || len(saved.DispatchRules) != 1 {
		t.Fatalf("unexpected saved response: %+v", saved)
	}
	if ref := saved.References["coder"]; len(ref.DispatchRules) != 1 || ref.DispatchRules[0] != "code-channel" {
		t.Fatalf("unexpected coder refs: %+v", saved.References)
	}

	// Reject duplicate normalized IDs
	badPayload := map[string]any{
		"agents": []map[string]any{
			{"id": "Support Bot", "default": true},
			{"id": "support-bot"},
		},
	}
	badBody, _ := json.Marshal(badPayload)
	req = httptest.NewRequest(http.MethodPut, "/api/agents", bytes.NewReader(badBody))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for duplicate normalized IDs, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Reject removing an agent still referenced by a channel
	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	cfg.Channels["tg-coder"] = &config.Channel{
		Type:    config.ChannelTelegram,
		AgentID: "coder",
	}
	if err := config.SaveConfig(configPath, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	dropCoderBody, _ := json.Marshal(map[string]any{
		"agents": []map[string]any{
			{"id": "main", "default": true},
		},
	})
	req = httptest.NewRequest(http.MethodPut, "/api/agents", bytes.NewReader(dropCoderBody))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when removing channel-referenced agent, got %d body=%s", rec.Code, rec.Body.String())
	}
}
