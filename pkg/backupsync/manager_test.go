package backupsync

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/config"
)

type fakeRemoteTarget struct {
	provider string
	entries  map[string]RemoteEntry
	uploaded []string
	deleted  []string
}

func newFakeRemoteTarget() *fakeRemoteTarget {
	return &fakeRemoteTarget{
		provider: "webdav",
		entries:  make(map[string]RemoteEntry),
	}
}

func (f *fakeRemoteTarget) Provider() string { return f.provider }

func (f *fakeRemoteTarget) TestConnection(context.Context) error { return nil }

func (f *fakeRemoteTarget) Upload(_ context.Context, localPath, remoteName string) error {
	info, err := os.Stat(localPath)
	if err != nil {
		return err
	}
	f.uploaded = append(f.uploaded, remoteName)
	f.entries[remoteName] = RemoteEntry{
		Name:    remoteName,
		Size:    info.Size(),
		ModTime: time.Now().UTC(),
	}
	return nil
}

func (f *fakeRemoteTarget) UploadReader(_ context.Context, remoteName string, r io.Reader, size int64) error {
	if _, err := io.Copy(io.Discard, r); err != nil {
		return err
	}
	f.uploaded = append(f.uploaded, remoteName)
	f.entries[remoteName] = RemoteEntry{
		Name:    remoteName,
		Size:    size,
		ModTime: time.Now().UTC(),
	}
	return nil
}

func (f *fakeRemoteTarget) List(context.Context) ([]RemoteEntry, error) {
	out := make([]RemoteEntry, 0, len(f.entries))
	for _, e := range f.entries {
		out = append(out, e)
	}
	sortRemoteEntries(out)
	return out, nil
}

func (f *fakeRemoteTarget) Download(_ context.Context, remoteName, dstPath string) error {
	if _, ok := f.entries[remoteName]; !ok {
		return errors.New("not found")
	}
	return writeResponseToFile(strings.NewReader("archive-bytes"), dstPath)
}

func (f *fakeRemoteTarget) Delete(_ context.Context, remoteName string) error {
	delete(f.entries, remoteName)
	f.deleted = append(f.deleted, remoteName)
	return nil
}

func TestManagerRejectsUnencryptedFullSyncPolicy(t *testing.T) {
	home := t.TempDir()
	mgr := NewManager(home)
	cfg := config.DefaultConfig()
	cfg.Backup.Remote.Enabled = true
	cfg.Backup.Remote.Provider = "webdav"
	cfg.Backup.Remote.SyncFull = true
	cfg.Backup.Remote.WebDAV.URL = "https://dav.example.com"

	if _, err := mgr.SyncNow(context.Background(), cfg); err == nil {
		t.Fatal("expected error when sync_full enabled without encryption")
	}
}

func TestManagerRejectsPlaintextFullArchiveAndPreservesUnrelatedFiles(t *testing.T) {
	home := t.TempDir()
	backupDir := filepath.Join(home, "backups")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Create one plaintext full backup (must be rejected) and one unrelated remote file (must not be deleted).
	plainFull := filepath.Join(backupDir, "full-backup-20261229-000001.tar.gz")
	if err := os.WriteFile(plainFull, []byte("plain"), 0o600); err != nil {
		t.Fatal(err)
	}

	fake := newFakeRemoteTarget()
	fake.entries["notes.txt"] = RemoteEntry{Name: "notes.txt", ModTime: time.Unix(1, 0).UTC()}
	fake.entries["full-backup-20261220-000001.tar.gz.enc"] = RemoteEntry{
		Name:    "full-backup-20261220-000001.tar.gz.enc",
		ModTime: time.Unix(100, 0).UTC(),
	}
	fake.entries["full-backup-20261221-000001.tar.gz.enc"] = RemoteEntry{
		Name:    "full-backup-20261221-000001.tar.gz.enc",
		ModTime: time.Unix(200, 0).UTC(),
	}

	mgr := NewManager(home)
	mgr.targetFactory = func(*config.Config) (RemoteTarget, error) { return fake, nil }

	cfg := config.DefaultConfig()
	cfg.Agents.Defaults.Workspace = filepath.Join(home, "workspace")
	cfg.Backup.Encryption.Enabled = true
	cfg.Backup.Encryption.Passphrase.Set("strong-passphrase")
	cfg.Backup.Remote = config.BackupRemoteConfig{
		Enabled:   true,
		Provider:  "webdav",
		SyncFull:  true,
		Retention: 1,
		WebDAV:    config.BackupWebDAVConfig{URL: "https://dav.example.com"},
	}

	_, err := mgr.SyncNow(context.Background(), cfg)
	if err == nil || !strings.Contains(err.Error(), ErrPlaintextFullSyncDenied.Error()) {
		t.Fatalf("expected plaintext full backup rejection, got %v", err)
	}
	if len(fake.uploaded) != 0 {
		t.Fatalf("plaintext full backup should not be uploaded: %v", fake.uploaded)
	}
	if len(fake.deleted) != 0 {
		t.Fatalf("should not prune when upload phase reported errors: %v", fake.deleted)
	}
	if _, exists := fake.entries["notes.txt"]; !exists {
		t.Fatal("unrelated remote file must never be deleted")
	}
}

