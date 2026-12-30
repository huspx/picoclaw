package memory

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/sipeed/picoclaw/pkg/memstore"
)

func newActorBindingsCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "actor-bindings",
		Short: "Manage memory actor-to-owner bindings",
	}
	cmd.AddCommand(
		newActorBindingsListCommand(),
		newActorBindingsBindCommand(),
		newActorBindingsRevokeCommand(),
	)
	return cmd
}

func newActorBindingsListCommand() *cobra.Command {
	var owner string
	var includeRevoked bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List actor bindings",
		RunE: func(cmd *cobra.Command, _ []string) error {
			store, _, err := openStore()
			if err != nil {
				return err
			}
			bindings, err := store.ListActorBindings(context.Background(), owner)
			if err != nil {
				return err
			}
			if !includeRevoked {
				active := make([]memstore.ActorBinding, 0, len(bindings))
				for _, b := range bindings {
					if !b.Revoked {
						active = append(active, b)
					}
				}
				bindings = active
			}
			return encodeJSON(cmd, map[string]any{"bindings": bindings})
		},
	}
	cmd.Flags().StringVar(&owner, "owner", "", "Filter by owner principal ID")
	cmd.Flags().BoolVar(&includeRevoked, "include-revoked", false, "Include revoked bindings")
	return cmd
}

func newActorBindingsBindCommand() *cobra.Command {
	var actor, owner, channelScope string
	cmd := &cobra.Command{
		Use:   "bind",
		Short: "Bind a canonical actor ID (e.g. telegram:123) to an owner principal",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(actor) == "" || strings.TrimSpace(owner) == "" {
				return fmt.Errorf("--actor and --owner are required")
			}
			store, cfg, err := openStore()
			if err != nil {
				return err
			}
			svc := memstore.NewMemoryService(store, memstore.Config{
				Enabled:          cfg.Memory.Enabled,
				ActorBindingMode: cfg.Memory.ActorBindingMode,
			})
			mc := memstore.LegacyContext()
			binding := memstore.ActorBinding{
				CanonicalActor:   actor,
				OwnerPrincipalID: owner,
				ChannelScope:     channelScope,
			}
			if err := svc.BindActor(context.Background(), mc, binding); err != nil {
				return err
			}
			return encodeJSON(cmd, map[string]any{
				"ok":              true,
				"canonical_actor": memstore.NormalizeCanonicalActor(actor),
				"owner_principal": strings.TrimSpace(owner),
				"channel_scope":   memstore.NormalizeChannelScope(channelScope),
			})
		},
	}
	cmd.Flags().StringVar(&actor, "actor", "", "Canonical actor identifier (platform:id)")
	cmd.Flags().StringVar(&owner, "owner", "", "Owner principal ID")
	cmd.Flags().StringVar(&channelScope, "channel-scope", "", "Optional channel restriction")
	return cmd
}

func newActorBindingsRevokeCommand() *cobra.Command {
	var actor, owner string
	cmd := &cobra.Command{
		Use:   "revoke",
		Short: "Revoke an active actor binding",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(actor) == "" || strings.TrimSpace(owner) == "" {
				return fmt.Errorf("--actor and --owner are required")
			}
			store, _, err := openStore()
			if err != nil {
				return err
			}
			svc := memstore.NewMemoryService(store, memstore.Config{})
			n, err := svc.RevokeActorBinding(context.Background(), memstore.LegacyContext(), actor, owner)
			if err != nil {
				return err
			}
			return encodeJSON(cmd, map[string]any{"revoked": n})
		},
	}
	cmd.Flags().StringVar(&actor, "actor", "", "Canonical actor identifier (platform:id)")
	cmd.Flags().StringVar(&owner, "owner", "", "Owner principal ID")
	return cmd
}

func newGrantsCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "grants",
		Short: "Manage memory processing grants",
	}
	cmd.AddCommand(
		newGrantsListCommand(),
		newGrantsGrantCommand(),
		newGrantsRevokeCommand(),
		newGrantsCheckCommand(),
	)
	return cmd
}

func newGrantsListCommand() *cobra.Command {
	var owner, purpose, domain string
	var includeRevoked bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List processing grants",
		RunE: func(cmd *cobra.Command, _ []string) error {
			store, _, err := openStore()
			if err != nil {
				return err
			}
			grants, err := store.ListProcessingGrants(context.Background(), owner)
			if err != nil {
				return err
			}
			filtered := make([]memstore.ProcessingGrant, 0, len(grants))
			for _, g := range grants {
				if !includeRevoked && g.Revoked {
					continue
				}
				if purpose != "" && !strings.EqualFold(g.Purpose, purpose) {
					continue
				}
				if domain != "" && g.DomainID != domain {
					continue
				}
				filtered = append(filtered, g)
			}
			return encodeJSON(cmd, map[string]any{"grants": filtered})
		},
	}
	cmd.Flags().StringVar(&owner, "owner", "", "Filter by owner principal ID")
	cmd.Flags().StringVar(&purpose, "purpose", "", "Filter by processing purpose")
	cmd.Flags().StringVar(&domain, "domain", "", "Filter by domain ID")
	cmd.Flags().BoolVar(&includeRevoked, "include-revoked", false, "Include revoked grants")
	return cmd
}

