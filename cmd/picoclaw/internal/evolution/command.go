package evolution

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/sipeed/picoclaw/cmd/picoclaw/internal"
	"github.com/sipeed/picoclaw/pkg/agent"
	"github.com/sipeed/picoclaw/pkg/config"
	pkgevolution "github.com/sipeed/picoclaw/pkg/evolution"
	"github.com/sipeed/picoclaw/pkg/pid"
)

func NewEvolutionCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "evolution",
		Short: "Inspect, trigger, and roll back agent self-evolution runs",
	}

	cmd.AddCommand(
		newStatusCommand(),
		newRunCommand(),
		newBackupsCommand(),
		newRollbackCommand(),
	)
	return cmd
}

func loadConfigAndWorkspace(workspaceFlag string) (*config.Config, string, error) {
	cfg, err := internal.LoadConfig()
	if err != nil {
		return nil, "", err
	}
	workspace := strings.TrimSpace(workspaceFlag)
	if workspace == "" {
		workspace = strings.TrimSpace(cfg.WorkspacePath())
	}
	return cfg, workspace, nil
}

func gatewayBaseURL(data *pid.PidFileData) string {
	host := strings.TrimSpace(data.Host)
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(data.Port))
}

func newStatusCommand() *cobra.Command {
	var (
		workspace  string
		jsonOutput bool
	)
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show evolution configuration and artifact counts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, ws, err := loadConfigAndWorkspace(workspace)
			if err != nil {
				return err
			}
			status := agent.BuildEvolutionStatus(cfg, ws)
			gatewayRunning := false
			if data := pid.ReadPidFileWithCheck(internal.GetPicoclawHome()); data != nil && data.Token != "" {
				gatewayRunning = true
			}
			if jsonOutput {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(map[string]any{
					"status":          status,
					"gateway_running": gatewayRunning,
				})
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Enabled: %t\n", status.Enabled)
			fmt.Fprintf(out, "Mode: %s\n", status.Mode)
			fmt.Fprintf(out, "Trigger: %s\n", status.ColdPathTrigger)
			fmt.Fprintf(out, "Workspace: %s\n", status.Workspace)
			fmt.Fprintf(out, "LLM Enabled: %t (receivers: %s)\n",
				status.LLMEnabled,
				strings.Join(status.LLMAllowedReceivers, ", "),
			)
			fmt.Fprintf(out, "Records: tasks=%d patterns=%d drafts=%d backups=%d\n",
				status.TaskCount, status.PatternCount, status.DraftCount, status.BackupCount,
			)
			fmt.Fprintf(out, "Gateway Running: %t\n", gatewayRunning)
			return nil
		},
	}
	cmd.Flags().StringVar(&workspace, "workspace", "", "Workspace directory override")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Output status as JSON")
	return cmd
}

func newRunCommand() *cobra.Command {
	var (
		workspace  string
		jsonOutput bool
	)
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run one evolution cold-path cycle",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, ws, err := loadConfigAndWorkspace(workspace)
			if err != nil {
				return err
			}
			if source, report, handled, gwErr := tryTriggerViaGateway(cmd.Context(), ws); handled {
				if gwErr != nil {
					return gwErr
				}
				return printRunReport(cmd.OutOrStdout(), source, report, jsonOutput)
			}
			report, err := agent.RunEvolutionColdPathOffline(cmd.Context(), cfg, ws)
			if err != nil {
				return err
			}
			return printRunReport(cmd.OutOrStdout(), "local", report, jsonOutput)
		},
	}
	cmd.Flags().StringVar(&workspace, "workspace", "", "Workspace directory override")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Output report as JSON")
	return cmd
}

func tryTriggerViaGateway(
	ctx context.Context,
	workspace string,
) (source string, report pkgevolution.ColdPathReport, handled bool, err error) {
	data := pid.ReadPidFileWithCheck(internal.GetPicoclawHome())
	if data == nil || data.Token == "" {
		return "", pkgevolution.ColdPathReport{}, false, nil
	}
	payload, marshalErr := json.Marshal(map[string]string{"workspace": workspace})
	if marshalErr != nil {
		return "", pkgevolution.ColdPathReport{}, true, marshalErr
	}
	if ctx == nil {
		ctx = context.Background()
	}
	req, reqErr := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		gatewayBaseURL(data)+"/api/internal/evolution/run",
		bytes.NewReader(payload),
	)
	if reqErr != nil {
		return "", pkgevolution.ColdPathReport{}, false, nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+data.Token)

	client := &http.Client{Timeout: 120 * time.Second}
	resp, doErr := client.Do(req)
	if doErr != nil {
		return "", pkgevolution.ColdPathReport{}, false, nil
	}
	defer func() { _ = resp.Body.Close() }()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if readErr != nil {
		return "", pkgevolution.ColdPathReport{}, true, readErr
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", pkgevolution.ColdPathReport{}, true, fmt.Errorf(
			"gateway evolution run failed (HTTP %d): %s",
			resp.StatusCode,
			strings.TrimSpace(string(body)),
		)
	}
	var parsed struct {
		Source string                      `json:"source"`
		Report pkgevolution.ColdPathReport `json:"report"`
	}
	if unmarshalErr := json.Unmarshal(body, &parsed); unmarshalErr != nil {
		return "", pkgevolution.ColdPathReport{}, true, unmarshalErr
	}
	if parsed.Source == "" {
		parsed.Source = "gateway"
	}
	return parsed.Source, parsed.Report, true, nil
}

