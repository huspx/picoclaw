package backupsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/backupcrypto"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/fileutil"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/memstore"
	"github.com/sipeed/picoclaw/pkg/resourcelock"
	"github.com/sipeed/picoclaw/pkg/statebackup"
)

const (
	syncLockName       = "backup-remote-sync"
	syncStateFileName  = "backup-sync-state.json"
	memoryArchivePref  = "memory-backup-"
	fullArchivePref    = "full-backup-"
	plainArchiveSuffix = ".tar.gz"
	defaultSyncTimeout = 10 * time.Minute
	defaultLockTimeout = 2 * time.Second
)

// ErrSyncInProgress indicates another process currently holds the remote sync lock.
var ErrSyncInProgress = errors.New("backupsync: another remote sync is already running")

// ErrPlaintextFullSyncDenied indicates a plaintext full backup was rejected for remote sync.
var ErrPlaintextFullSyncDenied = errors.New("backupsync: refusing to upload unencrypted full backup archive")

// SyncState records the last remote backup synchronization outcome.
type SyncState struct {
	LastSyncAt   string   `json:"last_sync_at,omitempty"`
	LastStatus   string   `json:"last_status,omitempty"`
	LastError    string   `json:"last_error,omitempty"`
	LastUploaded []string `json:"last_uploaded,omitempty"`
	Provider     string   `json:"provider,omitempty"`
	SyncedFiles  []string `json:"synced_files,omitempty"`
	LastPruned   []string `json:"last_pruned,omitempty"`
}

// SyncResult summarizes one remote backup synchronization run.
type SyncResult struct {
	Provider string    `json:"provider"`
	Uploaded []string  `json:"uploaded"`
	Skipped  []string  `json:"skipped"`
	Pruned   []string  `json:"pruned"`
	State    SyncState `json:"state"`
}

// StatePath returns the atomic state file path under <PICOCLAW_HOME>/state/.
func StatePath(home string) string {
	return filepath.Join(filepath.Clean(home), "state", syncStateFileName)
}

// LoadSyncState reads the persisted remote sync state. Missing state returns idle.
func LoadSyncState(home string) (SyncState, error) {
	path := StatePath(home)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return SyncState{LastStatus: "idle"}, nil
		}
		return SyncState{}, fmt.Errorf("backupsync: read sync state: %w", err)
	}
	var state SyncState
	if err := json.Unmarshal(data, &state); err != nil {
		return SyncState{}, fmt.Errorf("backupsync: decode sync state: %w", err)
	}
	if strings.TrimSpace(state.LastStatus) == "" {
		state.LastStatus = "idle"
	}
	return state, nil
}

func saveSyncState(home string, state SyncState) error {
	path := StatePath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("backupsync: create state dir: %w", err)
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("backupsync: encode sync state: %w", err)
	}
	return fileutil.WriteFileAtomic(path, append(data, '\n'), 0o600)
}

// ScopeForArchiveName classifies a validated backup archive filename as "memory" or "full".
func ScopeForArchiveName(name string) (string, bool) {
	if err := ValidateRemoteName(name); err != nil {
		return "", false
	}
	isArchiveExt := strings.HasSuffix(name, plainArchiveSuffix) || strings.HasSuffix(name, backupcrypto.EncryptedExt)
	if !isArchiveExt {
		return "", false
	}
	if strings.HasPrefix(name, memoryArchivePref) {
		return "memory", true
	}
	if strings.HasPrefix(name, fullArchivePref) {
		return "full", true
	}
	return "", false
}

// ValidateFullSyncPolicy enforces that full-installation remote sync is only
// allowed when backup encryption is enabled with a non-empty passphrase.
func ValidateFullSyncPolicy(cfg *config.Config) error {
	if cfg == nil {
		return errors.New("backupsync: config is nil")
	}
	if cfg.Backup.Remote.Enabled && cfg.Backup.Remote.SyncFull {
		if !cfg.Backup.Encryption.Enabled || strings.TrimSpace(cfg.Backup.Encryption.Passphrase.String()) == "" {
			return errors.New(
				"backupsync: remote full sync requires backup.encryption.enabled with a non-empty passphrase",
			)
		}
	}
	return nil
}

