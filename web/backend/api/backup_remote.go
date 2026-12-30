package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/backupcrypto"
	"github.com/sipeed/picoclaw/pkg/backupsync"
	"github.com/sipeed/picoclaw/pkg/config"
)

const (
	backupRemoteTestTimeout = 20 * time.Second
	backupRemoteListTimeout = 30 * time.Second
	backupRemoteSyncTimeout = 10 * time.Minute
	backupRemotePullTimeout = 10 * time.Minute
)

func (h *Handler) registerBackupRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/backup/settings", h.handleGetBackupSettings)
	mux.HandleFunc("PUT /api/backup/settings", h.handleUpdateBackupSettings)
	mux.HandleFunc("POST /api/backup/remote/test", h.handleBackupRemoteTest)
	mux.HandleFunc("GET /api/backup/remote/list", h.handleBackupRemoteList)
	mux.HandleFunc("POST /api/backup/remote/sync", h.handleBackupRemoteSync)
	mux.HandleFunc("POST /api/backup/remote/pull", h.handleBackupRemotePull)
}

type backupEncryptionSettingsResponse struct {
	Enabled       bool   `json:"enabled"`
	KDF           string `json:"kdf"`
	HasPassphrase bool   `json:"has_passphrase"`
}

type backupWebDAVSettingsResponse struct {
	URL                 string `json:"url"`
	Username            string `json:"username"`
	Prefix              string `json:"prefix"`
	AllowInsecureHTTP   bool   `json:"allow_insecure_http"`
	AllowPrivateNetwork bool   `json:"allow_private_network"`
	HasPassword         bool   `json:"has_password"`
}

type backupS3SettingsResponse struct {
	Endpoint            string `json:"endpoint"`
	Region              string `json:"region"`
	Bucket              string `json:"bucket"`
	Prefix              string `json:"prefix"`
	AccessKeyID         string `json:"access_key_id"`
	UsePathStyle        bool   `json:"use_path_style"`
	AllowInsecureHTTP   bool   `json:"allow_insecure_http"`
	AllowPrivateNetwork bool   `json:"allow_private_network"`
	HasSecretAccessKey  bool   `json:"has_secret_access_key"`
}

type backupRemoteSettingsResponse struct {
	Enabled    bool                         `json:"enabled"`
	Provider   string                       `json:"provider"`
	SyncMemory bool                         `json:"sync_memory"`
	SyncFull   bool                         `json:"sync_full"`
	Retention  int                          `json:"retention"`
	AutoSync   bool                         `json:"auto_sync"`
	WebDAV     backupWebDAVSettingsResponse `json:"webdav"`
	S3         backupS3SettingsResponse     `json:"s3"`
}

type backupSettingsResponse struct {
	Encryption backupEncryptionSettingsResponse `json:"encryption"`
	Remote     backupRemoteSettingsResponse     `json:"remote"`
	SyncState  backupsync.SyncState             `json:"sync_state"`
}

type backupEncryptionUpdateRequest struct {
	Enabled         bool   `json:"enabled"`
	KDF             string `json:"kdf"`
	Passphrase      string `json:"passphrase"`
	ClearPassphrase bool   `json:"clear_passphrase"`
}

type backupWebDAVUpdateRequest struct {
	URL                 string `json:"url"`
	Username            string `json:"username"`
	Password            string `json:"password"`
	ClearPassword       bool   `json:"clear_password"`
	Prefix              string `json:"prefix"`
	AllowInsecureHTTP   bool   `json:"allow_insecure_http"`
	AllowPrivateNetwork bool   `json:"allow_private_network"`
}

type backupS3UpdateRequest struct {
	Endpoint             string `json:"endpoint"`
	Region               string `json:"region"`
	Bucket               string `json:"bucket"`
	Prefix               string `json:"prefix"`
	AccessKeyID          string `json:"access_key_id"`
	SecretAccessKey      string `json:"secret_access_key"`
	ClearSecretAccessKey bool   `json:"clear_secret_access_key"`
	UsePathStyle         bool   `json:"use_path_style"`
	AllowInsecureHTTP    bool   `json:"allow_insecure_http"`
	AllowPrivateNetwork  bool   `json:"allow_private_network"`
}