func TestManagerPruneOnlyMatchingScope(t *testing.T) {
	home := t.TempDir()
	fake := newFakeRemoteTarget()
	fake.entries["unrelated.tar.gz"] = RemoteEntry{Name: "unrelated.tar.gz", ModTime: time.Unix(1, 0).UTC()}
	fake.entries["memory-backup-20261220-000001.tar.gz.enc"] = RemoteEntry{
		Name:    "memory-backup-20261220-000001.tar.gz.enc",
		ModTime: time.Unix(100, 0).UTC(),
	}
	fake.entries["memory-backup-20261221-000001.tar.gz.enc"] = RemoteEntry{
		Name:    "memory-backup-20261221-000001.tar.gz.enc",
		ModTime: time.Unix(200, 0).UTC(),
	}
	fake.entries["full-backup-20261219-000001.tar.gz.enc"] = RemoteEntry{
		Name:    "full-backup-20261219-000001.tar.gz.enc",
		ModTime: time.Unix(50, 0).UTC(),
	}

	mgr := NewManager(home)
	mgr.targetFactory = func(*config.Config) (RemoteTarget, error) { return fake, nil }

	cfg := config.DefaultConfig()
	cfg.Agents.Defaults.Workspace = filepath.Join(home, "workspace")
	cfg.Backup.Remote = config.BackupRemoteConfig{
		Enabled:    true,
		Provider:   "webdav",
		SyncMemory: true,
		SyncFull:   false,
		Retention:  1,
		WebDAV:     config.BackupWebDAVConfig{URL: "https://dav.example.com"},
	}

	res, err := mgr.SyncNow(context.Background(), cfg)
	if err != nil {
		t.Fatalf("SyncNow: %v", err)
	}
	if len(res.Pruned) != 1 || res.Pruned[0] != "memory-backup-20261220-000001.tar.gz.enc" {
		t.Fatalf("unexpected pruned list: %v", res.Pruned)
	}
	if _, ok := fake.entries["unrelated.tar.gz"]; !ok {
		t.Fatal("unrelated file was deleted")
	}
	if _, ok := fake.entries["full-backup-20261219-000001.tar.gz.enc"]; !ok {
		t.Fatal("full backup was deleted while syncing only memory scope")
	}
}

func TestManagerPullArchiveValidation(t *testing.T) {
	home := t.TempDir()
	fake := newFakeRemoteTarget()
	fake.entries["memory-backup-20261229-000001.tar.gz.enc"] = RemoteEntry{
		Name: "memory-backup-20261229-000001.tar.gz.enc",
	}

	mgr := NewManager(home)
	mgr.targetFactory = func(*config.Config) (RemoteTarget, error) { return fake, nil }

	cfg := config.DefaultConfig()
	cfg.Agents.Defaults.Workspace = filepath.Join(home, "workspace")
	cfg.Backup.Remote = config.BackupRemoteConfig{
		Enabled:  true,
		Provider: "webdav",
		WebDAV:   config.BackupWebDAVConfig{URL: "https://dav.example.com"},
	}

	if _, _, err := mgr.PullArchive(context.Background(), cfg, "../escape.tar.gz"); err == nil {
		t.Fatal("expected traversal rejection")
	}
	if _, _, err := mgr.PullArchive(context.Background(), cfg, "other-file.tar.gz"); err == nil {
		t.Fatal("expected unsupported name rejection")
	}
	scope, dst, err := mgr.PullArchive(context.Background(), cfg, "memory-backup-20261229-000001.tar.gz.enc")
	if err != nil {
		t.Fatalf("PullArchive: %v", err)
	}
	if scope != "memory" {
		t.Fatalf("unexpected scope %q", scope)
	}
	if _, err := os.Stat(dst); err != nil {
		t.Fatalf("pulled file missing: %v", err)
	}
}