// NewTargetFromConfig constructs a RemoteTarget from the configured provider.
func NewTargetFromConfig(cfg *config.Config) (RemoteTarget, error) {
	if cfg == nil {
		return nil, errors.New("backupsync: config is nil")
	}
	provider := strings.ToLower(strings.TrimSpace(cfg.Backup.Remote.Provider))
	switch provider {
	case "webdav":
		dav := cfg.Backup.Remote.WebDAV
		if err := ensureHTTPAllowed("backup.remote.webdav.url", dav.URL, dav.AllowInsecureHTTP); err != nil {
			return nil, err
		}
		return NewWebDAVTarget(WebDAVOptions{
			URL:               dav.URL,
			Username:          dav.Username,
			Password:          dav.Password.String(),
			RemoteDir:         dav.Prefix,
			AllowPrivateHosts: dav.AllowPrivateNetwork,
		})
	case "s3":
		s3 := cfg.Backup.Remote.S3
		if strings.TrimSpace(s3.Endpoint) != "" {
			if err := ensureHTTPAllowed("backup.remote.s3.endpoint", s3.Endpoint, s3.AllowInsecureHTTP); err != nil {
				return nil, err
			}
		}
		return NewS3Target(S3Options{
			Endpoint:          s3.Endpoint,
			Region:            s3.Region,
			Bucket:            s3.Bucket,
			Prefix:            s3.Prefix,
			AccessKeyID:       s3.AccessKeyID,
			SecretAccessKey:   s3.SecretAccessKey.String(),
			ForcePathStyle:    s3.UsePathStyle,
			AllowPrivateHosts: s3.AllowPrivateNetwork,
		})
	default:
		return nil, fmt.Errorf(
			"backupsync: unsupported remote provider %q (want webdav or s3)",
			cfg.Backup.Remote.Provider,
		)
	}
}

func ensureHTTPAllowed(field, rawURL string, allowInsecureHTTP bool) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return fmt.Errorf("backupsync: %s is required", field)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("backupsync: %s is invalid: %w", field, err)
	}
	if strings.EqualFold(parsed.Scheme, "http") && !allowInsecureHTTP {
		return fmt.Errorf("backupsync: %s uses http; enable allow_insecure_http to proceed", field)
	}
	return nil
}

// Manager orchestrates cross-process serialized remote backup sync operations.
// It never holds local backup locks or SQLite transactions during network I/O.
type Manager struct {
	home          string
	lockTimeout   time.Duration
	targetFactory func(*config.Config) (RemoteTarget, error)
	nowFunc       func() time.Time
}

// NewManager creates a remote sync Manager rooted at home (PICOCLAW_HOME).
func NewManager(home string) *Manager {
	if strings.TrimSpace(home) == "" {
		home = config.GetHome()
	}
	return &Manager{
		home:          filepath.Clean(home),
		lockTimeout:   defaultLockTimeout,
		targetFactory: NewTargetFromConfig,
		nowFunc:       time.Now,
	}
}

// TriggerAsync runs SyncNow in the background when remote sync and auto_sync are enabled.
func (m *Manager) TriggerAsync(parent context.Context, cfg *config.Config) {
	if m == nil || cfg == nil || !cfg.Backup.Remote.Enabled || !cfg.Backup.Remote.AutoSync {
		return
	}
	if parent == nil {
		parent = context.Background()
	}
	cfgCopy := *cfg
	go func() {
		ctx, cancel := context.WithTimeout(parent, defaultSyncTimeout)
		defer cancel()
		if _, err := m.SyncNow(ctx, &cfgCopy); err != nil {
			logger.WarnCF("backupsync", "automatic remote backup sync failed", map[string]any{
				"error": err.Error(),
			})
		}
	}()
}

