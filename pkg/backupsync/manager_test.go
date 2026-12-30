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

	"github.com/sipeed/picoclaw/pkg/backupcrypto"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/memstore"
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

func writeTestEncryptedArchive(t *testing.T, dir, name, scope string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "src.tar.gz")
	if err := os.WriteFile(src, []byte("test-archive-payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, name)
	_, err := backupcrypto.EncryptFile(src, dst, "strong-passphrase", backupcrypto.Options{
		Scope:        scope,
		KDFTime:      1,
		KDFMemoryKiB: 8192,
		KDFThreads:   1,
	})
	if err != nil {
		t.Fatalf("EncryptFile %s: %v", name, err)
	}
	return dst
}

func TestManagerRejectsUnencryptedSyncPolicy(t *testing.T) {
	t.Run("sync_full without encryption", func(t *testing.T) {
		home := t.TempDir()
		mgr := NewManager(home)
		cfg := config.DefaultConfig()
		cfg.Backup.Remote.Enabled = true
		cfg.Backup.Remote.Provider = "webdav"
		cfg.Backup.Remote.SyncFull = true
		cfg.Backup.Remote.WebDAV.URL = "https://dav.example.com"

		if err := ValidateRemoteSyncPolicy(cfg); err == nil {
			t.Fatal("expected ValidateRemoteSyncPolicy error when sync_full enabled without encryption")
		}
		if _, err := mgr.SyncNow(context.Background(), cfg); err == nil {
			t.Fatal("expected SyncNow error when sync_full enabled without encryption")
		}
	})

	t.Run("sync_memory without encryption", func(t *testing.T) {
		home := t.TempDir()
		mgr := NewManager(home)
		cfg := config.DefaultConfig()
		cfg.Backup.Remote.Enabled = true
		cfg.Backup.Remote.Provider = "webdav"
		cfg.Backup.Remote.SyncMemory = true
		cfg.Backup.Remote.WebDAV.URL = "https://dav.example.com"

		if err := ValidateRemoteSyncPolicy(cfg); err == nil {
			t.Fatal("expected ValidateRemoteSyncPolicy error when sync_memory enabled without encryption")
		}
		if _, err := mgr.SyncNow(context.Background(), cfg); err == nil {
			t.Fatal("expected SyncNow error when sync_memory enabled without encryption")
		}
	})
}

func TestManagerSkipsLegacyPlaintextAndUploadsEncrypted(t *testing.T) {
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	cfg := config.DefaultConfig()
	cfg.Agents.Defaults.Workspace = workspace
	cfg.Backup.Encryption.Enabled = true
	cfg.Backup.Encryption.Passphrase.Set("strong-passphrase")
	cfg.Backup.Remote = config.BackupRemoteConfig{
		Enabled:    true,
		Provider:   "webdav",
		SyncMemory: true,
		SyncFull:   true,
		Retention:  1,
		WebDAV:     config.BackupWebDAVConfig{URL: "https://dav.example.com"},
	}

	fullDir := filepath.Join(home, "backups")
	memDir := memstore.BackupDirFor(memstore.ResolveDBPath(workspace, cfg.Memory.DBPath))
	if err := os.MkdirAll(fullDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(memDir, 0o700); err != nil {
		t.Fatal(err)
	}

	plainFullName := "full-backup-20261229-000001.tar.gz"
	plainMemName := "memory-backup-20261229-000001.tar.gz"
	encFullName := "full-backup-20261230-000001.tar.gz.enc"
	encMemName := "memory-backup-20261230-000001.tar.gz.enc"

	if err := os.WriteFile(filepath.Join(fullDir, plainFullName), []byte("plain-full"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(memDir, plainMemName), []byte("plain-mem"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeTestEncryptedArchive(t, fullDir, encFullName, "full")
	writeTestEncryptedArchive(t, memDir, encMemName, "memory")

	fake := newFakeRemoteTarget()
	fake.entries["notes.txt"] = RemoteEntry{Name: "notes.txt", ModTime: time.Unix(1, 0).UTC()}
	fake.entries["full-backup-20261220-000001.tar.gz.enc"] = RemoteEntry{
		Name:    "full-backup-20261220-000001.tar.gz.enc",
		ModTime: time.Unix(100, 0).UTC(),
	}
	fake.entries["memory-backup-20261220-000001.tar.gz.enc"] = RemoteEntry{
		Name:    "memory-backup-20261220-000001.tar.gz.enc",
		ModTime: time.Unix(100, 0).UTC(),
	}

	mgr := NewManager(home)
	mgr.targetFactory = func(*config.Config) (RemoteTarget, error) { return fake, nil }

	res, err := mgr.SyncNow(context.Background(), cfg)
	if err != nil {
		t.Fatalf("expected legacy plaintext to be skipped without failing sync, got: %v", err)
	}
	if len(fake.uploaded) != 2 {
		t.Fatalf("expected 2 encrypted uploads, got %v", fake.uploaded)
	}
	for _, name := range fake.uploaded {
		if name == plainFullName || name == plainMemName {
			t.Fatalf("plaintext archive %q must never be uploaded", name)
		}
	}
	if len(res.SkippedPlaintext) != 2 ||
		res.SkippedPlaintext[0] != plainFullName ||
		res.SkippedPlaintext[1] != plainMemName {
		t.Fatalf("unexpected SkippedPlaintext: %v", res.SkippedPlaintext)
	}
	if len(res.State.SkippedPlaintext) != 2 ||
		res.State.SkippedPlaintext[0] != plainFullName ||
		res.State.SkippedPlaintext[1] != plainMemName {
		t.Fatalf("unexpected State.SkippedPlaintext: %v", res.State.SkippedPlaintext)
	}
	if len(res.Pruned) != 2 {
		t.Fatalf("expected old encrypted archives in both scopes to be pruned, got: %v", res.Pruned)
	}
	if _, exists := fake.entries["notes.txt"]; !exists {
		t.Fatal("unrelated remote file must never be deleted")
	}
}

func TestManagerRejectsDisguisedEncryptedArchive(t *testing.T) {
	home := t.TempDir()
	backupDir := filepath.Join(home, "backups")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		t.Fatal(err)
	}
	disguised := filepath.Join(backupDir, "full-backup-20261229-000002.tar.gz.enc")
	if err := os.WriteFile(disguised, []byte("not-actually-encrypted"), 0o600); err != nil {
		t.Fatal(err)
	}

	fake := newFakeRemoteTarget()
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
	if err == nil || !strings.Contains(err.Error(), ErrPlaintextSyncDenied.Error()) {
		t.Fatalf("expected disguised plaintext rejection, got %v", err)
	}
	if len(fake.uploaded) != 0 {
		t.Fatalf("disguised archive must not be uploaded: %v", fake.uploaded)
	}
	if len(fake.deleted) != 0 {
		t.Fatalf("must not prune scope when disguised archive failed validation: %v", fake.deleted)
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
	cfg.Backup.Encryption.Enabled = true
	cfg.Backup.Encryption.Passphrase.Set("strong-passphrase")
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
	cfg.Backup.Encryption.Enabled = true
	cfg.Backup.Encryption.Passphrase.Set("strong-passphrase")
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
