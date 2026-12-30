package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBackupConfigSecurityRoundTrip(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	secPath := SecurityPath(cfgPath)

	cfg := DefaultConfig()
	cfg.Backup = BackupConfig{
		Encryption: BackupEncryptionConfig{
			Enabled: true,
			KDF:     DefaultBackupKDF,
		},
		Remote: BackupRemoteConfig{
			Enabled:    true,
			Provider:   "webdav",
			SyncMemory: true,
			SyncFull:   true,
			Retention:  7,
			AutoSync:   true,
			WebDAV: BackupWebDAVConfig{
				URL:                 "https://dav.example.com/backups",
				Username:            "alice",
				Prefix:              "pico",
				AllowPrivateNetwork: true,
			},
			S3: BackupS3Config{
				Endpoint:     "https://s3.example.com",
				Region:       "us-west-2",
				Bucket:       "my-bucket",
				Prefix:       "pico",
				AccessKeyID:  "AKIAEXAMPLE",
				UsePathStyle: true,
			},
		},
	}
	cfg.Backup.Encryption.Passphrase.Set("super-secret-passphrase")
	cfg.Backup.Remote.WebDAV.Password.Set("dav-secret-password")
	cfg.Backup.Remote.S3.SecretAccessKey.Set("s3-secret-access-key")

	if err := SaveConfig(cfgPath, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	rawJSON, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config.json: %v", err)
	}
	jsonText := string(rawJSON)
	for _, secret := range []string{"super-secret-passphrase", "dav-secret-password", "s3-secret-access-key", "[NOT_HERE]"} {
		if strings.Contains(jsonText, secret) {
			t.Fatalf("config.json unexpectedly contains %q", secret)
		}
	}

	rawYAML, err := os.ReadFile(secPath)
	if err != nil {
		t.Fatalf("read .security.yml: %v", err)
	}
	yamlText := string(rawYAML)
	if !strings.Contains(yamlText, "backup:") {
		t.Fatalf(".security.yml missing backup section:\n%s", yamlText)
	}
	for _, nonSecret := range []string{"dav.example.com", "AKIAEXAMPLE", "my-bucket", "argon2id"} {
		if strings.Contains(yamlText, nonSecret) {
			t.Fatalf(".security.yml unexpectedly contains non-secret value %q", nonSecret)
		}
	}

	loaded, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if !loaded.Backup.Encryption.Enabled || loaded.Backup.Encryption.EffectiveKDF() != DefaultBackupKDF {
		t.Fatalf("unexpected encryption config: %+v", loaded.Backup.Encryption)
	}
	if got := loaded.Backup.Encryption.Passphrase.String(); got != "super-secret-passphrase" {
		t.Fatalf("passphrase round-trip mismatch: got %q", got)
	}
	if got := loaded.Backup.Remote.WebDAV.Password.String(); got != "dav-secret-password" {
		t.Fatalf("webdav password round-trip mismatch: got %q", got)
	}
	if got := loaded.Backup.Remote.S3.SecretAccessKey.String(); got != "s3-secret-access-key" {
		t.Fatalf("s3 secret round-trip mismatch: got %q", got)
	}
	if loaded.Backup.Remote.WebDAV.URL != "https://dav.example.com/backups" {
		t.Fatalf("webdav URL lost: %q", loaded.Backup.Remote.WebDAV.URL)
	}
	if loaded.Backup.Remote.S3.Bucket != "my-bucket" || !loaded.Backup.Remote.S3.UsePathStyle {
		t.Fatalf("s3 non-secret fields lost: %+v", loaded.Backup.Remote.S3)
	}
	if loaded.Backup.Remote.Retention != 7 || !loaded.Backup.Remote.AutoSync {
		t.Fatalf("remote policy lost: %+v", loaded.Backup.Remote)
	}
}

