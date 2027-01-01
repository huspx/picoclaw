package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
)

func TestBusyQueuePersistFailureDoesNotAcknowledge(t *testing.T) {
	dir := t.TempDir()
	queuePath := filepath.Join(dir, "pending-inbound.json")
	if err := os.Mkdir(queuePath, 0o700); err != nil {
		t.Fatal(err)
	}
	q := newBusyQueue(queuePath)
	ok, err := q.push("sk_v1_test", bus.InboundMessage{Channel: "telegram", ChatID: "1", Content: "hello"})
	if ok || err == nil {
		t.Fatalf("push with unwritable target = ok=%v err=%v", ok, err)
	}
	if got := len(q.items["sk_v1_test"]); got != 0 {
		t.Fatalf("failed persistent push leaked %d memory items", got)
	}
}

func TestBusyQueueAckByIDPreservesNewMessages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pending-inbound.json")
	q := newBusyQueue(path)
	if ok, err := q.push(
		"sk_v1_test",
		bus.InboundMessage{Channel: "telegram", ChatID: "1", Content: "old"},
	); !ok ||
		err != nil {
		t.Fatalf("push old: ok=%v err=%v", ok, err)
	}
	claimed := q.claimAll()["sk_v1_test"]
	if len(claimed) != 1 || claimed[0].ID == "" {
		t.Fatalf("claimed = %+v", claimed)
	}
	// A new message arrives while the restored one is being republished.
	if ok, err := q.push(
		"sk_v1_test",
		bus.InboundMessage{Channel: "telegram", ChatID: "1", Content: "new"},
	); !ok ||
		err != nil {
		t.Fatalf("push new: ok=%v err=%v", ok, err)
	}
	if err := q.ack("sk_v1_test", claimed[0].ID); err != nil {
		t.Fatalf("ack old: %v", err)
	}
	reloaded := newBusyQueue(path).load()["sk_v1_test"]
	if len(reloaded) != 1 || reloaded[0].Content != "new" {
		t.Fatalf("reloaded = %+v", reloaded)
	}
}

func TestRestartBacklogExcludesLiveQueueAndLeavesOriginalContextUntouched(t *testing.T) {
	q := newBusyQueue()
	b := bus.NewMessageBus()
	defer b.Close()
	al := &AgentLoop{bus: b, pendingInbound: q}
	old := feishuDeliveryMessage("office", "om_old", "topic_a")
	live := feishuDeliveryMessage("office", "om_live", "topic_b")
	if ok, err := q.push("session", old); !ok || err != nil {
		t.Fatalf("queue old: %v", err)
	}
	backlog := q.claimAll()
	if ok, err := q.push("session", live); !ok || err != nil {
		t.Fatalf("queue live: %v", err)
	}
	al.restorePendingInbound(t.Context(), backlog)
	select {
	case restored := <-b.InboundChan():
		assertFeishuDeliveryTarget(t, restored.Context, old.Context)
		if restored.Context.Raw["queue_restored"] != "true" || old.Context.Raw["queue_restored"] != "" {
			t.Fatal("restore marker must only accompany the republished message")
		}
	default:
		t.Fatal("missing restart message")
	}
	select {
	case extra := <-b.InboundChan():
		t.Fatalf("restored live message %s", extra.MessageID)
	default:
	}
	if next := q.claimSession("session"); len(next) != 0 {
		t.Fatalf("live input overtook unaccepted restart item: %+v", next)
	}
	if err := q.ack("session", backlog["session"][0].ID); err != nil {
		t.Fatal(err)
	}
	remaining := q.claimSession("session")
	if len(remaining) != 1 || remaining[0].Message.MessageID != live.MessageID {
		t.Fatal("live message did not remain queued")
	}
}

func TestBusyQueueRepublishFailureKeepsEntry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pending-inbound.json")
	first := newBusyQueue(path)
	if ok, err := first.push(
		"sk_v1_test",
		bus.InboundMessage{Channel: "telegram", ChatID: "1", Content: "queued"},
	); !ok ||
		err != nil {
		t.Fatalf("push: ok=%v err=%v", ok, err)
	}
	msgBus := bus.NewMessageBus()
	msgBus.Close()
	al := &AgentLoop{bus: msgBus, pendingInbound: newBusyQueue(path)}
	al.restorePendingInbound(context.Background(), al.pendingInbound.claimAll())
	remaining := newBusyQueue(path).load()["sk_v1_test"]
	if len(remaining) != 1 || remaining[0].Content != "queued" {
		t.Fatalf("failed republish lost entry: %+v", remaining)
	}
}
