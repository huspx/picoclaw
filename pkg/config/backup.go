package config

import (
	"fmt"
	"net/url"
	"strings"
)

const (
	// DefaultBackupKDF is the default KDF identifier for encrypted backup archives.
	DefaultBackupKDF = "argon2id"
	// DefaultBackupRemoteRetention is the default number of archives kept per scope on remote storage.
	DefaultBackupRemoteRetention = 5
	// MinBackupPassphraseLen is the minimum length required for an enabled backup encryption passphrase.
	MinBackupPassphraseLen = 8
	// MaxBackupRemoteRetention is the maximum allowed remote retention count per scope.
	MaxBackupRemoteRetention = 100
)

// BackupConfig configures optional backup archive encryption and remote storage sync.
// Sensitive credentials are stored exclusively in .security.yml via MarshalYAML.
type BackupConfig struct {
	Encryption BackupEncryptionConfig `json:"encryption,omitzero" yaml:"encryption,omitempty"`
	Remote     BackupRemoteConfig     `json:"remote,omitzero"     yaml:"remote,omitempty"`
}

// BackupEncryptionConfig configures authenticated encryption for backup archives.
type BackupEncryptionConfig struct {
	Enabled    bool         `json:"enabled,omitempty"   yaml:"-"`
	Passphrase SecureString `json:"passphrase,omitzero" yaml:"passphrase,omitempty"`
	KDF        string       `json:"kdf,omitempty"       yaml:"-"`
}

// BackupRemoteConfig configures remote backup synchronization (WebDAV or S3-compatible).
type BackupRemoteConfig struct {
	Enabled    bool               `json:"enabled,omitempty"     yaml:"-"`
	Provider   string             `json:"provider,omitempty"    yaml:"-"`
	SyncMemory bool               `json:"sync_memory,omitempty" yaml:"-"`
	SyncFull   bool               `json:"sync_full,omitempty"   yaml:"-"`
	Retention  int                `json:"retention,omitempty"   yaml:"-"`
	AutoSync   bool               `json:"auto_sync,omitempty"   yaml:"-"`
	WebDAV     BackupWebDAVConfig `json:"webdav,omitzero"       yaml:"webdav,omitempty"`
	S3         BackupS3Config     `json:"s3,omitzero"           yaml:"s3,omitempty"`
}

// BackupWebDAVConfig configures a WebDAV remote backup target.
type BackupWebDAVConfig struct {
	URL                 string       `json:"url,omitempty"                   yaml:"-"`
	Username            string       `json:"username,omitempty"              yaml:"-"`
	Password            SecureString `json:"password,omitzero"               yaml:"password,omitempty"`
	Prefix              string       `json:"prefix,omitempty"                yaml:"-"`
	AllowInsecureHTTP   bool         `json:"allow_insecure_http,omitempty"   yaml:"-"`
	AllowPrivateNetwork bool         `json:"allow_private_network,omitempty" yaml:"-"`
}

// BackupS3Config configures an S3-compatible remote backup target.
type BackupS3Config struct {
	Endpoint            string       `json:"endpoint,omitempty"              yaml:"-"`
	Region              string       `json:"region,omitempty"                yaml:"-"`
	Bucket              string       `json:"bucket,omitempty"                yaml:"-"`
	Prefix              string       `json:"prefix,omitempty"                yaml:"-"`
	AccessKeyID         string       `json:"access_key_id,omitempty"         yaml:"-"`
	SecretAccessKey     SecureString `json:"secret_access_key,omitzero"      yaml:"secret_access_key,omitempty"`
	UsePathStyle        bool         `json:"use_path_style,omitempty"        yaml:"-"`
	AllowInsecureHTTP   bool         `json:"allow_insecure_http,omitempty"   yaml:"-"`
	AllowPrivateNetwork bool         `json:"allow_private_network,omitempty" yaml:"-"`
}