func TestBackupConfigValidate(t *testing.T) {
	t.Run("full sync requires encryption enabled", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Backup.Remote = BackupRemoteConfig{
			Enabled:  true,
			Provider: "webdav",
			SyncFull: true,
			WebDAV:   BackupWebDAVConfig{URL: "https://dav.example.com"},
		}
		errs := cfg.Backup.Validate()
		if len(errs) == 0 ||
			!strings.Contains(strings.Join(errs, "; "), "requires backup.encryption.enabled") {
			t.Fatalf("expected sync_full encryption error, got %v", errs)
		}
	})

	t.Run("memory sync requires encryption enabled", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Backup.Remote = BackupRemoteConfig{
			Enabled:    true,
			Provider:   "webdav",
			SyncMemory: true,
			WebDAV:     BackupWebDAVConfig{URL: "https://dav.example.com"},
		}
		errs := cfg.Backup.Validate()
		if len(errs) == 0 ||
			!strings.Contains(strings.Join(errs, "; "), "requires backup.encryption.enabled") {
			t.Fatalf("expected sync_memory encryption error, got %v", errs)
		}
	})

	t.Run("full sync requires non-empty passphrase", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Backup.Encryption.Enabled = true
		cfg.Backup.Remote = BackupRemoteConfig{
			Enabled:  true,
			Provider: "webdav",
			SyncFull: true,
			WebDAV:   BackupWebDAVConfig{URL: "https://dav.example.com"},
		}
		errs := cfg.Backup.Validate()
		joined := strings.Join(errs, "; ")
		if !strings.Contains(joined, "requires backup.encryption.enabled") {
			t.Fatalf("expected sync_full passphrase error, got %v", errs)
		}
	})

	t.Run("http requires allow_private_network", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Backup.Encryption.Enabled = true
		cfg.Backup.Encryption.Passphrase.Set("strong-passphrase")
		cfg.Backup.Remote = BackupRemoteConfig{
			Enabled:    true,
			Provider:   "webdav",
			SyncMemory: true,
			WebDAV: BackupWebDAVConfig{
				URL:               "http://192.168.1.10/dav",
				AllowInsecureHTTP: true,
			},
		}
		errs := strings.Join(cfg.Backup.Validate(), "; ")
		if !strings.Contains(errs, "allow_private_network") {
			t.Fatalf("expected allow_private_network error, got %s", errs)
		}
	})

	t.Run("http rejects public literal IP", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Backup.Encryption.Enabled = true
		cfg.Backup.Encryption.Passphrase.Set("strong-passphrase")
		cfg.Backup.Remote = BackupRemoteConfig{
			Enabled:    true,
			Provider:   "webdav",
			SyncMemory: true,
			WebDAV: BackupWebDAVConfig{
				URL:                 "http://8.8.8.8/dav",
				AllowInsecureHTTP:   true,
				AllowPrivateNetwork: true,
			},
		}
		errs := strings.Join(cfg.Backup.Validate(), "; ")
		if !strings.Contains(errs, "public IP") {
			t.Fatalf("expected public IP rejection, got %s", errs)
		}
	})

	t.Run("http allows private IP with both flags", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Backup.Encryption.Enabled = true
		cfg.Backup.Encryption.Passphrase.Set("strong-passphrase")
		cfg.Backup.Remote = BackupRemoteConfig{
			Enabled:    true,
			Provider:   "webdav",
			SyncMemory: true,
			WebDAV: BackupWebDAVConfig{
				URL:                 "http://192.168.1.10/dav",
				AllowInsecureHTTP:   true,
				AllowPrivateNetwork: true,
			},
		}
		if errs := cfg.Backup.Validate(); len(errs) != 0 {
			t.Fatalf("expected private HTTP with both flags to be valid, got %v", errs)
		}
	})

	t.Run("valid encrypted webdav full sync", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Backup.Encryption.Enabled = true
		cfg.Backup.Encryption.Passphrase.Set("strong-passphrase")
		cfg.Backup.Remote = BackupRemoteConfig{
			Enabled:    true,
			Provider:   "webdav",
			SyncMemory: true,
			SyncFull:   true,
			Retention:  5,
			WebDAV:     BackupWebDAVConfig{URL: "https://dav.example.com"},
		}
		if errs := cfg.Backup.Validate(); len(errs) != 0 {
			t.Fatalf("expected valid config, got %v", errs)
		}
	})

	t.Run("s3 missing required fields and http guard", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Backup.Remote = BackupRemoteConfig{
			Enabled:    true,
			Provider:   "s3",
			SyncMemory: true,
			S3:         BackupS3Config{Endpoint: "http://minio.local:9000"},
		}
		errs := strings.Join(cfg.Backup.Validate(), "; ")
		for _, want := range []string{"bucket", "access_key_id", "secret_access_key", "allow_insecure_http"} {
			if !strings.Contains(errs, want) {
				t.Fatalf("expected error containing %q, got %s", want, errs)
			}
		}
	})
}
