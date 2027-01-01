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
	"github.com/sipeed/picoclaw/pkg/providers"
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
	if !al.enqueuePendingInbound(key, msg) {
		t.Fatal("enqueue command")
	}
	for range defaultBusyQueueSize - 1 {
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
	al.dispatchInbound(t.Context(), first, target)
	pending := al.pendingInbound.load()[key]
	if len(pending) != defaultBusyQueueSize || pending[0].Content != "/new" ||
		pending[0].Context.Raw["queue_id"] != claims[0].ID {
		t.Fatalf("busy replay moved the head: %+v", pending)
	}
}

func TestFeishuQueueResolvesBindingInOrder(t *testing.T) {
	for _, mode := range []string{"live", "restart"} {
		t.Run(mode, func(t *testing.T) {
			al, b := newThreadTestLoop(t, mergeEnabledSettings, &configuredStreamingProvider{})
			collector := inboundCollector{loop: al, ctx: t.Context()}
			defer collector.shutdown()
			path := filepath.Join(t.TempDir(), "pending.json")
			al.pendingInbound = newBusyQueue(path)
			texts := []string{"one", "two", "/new", "three", "four"}
			inputs := make([]bus.InboundMessage, len(texts))
			for i, text := range texts {
				inputs[i] = mergeReceipt("id-"+text, time.Time{})
				inputs[i].Context.ChatType, inputs[i].Content = "direct", text
			}
			target, err := al.resolveMessageTarget(inputs[0])
			if err != nil {
				t.Fatal(err)
			}
			key := target.sessionKey
			for _, msg := range inputs {
				if !al.enqueuePendingInbound(key, msg) {
					t.Fatalf("enqueue %s", msg.Content)
				}
			}
			if mode == "restart" {
				al.pendingInbound = newBusyQueue(path)
				al.restorePendingInbound(t.Context(), al.pendingInbound.claimAll())
			} else {
				al.drainPendingInbound(key)
			}
			receive := func() bus.InboundMessage {
				t.Helper()
				select {
				case replay := <-b.InboundChan():
					return replay
				case <-time.After(5 * time.Second):
					t.Fatal("queued head stranded")
				}
				return bus.InboundMessage{}
			}
			// Another worker won the session after publication. The head
			// must remain durable and no later command may overtake it.
			owner := &turnState{turnID: "earlier", sessionKey: key}
			al.activeTurnStates.Store(key, owner)
			first := receive()
			collector.receive(first)
			if pending := newBusyQueue(path).load()[key]; len(pending) != len(inputs) ||
				pending[0].Context.Raw["queue_id"] != first.Context.Raw["queue_id"] {
				t.Fatalf("head lost or reordered on disk: %+v", pending)
			}
			al.releaseSessionTurnState(key, owner)
			al.drainPendingInbound(key)
			var switched string
			for i, want := range inputs {
				replay := receive()
				if replay.MessageID != want.MessageID ||
					(mode == "restart") != (replay.Context.Raw["queue_restored"] == "true") {
					t.Fatalf("replay %d: %+v", i, replay)
				}
				collector.receive(replay)
				select {
				case out := <-b.OutboundChan():
					assertFeishuDeliveryTarget(t, out.Context, want.Context)
					if i <= 2 && out.SessionKey != key {
						t.Fatalf("old input moved: %s", out.SessionKey)
					}
					if i == 2 && out.Content == "chat response" {
						t.Fatal("command sent to model")
					}
					if i == 3 {
						switched = out.SessionKey
					}
					if i >= 3 && (switched == "" || switched == key || out.SessionKey != switched) {
						t.Fatalf("wrong binding %q", out.SessionKey)
					}
				case <-time.After(5 * time.Second):
					t.Fatalf("missing reply %d", i)
				}
			}
			if remaining := newBusyQueue(path).load(); len(remaining) != 0 {
				t.Fatalf("unacked: %+v", remaining)
			}
		})
	}
}

