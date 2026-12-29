package memory

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/sipeed/picoclaw/cmd/picoclaw/internal"
	"github.com/sipeed/picoclaw/pkg/backupcrypto"
	"github.com/sipeed/picoclaw/pkg/backupsync"
	"github.com/sipeed/picoclaw/pkg/config"
)

const backupPassphraseEnv = "PICOCLAW_BACKUP_PASSPHRASE"

func resolveBackupPassphrase(flagPass string, cfg *config.Config, encrypt bool) (string, error) {
	if p := strings.TrimSpace(flagPass); p != "" {
		return p, nil
	}
	envPass := strings.TrimSpace(os.Getenv(backupPassphraseEnv))
	var cfgPass string
	cfgEnabled := false
	if cfg != nil {
		cfgEnabled = cfg.Backup.Encryption.Enabled
		cfgPass = strings.TrimSpace(cfg.Backup.Encryption.Passphrase.String())
	}
	if encrypt || cfgEnabled {
		if envPass != "" {
			return envPass, nil
		}
		if cfgPass != "" {
			return cfgPass, nil
		}
		if encrypt {
			return "", fmt.Errorf(
				"encryption requested via --encrypt, but no passphrase was provided (use --passphrase, %s, or backup.encryption.passphrase)",
				backupPassphraseEnv,
			)
		}
		return "", fmt.Errorf(
			"backup.encryption.enabled is true, but no passphrase is configured (use --passphrase or %s)",
			backupPassphraseEnv,
		)
	}
	return "", nil
}

func resolveRestorePassphrase(flagPass string, cfg *config.Config) string {
	if p := strings.TrimSpace(flagPass); p != "" {
		return p
	}
	if p := strings.TrimSpace(os.Getenv(backupPassphraseEnv)); p != "" {
		return p
	}
	if cfg != nil {
		return strings.TrimSpace(cfg.Backup.Encryption.Passphrase.String())
	}
	return ""
}

func newRemoteCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remote",
		Short: "Manage remote backup synchronization (WebDAV or S3-compatible)",
	}
	cmd.AddCommand(
		newRemoteTestCommand(),
		newRemoteListCommand(),
		newRemoteSyncCommand(),
		newRemotePullCommand(),
	)
	return cmd
}

func newRemoteTestCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "test",
		Short: "Test connectivity to the configured remote backup storage",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := internal.LoadConfig()
			if err != nil {
				return err
			}
			target, err := backupsync.NewTargetFromConfig(cfg)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err := target.TestConnection(ctx); err != nil {
				return err
			}
			return encodeJSON(cmd, map[string]any{
				"ok":       true,
				"provider": target.Provider(),
			})
		},
	}
}

func newRemoteListCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List backup archives on the configured remote storage",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := internal.LoadConfig()
			if err != nil {
				return err
			}
			if !cfg.Backup.Remote.Enabled {
				return fmt.Errorf("backup.remote.enabled is false")
			}
			target, err := backupsync.NewTargetFromConfig(cfg)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			entries, err := target.List(ctx)
			if err != nil {
				return err
			}
			return encodeJSON(cmd, map[string]any{
				"provider": target.Provider(),
				"entries":  entries,
			})
		},
	}
}

func newRemoteSyncCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "sync",
		Short: "Synchronize local backup archives to the configured remote storage",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := internal.LoadConfig()
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			result, err := backupsync.NewManager(config.GetHome()).SyncNow(ctx, cfg)
			if err != nil {
				return err
			}
			return encodeJSON(cmd, result)
		},
	}
}

func newRemotePullCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "pull <name>",
		Short: "Download a remote backup archive into the local backup directory",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := internal.LoadConfig()
			if err != nil {
				return err
			}
			name := strings.TrimSpace(args[0])
			if err := backupsync.ValidateRemoteName(name); err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			scope, dstPath, err := backupsync.NewManager(config.GetHome()).PullArchive(ctx, cfg, name)
			if err != nil {
				return err
			}
			return encodeJSON(cmd, map[string]any{
				"ok":        true,
				"name":      name,
				"scope":     scope,
				"path":      dstPath,
				"encrypted": backupcrypto.IsEncryptedName(name),
			})
		},
	}
}
