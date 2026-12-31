package toolshared

import (
	"context"
	"testing"
)

func TestMessageProgressRequestScope(t *testing.T) {
	base := context.Background()
	if MessageProgress(base) != nil {
		t.Fatal("unexpected receiver on base context")
	}
	called := false
	ctx := WithMessageProgress(base, func(_ context.Context, channel, chatID, content string) (bool, error) {
		called = channel == "feishu" && chatID == "chat" && content == "progress"
		return true, nil
	})
	receiver := MessageProgress(context.WithValue(ctx, struct{}{}, "child"))
	if receiver == nil {
		t.Fatal("receiver missing from child context")
	}
	displayed, err := receiver(ctx, "feishu", "chat", "progress")
	if err != nil || !displayed || !called || MessageProgress(base) != nil {
		t.Fatalf("displayed=%v err=%v called=%v", displayed, err, called)
	}
}
