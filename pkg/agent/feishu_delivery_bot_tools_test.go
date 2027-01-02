package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/tools"
)

func TestFeishuDeliveryBotRespectsGroupSearchScope(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Tools.Approval.Enabled = false
	for _, group := range []bool{false, true} {
		if err := cfg.Tools.SetToolChatScope("web_search", true, group); err != nil {
			t.Fatal(err)
		}
		if botToolEnabled(&cfg.Tools, "web_search") != group {
			t.Fatalf("native search ignored group permission %t", group)
		}
	}
}

func TestFeishuDeliveryBotRejectsForcedToolCalls(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Tools.Approval.Enabled = true
	cfg.Tools.Approval.Tools = []string{"web_search", "group_history"}
	for _, name := range cfg.Tools.Approval.Tools {
		if err := cfg.Tools.SetToolChatScope(name, true, true); err != nil {
			t.Fatal(err)
		}
	}
	defs := []providers.ToolDefinition{
		{Function: providers.ToolFunctionDefinition{Name: "web_search"}},
		{Function: providers.ToolFunctionDefinition{Name: "group_history"}},
		{Function: providers.ToolFunctionDefinition{Name: "message"}},
	}
	if got := filterBotToolDefs(defs, &cfg.Tools); len(got) != 0 {
		t.Fatalf("approval-required or unsafe tools exposed: %+v", got)
	}
	b := bus.NewMessageBus()
	defer b.Close()
	ts := &turnState{
		botSender: true,
		agent:     &AgentInstance{ID: "bot-agent", Tools: tools.NewToolRegistry()},
		opts: processOptions{
			NoHistory: true,
			Dispatch:  DispatchRequest{InboundContext: &bus.InboundContext{BotSender: true}},
		},
	}
	for _, name := range []string{"message", "question", "exec", "spawn", "web_fetch", "search_tools", "mcp_send", "web_search", "group_history"} {
		exec := &turnExecution{normalizedToolCalls: []providers.ToolCall{{ID: "call", Name: name}}}
		p := &Pipeline{al: &AgentLoop{bus: b, cfg: cfg}, Cfg: cfg}
		p.ExecuteTools(context.Background(), context.Background(), ts, exec, 1)
		if len(exec.messages) != 1 || !strings.Contains(exec.messages[0].Content, "not allowed") {
			t.Fatalf("forced tool %q was not denied: %+v", name, exec.messages)
		}
	}
}