type backupRemoteUpdateRequest struct {
	Enabled    bool                      `json:"enabled"`
	Provider   string                    `json:"provider"`
	SyncMemory bool                      `json:"sync_memory"`
	SyncFull   bool                      `json:"sync_full"`
	Retention  int                       `json:"retention"`
	AutoSync   bool                      `json:"auto_sync"`
	WebDAV     backupWebDAVUpdateRequest `json:"webdav"`
	S3         backupS3UpdateRequest     `json:"s3"`
}

type backupSettingsUpdateRequest struct {
	Encryption *backupEncryptionUpdateRequest `json:"encryption"`
	Remote     *backupRemoteUpdateRequest     `json:"remote"`
}

type backupRemoteEntryResponse struct {
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	ModTime   time.Time `json:"mod_time"`
	ETag      string    `json:"etag,omitempty"`
	Encrypted bool      `json:"encrypted"`
	Scope     string    `json:"scope,omitempty"`
}

func buildBackupSettingsResponse(cfg *config.Config) backupSettingsResponse {
	state, err := backupsync.LoadSyncState(config.GetHome())
	if err != nil {
		state = backupsync.SyncState{LastStatus: "error", LastError: err.Error()}
	}
	if state.LastUploaded == nil {
		state.LastUploaded = []string{}
	}
	if state.SyncedFiles == nil {
		state.SyncedFiles = []string{}
	}
	if state.LastPruned == nil {
		state.LastPruned = []string{}
	}
	if state.SkippedPlaintext == nil {
		state.SkippedPlaintext = []string{}
	}
	b := cfg.Backup
	return backupSettingsResponse{
		Encryption: backupEncryptionSettingsResponse{
			Enabled:       b.Encryption.Enabled,
			KDF:           b.Encryption.EffectiveKDF(),
			HasPassphrase: strings.TrimSpace(b.Encryption.Passphrase.String()) != "",
		},
		Remote: backupRemoteSettingsResponse{
			Enabled:    b.Remote.Enabled,
			Provider:   strings.ToLower(strings.TrimSpace(b.Remote.Provider)),
			SyncMemory: b.Remote.SyncMemory,
			SyncFull:   b.Remote.SyncFull,
			Retention:  b.Remote.EffectiveRetention(),
			AutoSync:   b.Remote.AutoSync,
			WebDAV: backupWebDAVSettingsResponse{
				URL:                 b.Remote.WebDAV.URL,
				Username:            b.Remote.WebDAV.Username,
				Prefix:              b.Remote.WebDAV.Prefix,
				AllowInsecureHTTP:   b.Remote.WebDAV.AllowInsecureHTTP,
				AllowPrivateNetwork: b.Remote.WebDAV.AllowPrivateNetwork,
				HasPassword:         strings.TrimSpace(b.Remote.WebDAV.Password.String()) != "",
			},
			S3: backupS3SettingsResponse{
				Endpoint:            b.Remote.S3.Endpoint,
				Region:              b.Remote.S3.Region,
				Bucket:              b.Remote.S3.Bucket,
				Prefix:              b.Remote.S3.Prefix,
				AccessKeyID:         b.Remote.S3.AccessKeyID,
				UsePathStyle:        b.Remote.S3.UsePathStyle,
				AllowInsecureHTTP:   b.Remote.S3.AllowInsecureHTTP,
				AllowPrivateNetwork: b.Remote.S3.AllowPrivateNetwork,
				HasSecretAccessKey:  strings.TrimSpace(b.Remote.S3.SecretAccessKey.String()) != "",
			},
		},
		SyncState: state,
	}
}