func newGrantsGrantCommand() *cobra.Command {
	var owner, domain, purpose, recipient, scope string
	cmd := &cobra.Command{
		Use:   "grant",
		Short: "Create or re-activate a processing grant",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(purpose) == "" || strings.TrimSpace(recipient) == "" {
				return fmt.Errorf("--purpose and --recipient are required")
			}
			store, _, err := openStore()
			if err != nil {
				return err
			}
			svc := memstore.NewMemoryService(store, memstore.Config{})
			g := memstore.ProcessingGrant{
				OwnerPrincipalID: owner,
				DomainID:         domain,
				Purpose:          purpose,
				RecipientRef:     recipient,
				DataScope:        scope,
			}
			if err := svc.GrantProcessing(context.Background(), memstore.LegacyContext(), g); err != nil {
				return err
			}
			return encodeJSON(cmd, map[string]any{
				"ok":            true,
				"owner":         strings.TrimSpace(owner),
				"domain_id":     strings.TrimSpace(domain),
				"purpose":       strings.ToLower(strings.TrimSpace(purpose)),
				"recipient_ref": memstore.NormalizeRecipientRef(recipient),
				"data_scope":    memstore.NormalizeDataScope(scope),
			})
		},
	}
	cmd.Flags().StringVar(&owner, "owner", "", "Owner principal ID (empty for installation-level)")
	cmd.Flags().StringVar(&domain, "domain", "", "Domain ID (empty for all domains of this owner)")
	cmd.Flags().
		StringVar(&purpose, "purpose", "", "Purpose: chat|tool_forward|summary|llm_extraction|embedding|proactive")
	cmd.Flags().
		StringVar(&recipient, "recipient", "", "Recipient ref (provider[/model], tool:<name>, channel:<ch>[:<id>])")
	cmd.Flags().StringVar(&scope, "scope", memstore.DataScopeLongTerm, "Data scope: long_term|session|all")
	return cmd
}

func newGrantsRevokeCommand() *cobra.Command {
	var id int64
	var owner, domain, purpose, recipient string
	cmd := &cobra.Command{
		Use:   "revoke",
		Short: "Revoke a processing grant by --id or by --purpose",
		RunE: func(cmd *cobra.Command, _ []string) error {
			store, _, err := openStore()
			if err != nil {
				return err
			}
			svc := memstore.NewMemoryService(store, memstore.Config{})
			if id > 0 {
				n, err := svc.RevokeProcessingByID(context.Background(), memstore.LegacyContext(), id)
				if err != nil {
					return err
				}
				return encodeJSON(cmd, map[string]any{"revoked": n})
			}
			if strings.TrimSpace(purpose) == "" {
				return fmt.Errorf("--id or --purpose is required")
			}
			n, err := svc.RevokeProcessing(
				context.Background(), memstore.LegacyContext(), owner, domain, purpose, recipient,
			)
			if err != nil {
				return err
			}
			return encodeJSON(cmd, map[string]any{"revoked": n})
		},
	}
	cmd.Flags().Int64Var(&id, "id", 0, "Grant ID to revoke")
	cmd.Flags().StringVar(&owner, "owner", "", "Owner principal ID")
	cmd.Flags().StringVar(&domain, "domain", "", "Domain ID")
	cmd.Flags().StringVar(&purpose, "purpose", "", "Purpose")
	cmd.Flags().StringVar(&recipient, "recipient", "", "Optional recipient ref")
	return cmd
}

func newGrantsCheckCommand() *cobra.Command {
	var domain, purpose, recipient string
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Dry-run evaluate whether a processing grant allows a request",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(purpose) == "" || strings.TrimSpace(recipient) == "" {
				return fmt.Errorf("--purpose and --recipient are required")
			}
			store, _, err := openStore()
			if err != nil {
				return err
			}
			res, err := store.EvaluateProcessingGrant(context.Background(), domain, purpose, recipient)
			if err != nil {
				return err
			}
			return encodeJSON(cmd, res)
		},
	}
	cmd.Flags().StringVar(&domain, "domain", memstore.DomainLegacyUnassigned, "Target domain ID")
	cmd.Flags().StringVar(&purpose, "purpose", "", "Processing purpose")
	cmd.Flags().StringVar(&recipient, "recipient", "", "Recipient ref")
	return cmd
}