func TestFeishuSteerWaitsForReservedSessionSwitch(t *testing.T) {
	al, b := newThreadTestLoop(t, mergeEnabledSettings, &configuredStreamingProvider{})
	al.cfg.Channels["office"].MessageMode = config.MessageModeSteer
	collector := inboundCollector{loop: al, ctx: t.Context()}
	defer collector.shutdown()
	switchMsg, next := mergeReceipt("switch", time.Time{}), mergeReceipt("next", time.Now())
	switchMsg.Content = "/new"
	switchMsg.Context.ChatType, next.Context.ChatType = "direct", "direct"
	before, err := al.resolveMessageTarget(switchMsg)
	if err != nil {
		t.Fatal(err)
	}
	sem := al.getWorkerSem()
	for range cap(sem) {
		sem <- struct{}{}
	}
	collector.receive(switchMsg)
	collector.receive(next)
	for range cap(sem) {
		<-sem
	}
	expectThreadReply(t, b, next)
	expectThreadReply(t, b, switchMsg)
	select {
	case replay := <-b.InboundChan():
		collector.receive(replay)
	case <-time.After(5 * time.Second):
		t.Fatal("missing post-switch input")
	}
	select {
	case out := <-b.OutboundChan():
		assertFeishuDeliveryTarget(t, out.Context, next.Context)
		if out.SessionKey == "" || out.SessionKey == before.sessionKey {
			t.Fatal("post-switch input reached the old session")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no reply in new session")
	}
}

func TestQueuedTextCannotAnswerLaterApproval(t *testing.T) {
	al, b := newThreadTestLoop(t, mergeEnabledSettings, &configuredStreamingProvider{})
	msg := mergeReceipt("yes", time.Time{})
	target, err := al.resolveMessageTarget(msg)
	if err != nil || !al.enqueuePendingInbound(target.sessionKey, msg) {
		t.Fatalf("queue input: %v", err)
	}
	approval := &pendingApproval{
		id: "later", channel: msg.Channel, chatID: msg.ChatID, senderID: msg.SenderID,
		decision: make(chan ApprovalDecision, 1),
	}
	al.pendingApprovals.put(approval)
	collector := inboundCollector{loop: al, ctx: t.Context()}
	defer collector.shutdown()
	al.drainPendingInbound(target.sessionKey)
	select {
	case replay := <-b.InboundChan():
		collector.receive(replay)
	case <-time.After(3 * time.Second):
		t.Fatal("missing queued input")
	}
	expectThreadReply(t, b, msg)
	if al.pendingApprovals.get(approval.id) == nil || al.pendingInbound.hasPending(target.sessionKey) {
		t.Fatal("replay consumed a later approval or stalled the queue")
	}
}

func TestMergedFollowUpKeepsSourceAcrossBatchAndSteering(t *testing.T) {
	al, _ := newThreadTestLoop(t, mergeEnabledSettings, &configuredStreamingProvider{})
	parent := &turnState{channel: "office", chatID: "chat", sessionKey: "session"}
	in := &bus.InboundContext{Channel: "office", ChatID: "chat", ChatType: "direct"}
	parent.opts.Dispatch.InboundContext = in
	ordinary := asyncFollowUpInboundMessage(parent, "task", "ordinary")
	in.Segments = []bus.InboundSegment{{MessageID: "one"}, {MessageID: "two"}}
	merged := asyncFollowUpInboundMessage(parent, "task", "merged result")
	user := bus.InboundMessage{Context: bus.InboundContext{ChatType: "direct"}}
	for _, text := range []string{"/batch", "user text"} {
		user.Content = text
		if handled, _ := al.handleBatchInput(&user, parent.sessionKey); !handled {
			t.Fatalf("batch rejected %s", text)
		}
	}
	if handled, _ := al.handleBatchInput(&merged, parent.sessionKey); handled {
		t.Fatal("async result entered a user batch")
	}
	user.Content = "/send"
	if handled, _ := al.handleBatchInput(&user, parent.sessionKey); handled || user.Content != "user text" {
		t.Fatalf("batch contaminated: %s", user.Content)
	}
	parent.opts.Dispatch.InboundContext = &ordinary.Context
	if err := al.enqueueSteeringMessageWithContext(parent.sessionKey, "main",
		providers.Message{Role: "user", Content: merged.Content}, &merged.Context); err != nil {
		t.Fatal(err)
	}
	if len(al.dequeueSteeringForTurn(parent, false)) != 0 {
		t.Fatal("merged callback was injected into unrestricted turn")
	}
	entries := al.steering.dequeueEntries(parent.sessionKey, false)
	if len(entries) != 1 {
		t.Fatal("missing isolated callback")
	}
	parent.opts.Dispatch.InboundContext = entries[0].route.inbound
	if !ambiguousMemoryTurnSource(parent) || shouldAutoExtractMemory(parent) {
		t.Fatal("callback lost its memory restrictions")
	}
}

type mergedQuoteChannel struct {
	fakeChannel
	store media.MediaStore
	path  string
}

func (c *mergedQuoteChannel) ResolveMergedQuote(
	_ context.Context,
	in bus.InboundContext,
	scope string,
) *bus.ReplyReference {
	ref, err := c.store.Store(c.path, media.MediaMeta{}, scope)
	if err != nil {
		return nil
	}
	return &bus.ReplyReference{MessageID: in.ReplyToMessageID, Images: []string{ref}}
}

func TestTimedOutDownloadCannotReleaseMergedQuote(t *testing.T) {
	store := media.NewFileMediaStore()
	ch := &mergedQuoteChannel{store: store, path: filepath.Join(t.TempDir(), "quoted.jpg")}
	if err := os.WriteFile(ch.path, []byte("quoted"), 0o600); err != nil {
		t.Fatal(err)
	}
	al := &AgentLoop{channelManager: &gateTestChannelManager{channels: map[string]channels.Channel{"office": ch}}}
	msg := mergeReceipt("anchor", time.Now())
	msg.Context.ReplyToMessageID = "quoted"
	msg.Context.Raw["merge_pending_quote"] = "true"
	msg.Context.Raw["merge_download_timeout"] = "true"
	msg.MediaScope = "timed-out"
	al.resolveMergedQuote(t.Context(), &msg)
	if err := store.ReleaseAll("timed-out"); err != nil {
		t.Fatal(err)
	}
	if msg.Context.ReplyReference == nil || len(msg.Context.ReplyReference.Images) != 1 {
		t.Fatal("missing quote")
	}
	ref := msg.Context.ReplyReference.Images[0]
	if _, err := store.Resolve(ref); err != nil {
		t.Fatal(err)
	}
	if err := store.ReleaseAll(msg.MediaScope); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Resolve(ref); err == nil {
		t.Fatal("quote still registered after release")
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
