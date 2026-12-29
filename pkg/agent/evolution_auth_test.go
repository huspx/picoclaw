package agent

import (
	"context"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/evolution"
	"github.com/sipeed/picoclaw/pkg/providers"
)

type evolutionAuthCountingProvider struct {
	calls  int
	models []string
	resp   string
}

func (p *evolutionAuthCountingProvider) Chat(
	_ context.Context,
	_ []providers.Message,
	_ []providers.ToolDefinition,
	model string,
	_ map[string]any,
) (*providers.LLMResponse, error) {
	p.calls++
	p.models = append(p.models, model)
	return &providers.LLMResponse{Content: p.resp}, nil
}

func (p *evolutionAuthCountingProvider) GetDefaultModel() string { return "mock-model" }

func TestEvolutionColdPathRequiresExplicitReceiverAuthorization(t *testing.T) {
	draftResp := `{"target_skill_name":"weather","draft_type":"shortcut","change_kind":"append","human_summary":"authorized draft","body_or_patch":"## Start Here\nUse native query first."}`
	for _, tc := range []struct {
		name         string
		llmEnabled   bool
		allowed      []string
		wantMinCalls int
		wantMaxCalls int
	}{
		{"disabled", false, []string{"*"}, 0, 0},
		{"not-allowlisted", true, []string{"allowed-provider/allowed-model"}, 0, 0},
		{"allowlisted", true, []string{"*"}, 1, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			seedReadyRule(t, root)
			cfg := &config.Config{
				Agents: config.AgentsConfig{Defaults: config.AgentDefaults{
					Workspace: root, ModelName: "test-model", MaxTokens: 4096, MaxToolIterations: 3,
				}},
				Evolution: config.EvolutionConfig{
					Enabled:             true,
					Mode:                "draft",
					LLMEnabled:          tc.llmEnabled,
					LLMAllowedReceivers: config.FlexibleStringSlice(tc.allowed),
				},
			}
			provider := &evolutionAuthCountingProvider{resp: draftResp}
			bridge, err := newEvolutionBridge(nil, cfg, provider)
			if err != nil {
				t.Fatal(err)
			}
			defer bridge.Close()
			if err := bridge.runtime.RunColdPathOnce(context.Background(), root); err != nil {
				t.Fatalf("RunColdPathOnce: %v", err)
			}
			if provider.calls < tc.wantMinCalls || provider.calls > tc.wantMaxCalls {
				t.Fatalf(
					"provider calls = %d models=%v, want [%d,%d]",
					provider.calls,
					provider.models,
					tc.wantMinCalls,
					tc.wantMaxCalls,
				)
			}
		})
	}
}

func TestAgentLoop_EvolutionBridgeIncognitoWiredAndPrivateRecordsStayLocal(t *testing.T) {
	root := t.TempDir()
	provider := &evolutionAuthCountingProvider{
		resp: `{"target_skill_name":"secret-skill","draft_type":"shortcut","change_kind":"create","human_summary":"should not run","body_or_patch":"---\nname: secret-skill\ndescription: x\n---\n# Secret\n"}`,
	}
	al := newEvolutionTestLoop(t, root, config.EvolutionConfig{
		Enabled:             true,
		Mode:                "draft",
		ColdPathTrigger:     "manual",
		LLMEnabled:          true,
		LLMAllowedReceivers: config.FlexibleStringSlice{"*"},
	}, provider)
	defer al.Close()

	bridge := al.currentEvolutionBridge()
	if bridge == nil || bridge.isIncognito == nil {
		t.Fatal("expected initial evolution bridge to wire isIncognito callback")
	}

	store := evolution.NewStore(evolution.NewPaths(root, ""))
	success := true
	privateRule := evolution.LearningRecord{
		ID:             "rule-private",
		Kind:           evolution.RecordKindPattern,
		WorkspaceID:    root,
		CreatedAt:      time.Unix(1700000000, 0).UTC(),
		Label:          "private-label",
		Summary:        "private summary",
		Status:         evolution.RecordStatus("ready"),
		Success:        &success,
		AgentID:        "main",
		Audience:       "private",
		Private:        true,
		SourceProvider: "openai",
		SourceModel:    "test-model",
	}
	if err := store.AppendLearningRecords([]evolution.LearningRecord{privateRule}); err != nil {
		t.Fatalf("AppendLearningRecords: %v", err)
	}

	report, err := al.RunEvolutionColdPath(context.Background(), root)
	if err != nil {
		t.Fatalf("RunEvolutionColdPath: %v", err)
	}
	if report.RunID == "" || report.Mode != "draft" {
		t.Fatalf("unexpected report: %+v", report)
	}
	if provider.calls != 0 {
		t.Fatalf("expected zero external LLM calls for private record, got %d", provider.calls)
	}
}