func printRunReport(out io.Writer, source string, report pkgevolution.ColdPathReport, jsonOutput bool) error {
	if jsonOutput {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{
			"source": source,
			"report": report,
		})
	}
	fmt.Fprintf(out, "Source: %s\n", source)
	fmt.Fprintf(out, "Run ID: %s\n", report.RunID)
	fmt.Fprintf(out, "Mode: %s\n", report.Mode)
	if report.SkippedReason != "" {
		fmt.Fprintf(out, "Skipped: %s\n", report.SkippedReason)
	}
	fmt.Fprintf(out, "Records considered: %d\n", report.RecordsConsidered)
	fmt.Fprintf(out, "Clusters updated: %d\n", report.ClustersUpdated)
	fmt.Fprintf(out, "Drafts created: %d (applied: %d, quarantined: %d)\n",
		report.DraftsCreated, report.DraftsApplied, report.DraftsQuarantined,
	)
	return nil
}

func newBackupsCommand() *cobra.Command {
	var (
		workspace  string
		jsonOutput bool
	)
	cmd := &cobra.Command{
		Use:   "backups [skill]",
		Short: "List skill evolution backups",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, ws, err := loadConfigAndWorkspace(workspace)
			if err != nil {
				return err
			}
			skillName := ""
			if len(args) == 1 {
				skillName = strings.TrimSpace(args[0])
			}
			applier := pkgevolution.NewApplier(pkgevolution.NewPaths(ws, cfg.Evolution.StateDir), nil)
			backups, err := applier.ListBackups(ws, skillName)
			if err != nil {
				return err
			}
			if jsonOutput {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(backups)
			}
			out := cmd.OutOrStdout()
			if len(backups) == 0 {
				fmt.Fprintln(out, "No evolution backups found.")
				return nil
			}
			for _, b := range backups {
				fmt.Fprintf(out, "%s\t%s\t%s\thad_original=%t\t%s\n",
					b.BackupID,
					b.SkillName,
					b.Source,
					b.HadOriginal,
					b.CreatedAt.UTC().Format(time.RFC3339),
				)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&workspace, "workspace", "", "Workspace directory override")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Output backups as JSON")
	return cmd
}

func newRollbackCommand() *cobra.Command {
	var (
		workspace  string
		backupID   string
		yes        bool
		force      bool
		jsonOutput bool
	)
	cmd := &cobra.Command{
		Use:   "rollback <skill>",
		Short: "Preview or execute a skill rollback from backup",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, ws, err := loadConfigAndWorkspace(workspace)
			if err != nil {
				return err
			}
			skillName := strings.TrimSpace(args[0])
			applier := pkgevolution.NewApplier(pkgevolution.NewPaths(ws, cfg.Evolution.StateDir), nil)
			out := cmd.OutOrStdout()

			if !yes {
				preview, prevErr := applier.PreviewRollback(ws, skillName, strings.TrimSpace(backupID))
				if prevErr != nil {
					return prevErr
				}
				if jsonOutput {
					enc := json.NewEncoder(out)
					enc.SetIndent("", "  ")
					return enc.Encode(preview)
				}
				fmt.Fprintf(out, "Preview rollback for %s -> backup %s (%s)\n",
					preview.SkillName, preview.Backup.BackupID, preview.Action,
				)
				if preview.Drifted {
					fmt.Fprintln(
						out,
						"WARNING: Live SKILL.md was modified since backup; pass --force with --yes to overwrite.",
					)
				}
				fmt.Fprintln(out, preview.DiffPreview)
				fmt.Fprintln(out, "\nDry run only. Re-run with --yes to apply rollback.")
				return nil
			}

			result, rbErr := applier.RollbackSkill(cmd.Context(), ws, skillName, strings.TrimSpace(backupID), force)
			if rbErr != nil {
				return rbErr
			}
			if jsonOutput {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(result)
			}
			fmt.Fprintf(out, "Rolled back %s from backup %s (action=%s, pre_rollback_backup=%s, forced=%t)\n",
				result.SkillName, result.RestoredFromBackup, result.Action, result.PreRollbackBackupID, result.Forced,
			)
			return nil
		},
	}
	cmd.Flags().StringVar(&workspace, "workspace", "", "Workspace directory override")
	cmd.Flags().StringVar(&backupID, "backup-id", "", "Specific backup ID (defaults to latest)")
	cmd.Flags().BoolVar(&yes, "yes", false, "Apply the rollback instead of only printing a diff preview")
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite live SKILL.md even if it drifted after backup")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Output result as JSON")
	return cmd
}