// SyncNow synchronizes local backup archives to the configured remote target
// and prunes expired remote archives of the same scopes according to retention.
func (m *Manager) SyncNow(ctx context.Context, cfg *config.Config) (SyncResult, error) {
	if m == nil {
		return SyncResult{}, errors.New("backupsync: manager is nil")
	}
	if cfg == nil || !cfg.Backup.Remote.Enabled {
		return SyncResult{}, errors.New("backupsync: remote backup sync is disabled")
	}
	if err := ValidateFullSyncPolicy(cfg); err != nil {
		m.recordErrorState(cfg.Backup.Remote.Provider, err)
		return SyncResult{}, err
	}
	if !cfg.Backup.Remote.SyncMemory && !cfg.Backup.Remote.SyncFull {
		state := SyncState{
			LastSyncAt: m.nowFunc().UTC().Format(time.RFC3339),
			LastStatus: "skipped",
			Provider:   strings.ToLower(strings.TrimSpace(cfg.Backup.Remote.Provider)),
		}
		_ = saveSyncState(m.home, state)
		return SyncResult{Provider: state.Provider, State: state}, nil
	}

	target, err := m.targetFactory(cfg)
	if err != nil {
		m.recordErrorState(cfg.Backup.Remote.Provider, err)
		return SyncResult{}, err
	}

	lock, err := resourcelock.Acquire(
		ctx,
		resourcelock.LockDir(m.home),
		m.lockTimeout,
		resourcelock.NamedSpec(syncLockName, resourcelock.Exclusive),
	)
	if err != nil {
		return SyncResult{}, fmt.Errorf("%w: %v", ErrSyncInProgress, err)
	}
	defer lock.Release()

	prevState, _ := LoadSyncState(m.home)
	provider := target.Provider()
	nowStr := m.nowFunc().UTC().Format(time.RFC3339)

	remoteEntries, err := target.List(ctx)
	if err != nil {
		state := prevState
		state.LastSyncAt = nowStr
		state.LastStatus = "error"
		state.LastError = err.Error()
		state.Provider = provider
		_ = saveSyncState(m.home, state)
		return SyncResult{Provider: provider, State: state}, fmt.Errorf("backupsync: list remote: %w", err)
	}

	remoteSet := make(map[string]RemoteEntry, len(remoteEntries))
	for _, e := range remoteEntries {
		remoteSet[e.Name] = e
	}

	type uploadItem struct {
		scope string
		name  string
		path  string
	}
	queue := make([]uploadItem, 0)
	skipped := make([]string, 0)
	var syncErrs []string
	memoryUploadFailed := false
	fullUploadFailed := false

	if cfg.Backup.Remote.SyncMemory {
		memDir := memstore.BackupDirFor(memstore.ResolveDBPath(cfg.Agents.Defaults.Workspace, cfg.Memory.DBPath))
		localMem, listErr := memstore.ListBackupsFor(cfg.Agents.Defaults.Workspace, cfg.Memory.DBPath)
		if listErr != nil {
			memoryUploadFailed = true
			syncErrs = append(syncErrs, fmt.Sprintf("list memory backups: %v", listErr))
		} else {
			for _, b := range localMem {
				if b.Error != "" {
					skipped = append(skipped, b.Name)
					continue
				}
				if _, exists := remoteSet[b.Name]; exists {
					skipped = append(skipped, b.Name)
					continue
				}
				queue = append(queue, uploadItem{
					scope: "memory",
					name:  b.Name,
					path:  filepath.Join(memDir, b.Name),
				})
			}
		}
	}

	if cfg.Backup.Remote.SyncFull {
		fullDir := filepath.Join(m.home, "backups")
		localFull, listErr := statebackup.ListFullBackups(m.home)
		if listErr != nil {
			fullUploadFailed = true
			syncErrs = append(syncErrs, fmt.Sprintf("list full backups: %v", listErr))
		} else {
			for _, b := range localFull {
				if !backupcrypto.IsEncryptedName(b.Name) {
					fullUploadFailed = true
					skipped = append(skipped, b.Name)
					syncErrs = append(syncErrs, fmt.Sprintf("%s: %s", b.Name, ErrPlaintextFullSyncDenied.Error()))
					continue
				}
				if b.Error != "" {
					skipped = append(skipped, b.Name)
					continue
				}
				if _, exists := remoteSet[b.Name]; exists {
					skipped = append(skipped, b.Name)
					continue
				}
				queue = append(queue, uploadItem{
					scope: "full",
					name:  b.Name,
					path:  filepath.Join(fullDir, b.Name),
				})
			}
		}
	}

	uploaded := make([]string, 0)
	for _, item := range queue {
		if item.scope == "full" && !backupcrypto.IsEncryptedName(item.name) {
			fullUploadFailed = true
			syncErrs = append(syncErrs, fmt.Sprintf("%s: %s", item.name, ErrPlaintextFullSyncDenied.Error()))
			continue
		}
		if err := target.Upload(ctx, item.path, item.name); err != nil {
			if item.scope == "memory" {
				memoryUploadFailed = true
			} else {
				fullUploadFailed = true
			}
			syncErrs = append(syncErrs, fmt.Sprintf("upload %s: %v", item.name, err))
			continue
		}
		uploaded = append(uploaded, item.name)
		remoteSet[item.name] = RemoteEntry{Name: item.name, ModTime: m.nowFunc().UTC()}
	}

	retention := cfg.Backup.Remote.EffectiveRetention()
	pruned := make([]string, 0)

	if refreshed, listErr := target.List(ctx); listErr == nil {
		remoteEntries = refreshed
	}
	sortRemoteEntries(remoteEntries)

	if cfg.Backup.Remote.SyncMemory && !memoryUploadFailed {
		prunedMem, pruneErrs := pruneRemoteScope(ctx, target, remoteEntries, "memory", retention)
		pruned = append(pruned, prunedMem...)
		syncErrs = append(syncErrs, pruneErrs...)
	}
	if cfg.Backup.Remote.SyncFull && !fullUploadFailed {
		prunedFull, pruneErrs := pruneRemoteScope(ctx, target, remoteEntries, "full", retention)
		pruned = append(pruned, prunedFull...)
		syncErrs = append(syncErrs, pruneErrs...)
	}

	prunedSet := make(map[string]bool, len(pruned))
	for _, name := range pruned {
		prunedSet[name] = true
	}
	syncedFiles := make([]string, 0, len(remoteEntries))
	for _, entry := range remoteEntries {
		if _, ok := ScopeForArchiveName(entry.Name); !ok {
			continue
		}
		if prunedSet[entry.Name] {
			continue
		}
		syncedFiles = append(syncedFiles, entry.Name)
	}
	sort.Strings(syncedFiles)

	state := SyncState{
		LastSyncAt:   nowStr,
		LastStatus:   "ok",
		LastUploaded: uploaded,
		Provider:     provider,
		SyncedFiles:  syncedFiles,
		LastPruned:   pruned,
	}
	if len(syncErrs) > 0 {
		state.LastStatus = "error"
		state.LastError = strings.Join(syncErrs, "; ")
	}
	if err := saveSyncState(m.home, state); err != nil {
		logger.WarnCF("backupsync", "failed to persist sync state", map[string]any{
			"error": err.Error(),
		})
	}

	result := SyncResult{
		Provider: provider,
		Uploaded: uploaded,
		Skipped:  skipped,
		Pruned:   pruned,
		State:    state,
	}
	if len(syncErrs) > 0 {
		return result, errors.New(state.LastError)
	}
	return result, nil
}