func applyBackupRemoteUpdate(dst *config.BackupRemoteConfig, req backupRemoteUpdateRequest) {
	dst.Enabled = req.Enabled
	dst.Provider = strings.ToLower(strings.TrimSpace(req.Provider))
	dst.SyncMemory = req.SyncMemory
	dst.SyncFull = req.SyncFull
	dst.Retention = req.Retention
	dst.AutoSync = req.AutoSync

	dst.WebDAV.URL = strings.TrimSpace(req.WebDAV.URL)
	dst.WebDAV.Username = strings.TrimSpace(req.WebDAV.Username)
	dst.WebDAV.Prefix = strings.TrimSpace(req.WebDAV.Prefix)
	dst.WebDAV.AllowInsecureHTTP = req.WebDAV.AllowInsecureHTTP
	dst.WebDAV.AllowPrivateNetwork = req.WebDAV.AllowPrivateNetwork
	if req.WebDAV.ClearPassword {
		dst.WebDAV.Password = config.SecureString{}
	} else if trimmed := req.WebDAV.Password; strings.TrimSpace(trimmed) != "" {
		dst.WebDAV.Password.Set(trimmed)
	}

	dst.S3.Endpoint = strings.TrimSpace(req.S3.Endpoint)
	dst.S3.Region = strings.TrimSpace(req.S3.Region)
	dst.S3.Bucket = strings.TrimSpace(req.S3.Bucket)
	dst.S3.Prefix = strings.TrimSpace(req.S3.Prefix)
	dst.S3.AccessKeyID = strings.TrimSpace(req.S3.AccessKeyID)
	dst.S3.UsePathStyle = req.S3.UsePathStyle
	dst.S3.AllowInsecureHTTP = req.S3.AllowInsecureHTTP
	dst.S3.AllowPrivateNetwork = req.S3.AllowPrivateNetwork
	if req.S3.ClearSecretAccessKey {
		dst.S3.SecretAccessKey = config.SecureString{}
	} else if trimmed := req.S3.SecretAccessKey; strings.TrimSpace(trimmed) != "" {
		dst.S3.SecretAccessKey.Set(trimmed)
	}
}

func (h *Handler) handleGetBackupSettings(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.LoadConfig(h.configPath)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, buildBackupSettingsResponse(cfg))
}

func (h *Handler) handleUpdateBackupSettings(w http.ResponseWriter, r *http.Request) {
	req, err := decodeBody[backupSettingsUpdateRequest](w, r)
	if err != nil {
		status := http.StatusBadRequest
		if isBodyTooLarge(err) {
			status = http.StatusRequestEntityTooLarge
		}
		writeAPIError(w, status, err.Error())
		return
	}

	var updatedCfg *config.Config
	var badRequestErr error
	err = h.updateConfigLocked(r.Context(), func(cfg *config.Config) error {
		next := cfg.Backup
		if req.Encryption != nil {
			next.Encryption.Enabled = req.Encryption.Enabled
			next.Encryption.KDF = strings.ToLower(strings.TrimSpace(req.Encryption.KDF))
			if next.Encryption.KDF == "" {
				next.Encryption.KDF = config.DefaultBackupKDF
			}
			if req.Encryption.ClearPassphrase {
				next.Encryption.Passphrase = config.SecureString{}
			} else if strings.TrimSpace(req.Encryption.Passphrase) != "" {
				next.Encryption.Passphrase.Set(strings.TrimSpace(req.Encryption.Passphrase))
			}
		}
		if req.Remote != nil {
			applyBackupRemoteUpdate(&next.Remote, *req.Remote)
		}
		if errs := next.Validate(); len(errs) > 0 {
			badRequestErr = errors.New(strings.Join(errs, "; "))
			return errConfigValidationFailed
		}
		cfg.Backup = next
		cp := *cfg
		updatedCfg = &cp
		return nil
	})
	if badRequestErr != nil {
		writeAPIError(w, http.StatusBadRequest, badRequestErr.Error())
		return
	}
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, buildBackupSettingsResponse(updatedCfg))
}

