package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/bottext"
	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/media"
)

func TestBusyFeishuCommandReplay(t *testing.T) {
	al, b := newThreadTestLoop(t, mergeEnabledSettings, &configuredStreamingProvider{})
	collector := inboundCollector{loop: al, ctx: t.Context()}
	defer collector.shutdown()
	msg := mergeReceipt("command", time.Time{})
	msg.Context.ChatType = "direct"
	msg.Context.Raw["queue_id"] = "restored"
	msg.Context.Raw["queue_restored"] = "true"
	target, err := al.resolveMessageTarget(msg)
	if err != nil {
		t.Fatal(err)
	}
	key := target.sessionKey
	owner := &turnState{turnID: "active", sessionKey: key}
	al.activeTurnStates.Store(key, owner)
	msg.Content = "/status"
	collector.receive(msg)
	if got := expectThreadReply(
		t,
		b,
		msg,
	); !strings.Contains(got, bottext.T(al.botLanguage(), "status.header")) ||
		!strings.Contains(got, key) {
		t.Fatalf("expected local status, got %q", got)
	}
	msg.Content = "/new"
	collector.receive(msg)
	if al.pendingSteeringCountForScope(key) != 0 {
		t.Fatal("command entered steering")
	}
	pending := al.pendingInbound.load()[key]
	if len(pending) != 1 || pending[0].Content != "/new" {
		t.Fatalf("pending: %+v", pending)
	}
	al.releaseSessionTurnState(key, owner)
	al.drainPendingInbound(key)
	select {
	case replay := <-b.InboundChan():
		collector.receive(replay)
	case <-time.After(3 * time.Second):
		t.Fatal("missing replay")
	}
	expectThreadReply(t, b, msg)
	after, err := al.resolveMessageTarget(msg)
	if err != nil || after.sessionKey == key {
		t.Fatalf("session did not switch: %v", err)
	}
}

func TestBusyFeishuCommandFullQueue(t *testing.T) {
	al, b := newThreadTestLoop(t, mergeEnabledSettings, &configuredStreamingProvider{})
	msg := mergeReceipt("command", time.Time{})
	msg.Content = "/new"
	target, err := al.resolveMessageTarget(msg)
	if err != nil {
		t.Fatal(err)
	}
	key := target.sessionKey
	al.activeTurnStates.Store(key, &turnState{turnID: "active"})
	defer al.activeTurnStates.Delete(key)
	for range defaultBusyQueueSize {
		if !al.enqueuePendingInbound(key, mergeReceipt("earlier", time.Time{})) {
			t.Fatal("fill queue")
		}
	}
	al.dispatchInbound(t.Context(), msg, target)
	expectThreadReply(t, b, msg)
	if al.pendingSteeringCountForScope(key) != 0 || len(al.pendingInbound.load()[key]) != defaultBusyQueueSize {
		t.Fatal("rejected command became a prompt or displaced an item")
	}
	claims := al.pendingInbound.claimSession(key)
	first := queuedPublishMessage(claims[0], false)
	first.Content = "/new"
	al.dispatchInbound(t.Context(), first, target)
	if err := al.pendingInbound.ack(key, claims[0].ID); err != nil {
		t.Fatal(err)
	}
	pending := al.pendingInbound.load()[key]
	if len(pending) != defaultBusyQueueSize || pending[len(pending)-1].Content != "/new" {
		t.Fatalf("replay lost before ack: %+v", pending)
	}
}

type blockingMergeFeedback struct {
	fakeChannel
	entered, release, undone chan struct{}
}

func (c *blockingMergeFeedback) ReactToMessage(ctx context.Context, _, _ string) (func(), error) {
	close(c.entered)
	select {
	case <-c.release:
		return func() { close(c.undone) }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestFeishuSteeringAcceptedBeforeSlowFeedback(t *testing.T) {
	al, _ := newThreadTestLoop(t, mergeEnabledSettings, &configuredStreamingProvider{})
	al.cfg.Channels["office"].MessageMode = config.MessageModeSteer
	ch := &blockingMergeFeedback{
		entered: make(chan struct{}),
		release: make(chan struct{}),
		undone:  make(chan struct{}),
	}
	al.channelManager = &gateTestChannelManager{channels: map[string]channels.Channel{"office": ch}}
	msg := mergeReceipt("more", time.Now())
	target, err := al.resolveMessageTarget(msg)
	if err != nil {
		t.Fatal(err)
	}
	key := target.sessionKey
	owner := &turnState{turnID: "running", sessionKey: key}
	al.activeTurnStates.Store(key, owner)
	returned := make(chan struct{})
	go func() { al.dispatchInbound(t.Context(), msg, target); close(returned) }()
	for _, signal := range []chan struct{}{ch.entered, returned} {
		select {
		case <-signal:
		case <-time.After(3 * time.Second):
			t.Fatal("feedback blocked the inbox")
		}
	}
	queued := al.dequeueSteeringMessagesForScope(key)
	if len(queued) != 1 || !strings.Contains(queued[0].Content, "more") {
		t.Fatalf("missing steering: %+v", queued)
	}
	al.releaseSessionTurnState(key, owner)
	close(ch.release)
	select {
	case <-ch.undone:
	case <-time.After(3 * time.Second):
		t.Fatal("late reaction leaked")
	}
}

func TestBusyInboundAfterLastDrainWakesIdleSession(t *testing.T) {
	al, b := newThreadTestLoop(t, mergeEnabledSettings, &configuredStreamingProvider{})
	msg := mergeReceipt("late", time.Now())
	target, err := al.resolveMessageTarget(msg)
	if err != nil {
		t.Fatal(err)
	}
	al.drainPendingInbound(target.sessionKey)
	if !al.enqueueBusyInbound(target.sessionKey, msg) {
		t.Fatal("rejected late arrival")
	}
	select {
	case replay := <-b.InboundChan():
		if replay.MessageID != msg.MessageID || replay.Context.Raw["queue_id"] == "" {
			t.Fatalf("replay: %+v", replay)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("queued input stranded on idle session")
	}
}

func TestCancelReleasesQuoteOnlyScope(t *testing.T) {
	al, b := newThreadTestLoop(t, mergeEnabledSettings, &configuredStreamingProvider{})
	al.mediaStore = media.NewFileMediaStore()
	path := filepath.Join(t.TempDir(), "quoted.jpg")
	if err := os.WriteFile(path, []byte("image"), 0o600); err != nil {
		t.Fatal(err)
	}
	msg := mergeReceipt("anchor", time.Now())
	msg.MediaScope = "quote-only"
	ref, err := al.mediaStore.Store(path, media.MediaMeta{}, msg.MediaScope)
	if err != nil {
		t.Fatal(err)
	}
	msg.Context.ReplyReference = &bus.ReplyReference{MessageID: "source", Images: []string{ref}}
	collector := inboundCollector{loop: al, ctx: t.Context()}
	defer collector.shutdown()
	collector.receive(msg)
	stop := mergeReceipt("stop", time.Time{})
	stop.Content = "/stop"
	collector.receive(stop)
	expectThreadReply(t, b, stop)
	if _, err := al.mediaStore.Resolve(ref); err == nil {
		t.Fatal("canceled quote still registered")
	}
}