func pruneRemoteScope(
	ctx context.Context,
	target RemoteTarget,
	entries []RemoteEntry,
	scope string,
	retention int,
) ([]string, []string) {
	if retention < 1 {
		return nil, nil
	}
	var matching []RemoteEntry
	for _, e := range entries {
		entryScope, ok := ScopeForArchiveName(e.Name)
		if !ok || entryScope != scope {
			continue
		}
		matching = append(matching, e)
	}
	sortRemoteEntries(matching)
	if len(matching) <= retention {
		return nil, nil
	}
	var pruned []string
	var errs []string
	for _, old := range matching[retention:] {
		if err := target.Delete(ctx, old.Name); err != nil {
			errs = append(errs, fmt.Sprintf("prune %s: %v", old.Name, err))
			continue
		}
		pruned = append(pruned, old.Name)
	}
	return pruned, errs
}

func (m *Manager) recordErrorState(provider string, err error) {
	state, _ := LoadSyncState(m.home)
	state.LastSyncAt = m.nowFunc().UTC().Format(time.RFC3339)
	state.LastStatus = "error"
	state.LastError = err.Error()
	state.Provider = strings.ToLower(strings.TrimSpace(provider))
	_ = saveSyncState(m.home, state)
}

// PullArchive downloads one validated remote archive into the matching local
// backup directory without queueing or triggering a restore.
func (m *Manager) PullArchive(ctx context.Context, cfg *config.Config, remoteName string) (string, string, error) {
	if m == nil {
		return "", "", errors.New("backupsync: manager is nil")
	}
	if cfg == nil || !cfg.Backup.Remote.Enabled {
		return "", "", errors.New("backupsync: remote backup sync is disabled")
	}
	name := strings.TrimSpace(remoteName)
	if err := ValidateRemoteName(name); err != nil {
		return "", "", err
	}
	scope, ok := ScopeForArchiveName(name)
	if !ok {
		return "", "", fmt.Errorf("backupsync: unsupported remote archive name %q", name)
	}
	target, err := m.targetFactory(cfg)
	if err != nil {
		return "", "", err
	}
	var dstDir string
	if scope == "full" {
		dstDir = filepath.Join(m.home, "backups")
	} else {
		dstDir = memstore.BackupDirFor(memstore.ResolveDBPath(cfg.Agents.Defaults.Workspace, cfg.Memory.DBPath))
	}
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		return "", "", fmt.Errorf("backupsync: create local backup dir: %w", err)
	}
	dstPath := filepath.Join(dstDir, name)
	if _, err := os.Stat(dstPath); err == nil {
		return "", "", fmt.Errorf("backupsync: local archive %q already exists", name)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", "", fmt.Errorf("backupsync: stat local archive: %w", err)
	}
	if err := target.Download(ctx, name, dstPath); err != nil {
		return "", "", err
	}
	if err := os.Chmod(dstPath, 0o600); err != nil {
		return scope, dstPath, fmt.Errorf("backupsync: chmod pulled archive: %w", err)
	}
	return scope, dstPath, nil
}
