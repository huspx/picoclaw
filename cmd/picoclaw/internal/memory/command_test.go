package memory

import (
	"strings"
	"testing"
)

func TestForgetCommandRequiresExpectedRevisionForExecute(t *testing.T) {
	cmd := newForgetCommand()
	cmd.SetArgs([]string{"entry-id", "--yes"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "expected-revision") {
		t.Fatalf("forget --yes error = %v, want expected-revision guard", err)
	}
}

func TestReplayForgetCommandDefaultsToDryRun(t *testing.T) {
	cmd := newReplayForgetCommand()
	flag := cmd.Flags().Lookup("yes")
	if flag == nil {
		t.Fatal("replay-forget missing --yes flag")
	}
	if flag.DefValue != "false" {
		t.Fatalf("replay --yes default = %q, want false", flag.DefValue)
	}
}

func TestActorBindingsAndGrantsCommandsRequireArgs(t *testing.T) {
	bindCmd := newActorBindingsBindCommand()
	bindCmd.SetArgs([]string{})
	if err := bindCmd.Execute(); err == nil || !strings.Contains(err.Error(), "--actor") {
		t.Fatalf("bind missing args error = %v", err)
	}

	grantCmd := newGrantsGrantCommand()
	grantCmd.SetArgs([]string{})
	if err := grantCmd.Execute(); err == nil || !strings.Contains(err.Error(), "--purpose") {
		t.Fatalf("grant missing args error = %v", err)
	}

	checkCmd := newGrantsCheckCommand()
	checkCmd.SetArgs([]string{})
	if err := checkCmd.Execute(); err == nil || !strings.Contains(err.Error(), "--purpose") {
		t.Fatalf("check missing args error = %v", err)
	}
}