// IsZero reports whether all backup config fields are zero.
func (c BackupConfig) IsZero() bool {
	return c.Encryption.IsZero() && c.Remote.IsZero()
}

// IsZero reports whether all encryption config fields are zero.
func (c BackupEncryptionConfig) IsZero() bool {
	return !c.Enabled && c.Passphrase.IsZero() && c.KDF == ""
}

// IsZero reports whether all remote config fields are zero.
func (c BackupRemoteConfig) IsZero() bool {
	return !c.Enabled && c.Provider == "" && !c.SyncMemory && !c.SyncFull &&
		c.Retention == 0 && !c.AutoSync && c.WebDAV.IsZero() && c.S3.IsZero()
}

// IsZero reports whether all WebDAV config fields are zero.
func (c BackupWebDAVConfig) IsZero() bool {
	return c.URL == "" && c.Username == "" && c.Password.IsZero() &&
		c.Prefix == "" && !c.AllowInsecureHTTP && !c.AllowPrivateNetwork
}

// IsZero reports whether all S3 config fields are zero.
func (c BackupS3Config) IsZero() bool {
	return c.Endpoint == "" && c.Region == "" && c.Bucket == "" && c.Prefix == "" &&
		c.AccessKeyID == "" && c.SecretAccessKey.IsZero() && !c.UsePathStyle &&
		!c.AllowInsecureHTTP && !c.AllowPrivateNetwork
}

// EffectiveKDF returns the normalized KDF name, defaulting to argon2id.
func (c BackupEncryptionConfig) EffectiveKDF() string {
	kdf := strings.ToLower(strings.TrimSpace(c.KDF))
	if kdf == "" {
		return DefaultBackupKDF
	}
	return kdf
}

// ActivePassphrase returns the trimmed encryption passphrase when encryption is enabled.
func (c BackupEncryptionConfig) ActivePassphrase() string {
	if !c.Enabled {
		return ""
	}
	return strings.TrimSpace(c.Passphrase.String())
}

// EffectiveRetention returns the remote retention count per archive scope,
// defaulting to DefaultBackupRemoteRetention when unset.
func (c BackupRemoteConfig) EffectiveRetention() int {
	if c.Retention < 1 {
		return DefaultBackupRemoteRetention
	}
	if c.Retention > MaxBackupRemoteRetention {
		return MaxBackupRemoteRetention
	}
	return c.Retention
}

// MarshalYAML exports only sensitive backup credentials to .security.yml.
// Non-sensitive backup settings remain in config.json.
func (c BackupConfig) MarshalYAML() (any, error) {
	hasPassphrase := !c.Encryption.Passphrase.IsZero() && c.Encryption.Passphrase.String() != ""
	hasWebDAVPass := !c.Remote.WebDAV.Password.IsZero() && c.Remote.WebDAV.Password.String() != ""
	hasS3Secret := !c.Remote.S3.SecretAccessKey.IsZero() && c.Remote.S3.SecretAccessKey.String() != ""
	if !hasPassphrase && !hasWebDAVPass && !hasS3Secret {
		return nil, nil
	}

	type secureEncryption struct {
		Passphrase SecureString `yaml:"passphrase,omitempty"`
	}
	type secureWebDAV struct {
		Password SecureString `yaml:"password,omitempty"`
	}
	type secureS3 struct {
		SecretAccessKey SecureString `yaml:"secret_access_key,omitempty"`
	}
	type secureRemote struct {
		WebDAV secureWebDAV `yaml:"webdav,omitempty"`
		S3     secureS3     `yaml:"s3,omitempty"`
	}
	out := struct {
		Encryption secureEncryption `yaml:"encryption,omitempty"`
		Remote     secureRemote     `yaml:"remote,omitempty"`
	}{}
	if hasPassphrase {
		out.Encryption.Passphrase = c.Encryption.Passphrase
	}
	if hasWebDAVPass {
		out.Remote.WebDAV.Password = c.Remote.WebDAV.Password
	}
	if hasS3Secret {
		out.Remote.S3.SecretAccessKey = c.Remote.S3.SecretAccessKey
	}
	return out, nil
}

