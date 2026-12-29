package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/agent"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/evolution"
	ppid "github.com/sipeed/picoclaw/pkg/pid"
)

func (h *Handler) registerEvolutionRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/evolution/status", h.handleEvolutionStatus)
	mux.HandleFunc("POST /api/evolution/run", h.handleEvolutionRun)
	mux.HandleFunc("GET /api/evolution/backups", h.handleEvolutionBackups)
	mux.HandleFunc("POST /api/evolution/rollback/preview", h.handleEvolutionRollbackPreview)
	mux.HandleFunc("POST /api/evolution/rollback", h.handleEvolutionRollback)
}

func (h *Handler) loadEvolutionConfigAndWorkspace(rawWorkspace string) (*config.Config, string, error) {
	cfg, err := config.LoadConfig(h.configPath)
	if err != nil {
		return nil, "", fmt.Errorf("failed to load config: %w", err)
	}
	workspace := strings.TrimSpace(rawWorkspace)
	if workspace == "" {
		workspace = strings.TrimSpace(cfg.WorkspacePath())
	}
	return cfg, workspace, nil
}

func (h *Handler) handleEvolutionStatus(w http.ResponseWriter, r *http.Request) {
	cfg, workspace, err := h.loadEvolutionConfigAndWorkspace(r.URL.Query().Get("workspace"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	status := agent.BuildEvolutionStatus(cfg, workspace)
	pidData := ppid.ReadPidFileWithCheck(globalConfigDir())
	gatewayRunning := pidData != nil && pidData.Token != ""
	writeJSON(w, http.StatusOK, map[string]any{
		"status":          status,
		"gateway_running": gatewayRunning,
	})
}

func (h *Handler) handleEvolutionRun(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Workspace string `json:"workspace"`
	}
	raw, err := readBodyWithLimit(w, r, defaultMaxJSONBodyBytes)
	if err != nil && !errors.Is(err, io.EOF) {
		writeBodyDecodeError(w, err)
		return
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		if unmarshalErr := json.Unmarshal(raw, &req); unmarshalErr != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid request body: %v", unmarshalErr))
			return
		}
	}

	cfg, workspace, err := h.loadEvolutionConfigAndWorkspace(req.Workspace)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	pidData := ppid.ReadPidFileWithCheck(globalConfigDir())
	if pidData != nil && pidData.Token != "" {
		payload, marshalErr := json.Marshal(map[string]string{"workspace": workspace})
		if marshalErr != nil {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("marshal request: %v", marshalErr))
			return
		}
		targetURL := gatewayBaseURL(pidData) + "/api/internal/evolution/run"
		proxyReq, reqErr := http.NewRequestWithContext(
			r.Context(),
			http.MethodPost,
			targetURL,
			bytes.NewReader(payload),
		)
		if reqErr == nil {
			proxyReq.Header.Set("Content-Type", "application/json")
			proxyReq.Header.Set("Authorization", "Bearer "+pidData.Token)
			client := &http.Client{Timeout: 120 * time.Second}
			resp, doErr := client.Do(proxyReq)
			if doErr == nil {
				defer func() { _ = resp.Body.Close() }()
				body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
				if readErr != nil {
					writeError(w, http.StatusBadGateway, fmt.Sprintf("read gateway response: %v", readErr))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(resp.StatusCode)
				_, _ = w.Write(body)
				return
			}
		}
	}

	report, err := agent.RunEvolutionColdPathOffline(r.Context(), cfg, workspace)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, evolution.ErrColdPathAlreadyRunning) {
			status = http.StatusConflict
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"source": "local",
		"report": report,
	})
}

func (h *Handler) handleEvolutionBackups(w http.ResponseWriter, r *http.Request) {
	cfg, workspace, err := h.loadEvolutionConfigAndWorkspace(r.URL.Query().Get("workspace"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	skillName := strings.TrimSpace(r.URL.Query().Get("skill"))
	applier := evolution.NewApplier(evolution.NewPaths(workspace, cfg.Evolution.StateDir), nil)
	backups, err := applier.ListBackups(workspace, skillName)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace": workspace,
		"skill":     skillName,
		"backups":   backups,
	})
}

func (h *Handler) handleEvolutionRollbackPreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Workspace string `json:"workspace"`
		SkillName string `json:"skill_name"`
		BackupID  string `json:"backup_id"`
	}
	raw, err := readBodyWithLimit(w, r, defaultMaxJSONBodyBytes)
	if err != nil {
		writeBodyDecodeError(w, err)
		return
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		writeError(w, http.StatusBadRequest, "request body is required")
		return
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid request body: %v", err))
		return
	}
	skillName := strings.TrimSpace(req.SkillName)
	if skillName == "" {
		writeError(w, http.StatusBadRequest, "skill_name is required")
		return
	}

	cfg, workspace, err := h.loadEvolutionConfigAndWorkspace(req.Workspace)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	applier := evolution.NewApplier(evolution.NewPaths(workspace, cfg.Evolution.StateDir), nil)
	preview, err := applier.PreviewRollback(workspace, skillName, strings.TrimSpace(req.BackupID))
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, evolution.ErrBackupNotFound) {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (h *Handler) handleEvolutionRollback(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Workspace string `json:"workspace"`
		SkillName string `json:"skill_name"`
		BackupID  string `json:"backup_id"`
		Confirm   bool   `json:"confirm"`
		Force     bool   `json:"force"`
	}
	raw, err := readBodyWithLimit(w, r, defaultMaxJSONBodyBytes)
	if err != nil {
		writeBodyDecodeError(w, err)
		return
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		writeError(w, http.StatusBadRequest, "request body is required")
		return
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid request body: %v", err))
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, "confirm=true is required to roll back a skill")
		return
	}
	skillName := strings.TrimSpace(req.SkillName)
	if skillName == "" {
		writeError(w, http.StatusBadRequest, "skill_name is required")
		return
	}

	cfg, workspace, err := h.loadEvolutionConfigAndWorkspace(req.Workspace)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	applier := evolution.NewApplier(evolution.NewPaths(workspace, cfg.Evolution.StateDir), nil)
	result, err := applier.RollbackSkill(r.Context(), workspace, skillName, strings.TrimSpace(req.BackupID), req.Force)
	if err != nil {
		status := http.StatusBadRequest
		switch {
		case errors.Is(err, evolution.ErrRollbackDrifted):
			status = http.StatusConflict
		case errors.Is(err, evolution.ErrBackupNotFound):
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, result)
}