func (h *Handler) handleBackupRemoteTest(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.LoadConfig(h.configPath)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}

	testCfg := *cfg
	raw, readErr := readBodyWithLimit(w, r, defaultMaxJSONBodyBytes)
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		status := http.StatusBadRequest
		if isBodyTooLarge(readErr) {
			status = http.StatusRequestEntityTooLarge
		}
		writeAPIError(w, status, readErr.Error())
		return
	}
	if len(strings.TrimSpace(string(raw))) > 0 {
		var req struct {
			Remote *backupRemoteUpdateRequest `json:"remote"`
		}
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			writeAPIError(w, http.StatusBadRequest, err.Error())
			return
		}
		var extra any
		if err := dec.Decode(&extra); err != io.EOF {
			writeAPIError(w, http.StatusBadRequest, "unexpected trailing JSON value")
			return
		}
		if req.Remote != nil {
			applyBackupRemoteUpdate(&testCfg.Backup.Remote, *req.Remote)
		}
	}

	target, err := backupsync.NewTargetFromConfig(&testCfg)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), backupRemoteTestTimeout)
	defer cancel()
	if err := target.TestConnection(ctx); err != nil {
		writeAPIError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"provider": target.Provider(),
	})
}

func (h *Handler) handleBackupRemoteList(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.LoadConfig(h.configPath)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !cfg.Backup.Remote.Enabled {
		writeAPIError(w, http.StatusBadRequest, "remote backup sync is disabled")
		return
	}
	target, err := backupsync.NewTargetFromConfig(cfg)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), backupRemoteListTimeout)
	defer cancel()
	list, err := target.List(ctx)
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, err.Error())
		return
	}
	entries := make([]backupRemoteEntryResponse, 0, len(list))
	for _, item := range list {
		scope, _ := backupsync.ScopeForArchiveName(item.Name)
		entries = append(entries, backupRemoteEntryResponse{
			Name:      item.Name,
			Size:      item.Size,
			ModTime:   item.ModTime,
			ETag:      item.ETag,
			Encrypted: backupcrypto.IsEncryptedName(item.Name),
			Scope:     scope,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"provider": target.Provider(),
		"entries":  entries,
	})
}

func (h *Handler) handleBackupRemoteSync(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.LoadConfig(h.configPath)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !cfg.Backup.Remote.Enabled {
		writeAPIError(w, http.StatusBadRequest, "remote backup sync is disabled")
		return
	}
	if err := backupsync.ValidateRemoteSyncPolicy(cfg); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), backupRemoteSyncTimeout)
	defer cancel()
	result, err := backupsync.NewManager(config.GetHome()).SyncNow(ctx, cfg)
	if err != nil {
		if errors.Is(err, backupsync.ErrSyncInProgress) {
			writeAPIError(w, http.StatusConflict, err.Error())
			return
		}
		writeAPIError(w, http.StatusBadGateway, err.Error())
		return
	}
	if result.SkippedPlaintext == nil {
		result.SkippedPlaintext = []string{}
	}
	if result.State.SkippedPlaintext == nil {
		result.State.SkippedPlaintext = []string{}
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *Handler) handleBackupRemotePull(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.LoadConfig(h.configPath)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	body, err := decodeBody[struct {
		Name string `json:"name"`
	}](w, r)
	if err != nil {
		status := http.StatusBadRequest
		if isBodyTooLarge(err) {
			status = http.StatusRequestEntityTooLarge
		}
		writeAPIError(w, status, err.Error())
		return
	}
	name := strings.TrimSpace(body.Name)
	if err := backupsync.ValidateRemoteName(name); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), backupRemotePullTimeout)
	defer cancel()
	scope, _, err := backupsync.NewManager(config.GetHome()).PullArchive(ctx, cfg, name)
	if err != nil {
		if strings.Contains(err.Error(), "already exists") {
			writeAPIError(w, http.StatusConflict, err.Error())
			return
		}
		if strings.Contains(err.Error(), "disabled") || strings.Contains(err.Error(), "invalid") ||
			strings.Contains(err.Error(), "unsupported") {
			writeAPIError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeAPIError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"name":      name,
		"scope":     scope,
		"encrypted": backupcrypto.IsEncryptedName(name),
	})
}