// Validate checks backup encryption and remote synchronization invariants.
func (c BackupConfig) Validate() []string {
	var errs []string

	if kdf := strings.ToLower(strings.TrimSpace(c.Encryption.KDF)); kdf != "" && kdf != DefaultBackupKDF {
		errs = append(
			errs,
			fmt.Sprintf("backup.encryption.kdf %q is not supported (want %s)", c.Encryption.KDF, DefaultBackupKDF),
		)
	}

	passphrase := strings.TrimSpace(c.Encryption.Passphrase.String())
	if c.Encryption.Enabled {
		if passphrase == "" {
			errs = append(errs, "backup.encryption.passphrase is required when backup.encryption.enabled is true")
		} else if len([]rune(passphrase)) < MinBackupPassphraseLen {
			errs = append(errs, fmt.Sprintf(
				"backup.encryption.passphrase must be at least %d characters when encryption is enabled",
				MinBackupPassphraseLen,
			))
		}
	}

	if c.Remote.Retention < 0 || c.Remote.Retention > MaxBackupRemoteRetention {
		errs = append(errs, fmt.Sprintf(
			"backup.remote.retention %d is out of valid range (1-%d)",
			c.Remote.Retention,
			MaxBackupRemoteRetention,
		))
	}

	if !c.Remote.Enabled {
		return errs
	}

	// Hard policy: full backups contain .security.yml and launcher-auth.db and
	// must never be synced to remote storage without encryption enabled.
	if c.Remote.SyncFull && (!c.Encryption.Enabled || passphrase == "") {
		errs = append(errs, "backup.remote.sync_full requires backup.encryption.enabled with a non-empty passphrase")
	}

	provider := strings.ToLower(strings.TrimSpace(c.Remote.Provider))
	switch provider {
	case "webdav":
		errs = append(
			errs,
			validateBackupRemoteURL(
				"backup.remote.webdav.url",
				c.Remote.WebDAV.URL,
				true,
				c.Remote.WebDAV.AllowInsecureHTTP,
			)...)
	case "s3":
		if strings.TrimSpace(c.Remote.S3.Bucket) == "" {
			errs = append(errs, "backup.remote.s3.bucket is required when provider is s3")
		}
		if strings.TrimSpace(c.Remote.S3.AccessKeyID) == "" {
			errs = append(errs, "backup.remote.s3.access_key_id is required when provider is s3")
		}
		if strings.TrimSpace(c.Remote.S3.SecretAccessKey.String()) == "" {
			errs = append(errs, "backup.remote.s3.secret_access_key is required when provider is s3")
		}
		errs = append(
			errs,
			validateBackupRemoteURL(
				"backup.remote.s3.endpoint",
				c.Remote.S3.Endpoint,
				false,
				c.Remote.S3.AllowInsecureHTTP,
			)...)
	default:
		errs = append(
			errs,
			fmt.Sprintf("backup.remote.provider %q is not supported (want webdav or s3)", c.Remote.Provider),
		)
	}

	return errs
}

func validateBackupRemoteURL(field, raw string, required, allowInsecureHTTP bool) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if required {
			return []string{field + " is required"}
		}
		return nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return []string{fmt.Sprintf("%s is invalid: %v", field, err)}
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return []string{fmt.Sprintf("%s scheme %q is not supported (want http or https)", field, parsed.Scheme)}
	}
	if parsed.Host == "" || parsed.Hostname() == "" {
		return []string{field + " is missing host"}
	}
	if parsed.User != nil {
		return []string{field + " must not contain embedded credentials"}
	}
	if scheme == "http" && !allowInsecureHTTP {
		return []string{field + " uses http; set allow_insecure_http=true to allow plaintext transport"}
	}
	return nil
}
