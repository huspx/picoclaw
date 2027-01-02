// PicoClaw - Ultra-lightweight personal AI agent
// Inspired by and based on nanobot: https://github.com/HKUDS/nanobot
// License: MIT
//
// Copyright (c) 2026 PicoClaw contributors

package agent

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sipeed/picoclaw/pkg/agent/interfaces"
	"github.com/sipeed/picoclaw/pkg/audio/asr"
	"github.com/sipeed/picoclaw/pkg/bottext"
	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/commands"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/constants"
	runtimeevents "github.com/sipeed/picoclaw/pkg/events"
	"github.com/sipeed/picoclaw/pkg/grouphistory"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/media"
	"github.com/sipeed/picoclaw/pkg/memstore"
	"github.com/sipeed/picoclaw/pkg/proactive"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/routing"
	"github.com/sipeed/picoclaw/pkg/session"
	"github.com/sipeed/picoclaw/pkg/state"
	"github.com/sipeed/picoclaw/pkg/usage"
	"github.com/sipeed/picoclaw/pkg/utils"
)

type AgentLoop struct {
	// Core dependencies
	bus      interfaces.MessageBus
	cfg      *config.Config
	registry *AgentRegistry
	state    *state.Manager

	// Runtime event system
	runtimeEvents      runtimeevents.Bus
	ownsRuntimeEvents  bool
	runtimeEventLogMu  sync.RWMutex
	runtimeEventLogger *runtimeEventLogger
	runtimeEventLogSub runtimeevents.Subscription
	hooks              *HookManager
	hooksBroken        atomic.Bool

	// Runtime state
	running           atomic.Bool
	contextManager    ContextManager
	fallback          *providers.FallbackChain
	channelManager    interfaces.ChannelManager
	mediaStore        media.MediaStore
	groupHistory      *grouphistory.Store
	groupAutoReply    *groupAutoReplyLimiter
	autoReplySessions sync.Map // session key -> struct{} while a candidate turn is running
	proactiveSync     *proactive.SessionSync
	turnJournal       *turnJournalStore
	transcriber       asr.Transcriber
	cmdRegistry       *commands.Registry
	mcp               mcpRuntime
	evolution         *evolutionBridge
	hookRuntime       hookRuntime
	steering          *steeringQueue
	pendingInbound    *busyQueue
	outboundOutbox    *outboundOutbox
	chatBindings      *chatBindingStore
	batchInput        *batchInputStore
	pendingApprovals  *approvalStore
	pendingQuestions  sync.Map
	pendingSkills     sync.Map
	pendingStops      sync.Map
	incognitoMu       sync.RWMutex
	incognitoSessions map[string]bool
	cleanupOnce       sync.Once
	extractionRunning atomic.Bool
	embeddingRunning  atomic.Bool
	mu                sync.RWMutex

	// workerSem limits concurrent turn processing workers.
	workerSem chan struct{}

	// activeTurnStates tracks active turns per session to prevent duplicates.
	activeTurnStates sync.Map
	subTurnCounter   atomic.Int64

	turnSeq atomic.Uint64

	// activeReqMu/activeReqCond/activeReqCount replace sync.WaitGroup to
	// avoid the "WaitGroup is reused before previous Wait has returned" panic
	// that occurs when Add(1) races with a goroutine-launched Wait().
	activeReqMu    sync.Mutex
	activeReqCond  *sync.Cond
	activeReqCount int

	// Tracked background work (turn workers, turn-spawned async tasks and
	// long-running loops) so shutdown can drain writers before closing stores.
	workerInitOnce  sync.Once
	workerMu        sync.Mutex
	workerCond      *sync.Cond
	workerCount     int
	loopWorkerCount int
	workerStopping  bool
	workerClosed    bool
	lifecycleCtx    context.Context
	lifecycleCancel context.CancelFunc
	runCancelMu     sync.Mutex
	runCtx          context.Context
	runCancel       context.CancelFunc
	mergeFlush      chan chan struct{}
	mergeDone       chan struct{}
	shutdownOnce    sync.Once

	reloadFunc func() error

	providerFactory func(*config.ModelConfig) (providers.LLMProvider, string, error)

	usageLedger *usage.Ledger
}

// processOptions configures how a message is processed
type processOptions struct {
	delivery                *turnDelivery   // Caller owns the final outbound when set.
	Dispatch                DispatchRequest // Normalized routed request boundary for this turn
	SessionKey              string          // Session identifier for history/context
	BaseSessionKey          string          // Deterministic route key before per-chat overrides
	SessionAliases          []string        // Compatibility aliases for the session key
	Channel                 string          // Target channel for tool execution
	ChatID                  string          // Target chat ID for tool execution
	MessageID               string          // Current inbound platform message ID
	ReplyToMessageID        string          // Current inbound reply target message ID
	SenderID                string          // Current sender ID for dynamic context
	SenderDisplayName       string          // Current sender display name for dynamic context
	UserMessage             string          // User message content (may include prefix)
	ForcedSkills            []string        // Skills explicitly requested for this message
	TurnProfile             config.EffectiveTurnProfile
	SystemPromptOverride    string                 // Override the default system prompt (Used by SubTurns)
	Media                   []string               // media:// refs from inbound message
	InitialSteeringMessages []providers.Message    // Steering messages from refactor/agent
	DefaultResponse         string                 // Response when LLM returns empty
	EnableSummary           bool                   // Whether to trigger summarization
	SendResponse            bool                   // Whether to send response via bus
	AllowInterimPicoPublish bool                   // Whether pico tool-call interim text can be published when SendResponse is false
	SuppressToolFeedback    bool                   // Whether to suppress inline tool feedback messages
	NoHistory               bool                   // If true, don't load session history (for heartbeat)
	SkipInitialSteeringPoll bool                   // If true, skip the steering poll at loop start (used by Continue)
	DomainID                string                 // Resolved memory domain for this request (owner routes)
	ActorID                 string                 // Host-resolved canonical actor ID for this request
	OwnerPrincipalID        string                 // Host-resolved owner principal from memory_actor_bindings
	InboundContext          *bus.InboundContext    // Normalized inbound facts for events/hooks
	RouteResult             *routing.ResolvedRoute // Route decision snapshot for events/hooks
	SessionScope            *session.SessionScope  // Session scope snapshot for events/hooks
}

const (
	defaultResponse            = "The model returned an empty response. This may indicate a provider error or token limit."
	toolLimitResponse          = "I've reached `max_tool_iterations` without a final response. Increase `max_tool_iterations` in config.json if this task needs more tool steps."
	handledToolResponseSummary = "Requested output delivered via tool attachment."
	sessionKeyAgentPrefix      = "agent:"
	pendingTurnPrefix          = "pending-"
	providerReloadGracePeriod  = 30 * time.Second
	metadataKeyMessageKind     = "message_kind"
	metadataKeyToolCalls       = "tool_calls"
	metadataKeyOutboundKind    = "outbound_kind"
	messageKindThought         = "thought"
	messageKindToolFeedback    = "tool_feedback"
	messageKindApproval        = "approval"
	messageKindToolCalls       = "tool_calls"
	outboundKindFinal          = "final"
	metadataKeyAccountID       = "account_id"
	metadataKeyGuildID         = "guild_id"
	metadataKeyTeamID          = "team_id"
	metadataKeyReplyToMessage  = "reply_to_message_id"
	metadataKeyParentPeerKind  = "parent_peer_kind"
	metadataKeyParentPeerID    = "parent_peer_id"
	metadataKeyGroupAutoReply  = "group_auto_reply"
)

func releaseBotRequest(in *bus.InboundContext) {
	if in.BotDone != nil {
		in.BotDone()
	}
}

// registerSharedTools registers tools that are shared across all agents (web, message, spawn).

func (al *AgentLoop) Run(ctx context.Context) error {
	al.ensureWorkerTracker()
	al.workerMu.Lock()
	al.workerStopping = false
	al.workerMu.Unlock()
	al.running.Store(true)
	runCtx, runCancel := context.WithCancel(ctx)
	al.setRunContext(runCtx, runCancel)
	defer func() {
		al.running.Store(false)
		al.stopTrackingNewWorkers()
		al.drainWorkersOnRunExit()
		runCancel()
		al.clearRunCancel()
	}()

	if err := al.ensureHooksInitialized(runCtx); err != nil {
		return err
	}
	if err := al.ensureMCPInitialized(runCtx); err != nil {
		return err
	}
	al.runRecoveryPreflight(runCtx)
	al.cleanupOnce.Do(func() {
		al.goTracked(trackedLoopWorker, func() { al.runForgetCleanup(runCtx) })
	})
	// Freeze the restart backlog before accepting new messages. Publishing
	// stays asynchronous because a large backlog can fill the inbound bus.
	if al.pendingInbound != nil {
		backlog := al.pendingInbound.claimAll()
		if len(backlog) > 0 && !al.goTracked(trackedLoopWorker, func() { al.restorePendingInbound(runCtx, backlog) }) {
			for _, items := range backlog {
				for _, item := range items {
					al.pendingInbound.releaseClaim(item.ID)
				}
			}
		}
	}
	al.goTracked(trackedLoopWorker, func() { al.runOutboundOutboxReplayer(runCtx) })

	idleTicker := time.NewTicker(100 * time.Millisecond)
	defer idleTicker.Stop()
	collector := inboundCollector{loop: al, ctx: runCtx}
	flush, done := make(chan chan struct{}), make(chan struct{})
	al.runCancelMu.Lock()
	al.mergeFlush, al.mergeDone = flush, done
	al.runCancelMu.Unlock()
	defer close(done)
	defer collector.shutdown()

	for {
		select {
		case <-runCtx.Done():
			return nil
		case <-idleTicker.C:
			if !al.running.Load() {
				return nil
			}
		case ack := <-flush:
			collector.drainReady()
			collector.flushAll(al.isWorkerStopping())
			close(ack)
		case <-collector.tick:
			// A control already waiting in the inbox wins a timer tie. Limit
			// the lookahead so a busy inbox cannot starve expired windows.
			select {
			case msg, ok := <-al.bus.InboundChan():
				if !ok {
					return nil
				}
				collector.receive(msg)
			default:
			}
			collector.expire(time.Now())
		case msg, ok := <-al.bus.InboundChan():
			if !ok {
				return nil
			}
			collector.receive(msg)
		}
	}
}

func (c *inboundCollector) receive(msg bus.InboundMessage) {
	al, runCtx := c.loop, c.ctx
	if msg.Context.BotSender {
		fields := strings.Fields(msg.Content)
		_, approval := approvalTextDecision(msg.Content)
		if msg.Context.ChatType != "group" || len(fields) == 0 || commands.HasCommandPrefix(msg.Content) ||
			approval || strings.EqualFold(fields[0], "approval") {
			releaseBotRequest(&msg.Context)
			return
		}
		target, err := al.resolveMessageTarget(msg)
		if err != nil || c.windows[target.sessionKey] != nil || al.awaitingAnswer(target.sessionKey, &msg.Context) ||
			al.collectingManual(target.sessionKey) {
			releaseBotRequest(&msg.Context)
			return
		}
		al.dispatchInbound(runCtx, msg, target)
		return
	}
	if len(msg.Context.Segments) > 1 && !validInboundSegmentMedia(msg) {
		logger.ErrorCF(
			"agent",
			"Invalid queued inbound media ranges",
			map[string]any{"channel": msg.Channel, "message_id": msg.MessageID},
		)
		return
	}
	// Auto-reply candidates are evaluated asynchronously off the inbound
	// loop and never reserve the session or a worker slot. A triggered
	// candidate is republished as a normal inbound message so it goes
	// through the regular routing and queue rules.
	if msg.Context.AutoReplyCandidate {
		al.goTracked(trackedAuxWorker, func() {
			al.dispatchGroupAutoReplyCandidate(runCtx, msg)
		})
		return
	}

	// Replays already passed approval handling on receipt. A queued "yes"
	// must not answer a newer prompt or leave the head permanently claimed.
	replaying := al.pendingInbound.claimedSession(msg.Context.Raw["queue_id"]) != ""
	if !replaying && !msg.Context.Collected && len(msg.Context.Segments) == 0 &&
		(al.tryHandleApprovalCommand(msg) || al.tryHandleApprovalText(msg)) {
		return
	}

	if msg.Channel == "system" {
		al.processMessageSync(runCtx, msg)
		return
	}
	target, routeErr := al.resolveMessageTarget(msg)
	if routeErr != nil {
		al.maybePublishError(runCtx, &msg, msg.SessionKey, routeErr)
		return
	}
	// A durable head already passed collection and manual input handling.
	// It must be acknowledged by a worker even if the binding changed.
	if replaying {
		al.dispatchInbound(runCtx, msg, target)
		return
	}
	c.accept(msg, target, time.Now())
}

func (al *AgentLoop) dispatchInbound(runCtx context.Context, msg bus.InboundMessage, target *messageTarget) {
	sessionKey, agentID := target.sessionKey, target.agent.ID
	if msg.Context.BotSender && (al.pendingInbound.hasPending(sessionKey) ||
		al.pendingSteeringCountForScope(sessionKey) > 0 || al.pendingSteeringCountForScope(manualSteeringScope) > 0) {
		releaseBotRequest(&msg.Context)
		return
	}
	queueID := msg.Context.Raw["queue_id"]
	source := al.pendingInbound.claimedSession(queueID)
	// During the handoff between workers the session may briefly be idle.
	// A fresh input must not get ahead of an already queued command.
	feishu := channelTypeForTurn(al.GetConfig(), msg.Channel) == config.ChannelFeishu
	command := !msg.Context.Collected && len(msg.Context.Segments) == 0 && commands.HasCommandPrefix(msg.Content)
	if source == "" && feishu && al.pendingInbound.hasPending(sessionKey) &&
		msg.Context.Raw[metadataKeyGroupAutoReply] != "true" {
		if command {
			if cmd, _ := commands.CommandName(msg.Content); cmd != "stop" {
				al.dispatchBusyCommand(runCtx, msg, target)
				return
			}
		} else {
			al.queueBusyInput(runCtx, msg, sessionKey)
			return
		}
	}

	// Atomically claim the session key with a unique placeholder sentinel
	// to prevent a TOCTOU race where multiple messages for the same session
	// pass the Load check before either registers.
	// The placeholder ensures GetActiveTurnBySession() never returns nil
	// during turn setup. Each placeholder has a unique turnID to prevent
	// cross-worker cleanup issues.
	placeholder := &turnState{
		turnID:         makePendingTurnID(sessionKey, al.turnSeq.Add(1)),
		phase:          TurnPhaseSetup,
		pendingCommand: feishu && command,
		botSender:      msg.Context.BotSender,
	}
	if current, loaded := al.activeTurnStates.LoadOrStore(sessionKey, placeholder); loaded {
		if msg.Context.BotSender {
			releaseBotRequest(&msg.Context)
			return
		}
		if source != "" {
			al.pendingInbound.deferClaim(queueID, sessionKey)
			al.wakePendingInbound(sessionKey)
			return
		}
		if msg.Context.Raw != nil && msg.Context.Raw[metadataKeyGroupAutoReply] == "true" {
			al.groupAutoReply.RecordPassiveMessage(groupAutoReplyKey(msg.Channel, msg.ChatID))
			return
		}
		if !msg.Context.Collected && len(msg.Context.Segments) == 0 &&
			al.tryHandleStopCommand(runCtx, msg, sessionKey) {
			return
		}

		if feishu && command {
			al.dispatchBusyCommand(runCtx, msg, target)
			return
		}
		if current.(*turnState).botSender {
			al.queueBusyInput(runCtx, msg, sessionKey)
			return
		}

		// A reserved local command can change the binding before the worker
		// starts. Replay subsequent inputs with a freshly resolved target.
		if feishu && current.(*turnState).pendingCommand {
			al.queueBusyInput(runCtx, msg, sessionKey)
			return
		}

		// Queue mode keeps the message intact and runs it as a new
		// turn after the active one; steering remains the default.
		if al.busyMessageMode(msg.Channel) == config.MessageModeQueue &&
			(msg.Context.Collected || len(msg.Context.Segments) > 0 || isBusyQueueEligible(msg.Content)) {
			if al.queueBusyInput(runCtx, msg, sessionKey) {
				return
			}
			logger.WarnCF("agent", "Busy queue full; falling back to steering", map[string]any{
				"channel":     msg.Channel,
				"chat_id":     msg.ChatID,
				"session_key": sessionKey,
			})
		}

		msg = al.prepareInboundMessageForAgent(runCtx, msg)
		// Another turn is already active (or reserved) for this session — enqueue
		var steeringInbound *bus.InboundContext
		if feishu {
			steeringInbound = &msg.Context
		}
		if err := al.enqueueSteeringMessageWithContext(sessionKey, agentID, providers.Message{
			Role:    "user",
			Content: msg.Content,
			Media:   append([]string(nil), msg.Media...),
		}, steeringInbound); err != nil {
			logger.WarnCF("agent", "Failed to enqueue steering message",
				map[string]any{
					"error":       err.Error(),
					"channel":     msg.Channel,
					"chat_id":     msg.ChatID,
					"session_key": sessionKey,
				})
			return
		}
		al.wakeIdleSteering(runCtx, msg, target)
		al.feedbackForSteering(runCtx, msg, sessionKey)
		return
	}

	// Session claimed — spawn a worker goroutine that acquires a semaphore
	// slot. The goroutine is spawned immediately so the main loop keeps
	// draining the inbound channel. The goroutine blocks on the semaphore.
	// Capture the semaphore channel so acquire and release always pair on
	// the same channel even if ReloadProviderAndConfig rebuilds workerSem.
	sem := al.getWorkerSem()
	started := al.goTracked(trackedTurnWorker, func() {
		m := msg
		ph := placeholder
		workerSem := sem
		cleanup := func() {
			al.releaseSessionTurnState(sessionKey, ph)
			al.wakeIdleSteering(runCtx, m, target)
			if !al.isWorkerStopping() {
				if _, active := al.activeTurnStates.Load(sessionKey); !active {
					al.drainPendingInbound(sessionKey)
				}
				if source != "" && source != sessionKey {
					al.drainPendingInbound(source)
				}
			}
		}
		// Bot turns never wait behind another worker.
		if m.Context.BotSender {
			defer releaseBotRequest(&m.Context)
			defer cleanup()
			select {
			case workerSem <- struct{}{}:
				if runCtx.Err() != nil || al.isWorkerStopping() || m.Context.BotAllowed == nil ||
					!m.Context.BotAllowed() {
					<-workerSem
					return
				}
			default:
				return
			}
		} else {
			// Acquire semaphore slot (blocks if at capacity)
			select {
			case workerSem <- struct{}{}:
				// Got slot, start worker. If shutdown already began while
				// this worker was queued on the semaphore, leave pending
				// messages durable and skip starting a new turn.
				if al.isWorkerStopping() {
					<-workerSem
					al.persistUnstartedMerge(sessionKey, m)
					al.releaseSessionTurnState(sessionKey, ph)
					return
				}
			case <-runCtx.Done():
				// Context canceled while waiting for a slot — clean up the
				// placeholder to prevent session-level deadlock.
				al.persistUnstartedMerge(sessionKey, m)
				al.releaseSessionTurnState(sessionKey, ph)
				return
			}

			defer cleanup()
		}

		defer func() {
			if r := recover(); r != nil {
				logger.RecoverPanicNoExit(r)
				logger.ErrorCF("agent", "Worker goroutine panicked",
					map[string]any{
						"session_key": sessionKey,
						"channel":     m.Channel,
						"chat_id":     m.ChatID,
						"panic":       fmt.Sprintf("%v", r),
					})
			}
		}()
		defer func() { <-workerSem }() // Release slot

		if source != "" {
			if err := al.pendingInbound.ack(source, queueID); err != nil {
				// Keep the claim reserved until restart rather than executing
				// without durable acknowledgement or looping on a failed disk.
				logger.ErrorCF(
					"agent",
					"Failed to acknowledge queued input",
					map[string]any{"queue_id": queueID, "error": err.Error()},
				)
				al.publishInboundResponse(runCtx, &m, sessionKey, bottext.T(al.botLanguage(), "unavailable"))
				return
			}
		}

		if ct := strings.ToLower(strings.TrimSpace(m.Context.ChatType)); ct == "group" || ct == "channel" {
			if m.Context.Raw == nil || m.Context.Raw[metadataKeyGroupAutoReply] != "true" {
				al.groupAutoReply.RecordExplicitReply(groupAutoReplyKey(m.Channel, m.ChatID))
			}
		}

		if al.channelManager != nil {
			defer al.channelManager.InvokeTypingStop(m.Channel, m.ChatID)
		}

		if m.Context.BotSender {
			// Keep a stop on this reservation local even if it arrives before
			// runTurn registers the model call. Never notify on restart.
			botCtx, cancel := context.WithCancel(runCtx)
			defer cancel()
			ph.setTurnCancel(cancel)
			if ph.hardAbortRequested() {
				return
			}
			delivery := newTurnDelivery(m)
			response, err := al.processRoutedMessage(botCtx, m, target, &delivery)
			if err != nil {
				logger.WarnCF(
					"agent",
					"Bot request failed",
					map[string]any{"channel": m.Channel, "message_id": m.MessageID},
				)
			} else if botCtx.Err() == nil {
				al.finishTurnReply(runCtx, delivery, response)
			}
			return
		}

		al.markTurnStart(m, sessionKey)
		defer al.markTurnEnd(sessionKey)

		if al.takePendingStop(sessionKey) {
			al.releaseSessionTurnState(sessionKey, ph)
			al.drainQueuedSteeringContinuations(runCtx, target, m, nil, "")
			return
		}
		al.startMergeFeedback(runCtx, m)
		al.runTurnWithSteering(runCtx, m, target)
	})
	if !started {
		if msg.Context.BotSender {
			releaseBotRequest(&msg.Context)
		} else {
			al.persistUnstartedMerge(sessionKey, msg)
		}
		al.releaseSessionTurnState(sessionKey, placeholder)
	}
}

// processMessageSync processes a message synchronously (for non-routable/system messages).

// runTurnWithSteering runs a complete turn for a message and drains its steering queue.

// maybePublishError publishes an error response unless the error is context.Canceled.
// Returns true if processing should continue (non-cancellation error or no error),
// false if context was canceled and the caller should return.

// publishResponseOrError publishes the response, or an error message if processing failed.

func (al *AgentLoop) Stop() {
	al.running.Store(false)
	al.stopTrackingNewWorkers()
}

// Close stops new tracked work, gives in-flight turns a bounded drain window,
// and only then releases resources shared with those workers.
func (al *AgentLoop) Close() {
	al.ensureWorkerTracker()
	al.shutdownOnce.Do(func() {
		al.running.Store(false)
		al.stopTrackingNewWorkers()
		al.cancelRun()
		al.cancelLifecycle()
		al.sealTrackedWorkers()
		drainCtx, cancel := context.WithTimeout(context.Background(), agentCloseDrainTimeout)
		al.waitForInboundDrain(drainCtx)
		if !al.waitForTrackedWorkers(drainCtx, false) {
			logger.WarnCF(
				"agent",
				"Close continuing with tracked workers still active after grace period",
				map[string]any{
					"grace_period": agentCloseDrainTimeout.String(),
				},
			)
		}
		cancel()
		al.closeResources()
	})
}

func (al *AgentLoop) closeResources() {
	mcpManager := al.mcp.takeManager()

	if mcpManager != nil {
		if err := mcpManager.Close(); err != nil {
			logger.ErrorCF("agent", "Failed to close MCP manager",
				map[string]any{
					"error": err.Error(),
				})
		}
	}
	evolution := al.currentEvolutionBridge()
	if evolution != nil {
		if err := evolution.Close(); err != nil {
			logger.ErrorCF("agent", "Failed to close evolution bridge",
				map[string]any{
					"error": err.Error(),
				})
		}
	}

	al.GetRegistry().Close()
	if al.hooks != nil {
		al.hooks.Close()
	}
	al.closeRuntimeEventLogger()
	if ledger := al.UsageLedger(); ledger != nil {
		if err := ledger.Close(); err != nil {
			logger.ErrorCF("agent", "Failed to close token usage ledger",
				map[string]any{
					"error": err.Error(),
				})
		}
	}
	if al.runtimeEvents != nil && al.ownsRuntimeEvents {
		if err := al.runtimeEvents.Close(); err != nil {
			logger.ErrorCF("agent", "Failed to close runtime event bus",
				map[string]any{
					"error": err.Error(),
				})
		}
	}
}

// MountHook registers an in-process hook on the agent loop.

// UnmountHook removes a previously registered in-process hook.

type turnEventScope struct {
	agentID    string
	sessionKey string
	turnID     string
	context    *TurnContext
}

// ReloadProviderAndConfig atomically swaps the provider and config with proper synchronization.
// It uses a context to allow timeout control from the caller.
// Returns an error if the reload fails or context is canceled.
func (al *AgentLoop) ReloadProviderAndConfig(
	ctx context.Context,
	provider providers.LLMProvider,
	cfg *config.Config,
) error {
	// Validate inputs
	if provider == nil {
		return fmt.Errorf("provider cannot be nil")
	}
	if cfg == nil {
		return fmt.Errorf("config cannot be nil")
	}

	var registry *AgentRegistry
	func() {
		defer func() {
			if r := recover(); r != nil {
				logger.RecoverPanicNoExit(r)
				logger.ErrorCF("agent", "Panic during registry creation",
					map[string]any{"panic": r})
				registry = nil
			}
		}()
		registry = NewAgentRegistry(cfg, provider)
	}()
	if registry == nil {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("context canceled during registry creation: %w", err)
		}
		return fmt.Errorf("registry creation failed")
	}

	// Check context again before proceeding
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("context canceled after registry creation: %w", err)
	}

	// Ensure shared tools are re-registered on the new registry
	registerSharedTools(al, cfg, al.bus, registry, provider)

	newEvolution, evolutionErr := newEvolutionBridge(registry, cfg, provider)
	if evolutionErr != nil {
		logger.WarnCF("agent", "Failed to reinitialize evolution bridge during reload",
			map[string]any{"error": evolutionErr.Error()})
	}
	if newEvolution != nil {
		newEvolution.isIncognito = al.isIncognitoSession
		newEvolution.setCurrentCheck(al.isCurrentEvolutionBridge)
		newEvolution.setUsageRecorder(func(providerName, model string, usageInfo *providers.UsageInfo) {
			al.recordUsageInfo(providerName, model, "", "", "", "evolution", usageInfo)
		})
		if err := newEvolution.subscribeRuntimeEvents(al.runtimeEvents.Channel()); err != nil {
			logger.WarnCF("agent", "Failed to subscribe reloaded evolution bridge to runtime events",
				map[string]any{"error": err.Error()})
		}
	}

	// Atomically swap the config, registry, fallback and worker semaphore under write lock.
	// Readers always see a consistent generation without blocking on close/drain.
	workerPoolSize := cfg.Agents.Defaults.MaxParallelTurns
	if workerPoolSize <= 0 {
		workerPoolSize = 1
	}
	newWorkerSem := make(chan struct{}, workerPoolSize)

	al.mu.Lock()
	oldRegistry := al.registry
	oldEvolution := al.evolution

	// Store new values
	al.cfg = cfg
	al.registry = registry
	al.evolution = newEvolution
	al.workerSem = newWorkerSem

	// Also update fallback chain with new config; rebuild rate limiter registry.
	newRL := providers.NewRateLimiterRegistry()
	for _, agentID := range registry.ListAgentIDs() {
		if agent, ok := registry.GetAgent(agentID); ok {
			newRL.RegisterCandidates(agent.Candidates)
			newRL.RegisterCandidates(agent.LightCandidates)
			if len(agent.ImageCandidates) > 0 {
				newRL.RegisterCandidates(agent.ImageCandidates)
			}
		}
	}
	cooldown := al.fallback.Cooldown()
	if cooldown == nil {
		cooldown = providers.NewCooldownTracker()
	}
	al.fallback = providers.NewFallbackChain(cooldown, newRL)

	al.mu.Unlock()

	newContextManager := al.resolveContextManagerForConfig(cfg)
	al.mu.Lock()
	al.contextManager = newContextManager
	al.mu.Unlock()
	al.refreshRuntimeEventLogger(cfg)

	oldMCPManager := al.mcp.reset()
	al.hookRuntime.reset(al)
	configureHookManagerFromConfig(al.hooks, cfg)
	if err := al.ensureHooksInitialized(ctx); err != nil {
		al.hooksBroken.Store(true)
		logger.ErrorCF("agent", "Configured hooks failed to reinitialize after reload; tools are fail-closed",
			map[string]any{"error": err.Error()})
	} else {
		al.hooksBroken.Store(false)
	}
	if oldMCPManager != nil {
		if err := oldMCPManager.Close(); err != nil {
			logger.WarnCF("agent", "Failed to close previous MCP manager during reload",
				map[string]any{"error": err.Error()})
		}
	}
	if oldEvolution != nil {
		if err := oldEvolution.Close(); err != nil {
			logger.WarnCF("agent", "Failed to close previous evolution bridge during reload",
				map[string]any{"error": err.Error()})
		}
	}
	if err := al.ensureMCPInitialized(ctx); err != nil {
		logger.WarnCF("agent", "MCP failed to reinitialize after reload",
			map[string]any{"error": err.Error()})
	}

	// Drain in-flight requests after releasing the lock before closing the old
	// registry and its providers/session stores.
	if oldRegistry != nil {
		waitCtx := ctx
		if waitCtx == nil {
			waitCtx = context.Background()
		}
		if !al.waitForActiveRequests(waitCtx, providerReloadGracePeriod) {
			fields := map[string]any{"grace_period": providerReloadGracePeriod.String()}
			if err := waitCtx.Err(); err != nil {
				fields["error"] = err.Error()
				logger.WarnCF("agent", "Provider reload interrupted while waiting for in-flight requests", fields)
			} else {
				logger.WarnCF(
					"agent",
					"Provider reload grace period expired with in-flight requests still running",
					fields,
				)
			}
		}
		oldRegistry.Close()
	}

	logger.InfoCF("agent", "Provider and config reloaded successfully",
		map[string]any{
			"model": cfg.Agents.Defaults.GetModelName(),
		})

	return nil
}

func (al *AgentLoop) getWorkerSem() chan struct{} {
	al.mu.RLock()
	defer al.mu.RUnlock()
	return al.workerSem
}

func (al *AgentLoop) getContextManager() ContextManager {
	al.mu.RLock()
	defer al.mu.RUnlock()
	return al.contextManager
}

// GetRegistry returns the current registry (thread-safe)

// GetConfig returns the current config (thread-safe)

// SetMediaStore injects a MediaStore for media lifecycle management.

// SetTranscriber injects a voice transcriber for agent-level audio transcription.

// SetReloadFunc sets the callback function for triggering config reload.

var audioAnnotationRe = regexp.MustCompile(`\[(voice|audio)(?::[^\]]*)?\]`)

// transcribeAudioInMessage resolves audio media refs, transcribes them, and
// replaces audio annotations in msg.Content with the transcribed text.
// Returns the (possibly modified) message and true if audio was transcribed.

// sendTranscriptionFeedback sends feedback to the user with the result of
// audio transcription if the option is enabled. It uses Manager.SendMessage
// which executes synchronously (rate limiting, splitting, retry) so that
// ordering with the subsequent placeholder is guaranteed.

// inferMediaType determines the media type ("image", "audio", "video", "file")
// from a filename and MIME content type.

// RecordLastChannel records the last active channel for this workspace.
// This uses the atomic state save mechanism to prevent data loss on crash.

// RecordLastChatID records the last active chat ID for this workspace.
// This uses the atomic state save mechanism to prevent data loss on crash.

// ProcessHeartbeat processes a heartbeat request without session history.
// Each heartbeat is independent and doesn't accumulate context.

// runAgentLoop remains the top-level shell that starts a turn and publishes
// any post-turn work. runTurn owns the full turn lifecycle.
func (al *AgentLoop) runAgentLoop(
	ctx context.Context,
	agent *AgentInstance,
	opts processOptions,
) (string, error) {
	opts = normalizeProcessOptions(opts)
	var err error
	opts, err = resolveTurnProfileOptions(al.GetConfig(), opts)
	if err != nil {
		return "", err
	}
	// Host-owned memory domain routing & actor binding: the model cannot choose either.
	botSender := opts.Dispatch.InboundContext != nil && opts.Dispatch.InboundContext.BotSender
	var turnMemStore *memstore.Store
	if cfg := al.GetConfig(); !botSender && cfg != nil && cfg.Memory.Enabled && agent != nil && agent.Workspace != "" {
		if st, openErr := memstore.OpenForWorkspace(agent.Workspace, memstoreConfigFrom(cfg.Memory)); openErr == nil {
			turnMemStore = st
		}
	}
	if botSender {
		opts.DomainID = resolveDomainRoute(
			al.GetConfig().Memory.DomainRoutes,
			opts.Dispatch.Channel(),
			opts.Dispatch.ChatID(),
		)
	} else {
		opts.DomainID, opts.ActorID, opts.OwnerPrincipalID = resolveTurnMemoryIdentity(
			ctx,
			al.GetConfig(),
			turnMemStore,
			opts.Dispatch.Channel(),
			opts.Dispatch.ChatID(),
			opts.Dispatch.SenderID(),
		)
	}

	// Capture the previous inbound time before RecordLastChannel refreshes the
	// state timestamp, then let the opt-in companion state follow this turn.
	isIncognito := al.isIncognitoSession(opts.Dispatch.SessionKey)
	if isIncognito {
		opts.NoHistory = true
	}

	previousSeen := al.LastSeenAt()
	if !isIncognito && !botSender {
		al.recordCompanionInbound(opts, previousSeen)
	}

	// Record last channel for heartbeat notifications (skip internal channels,
	// cli, synthetic heartbeat turns, and incognito sessions).
	isHeartbeatTurn := strings.EqualFold(strings.TrimSpace(opts.Dispatch.SessionKey), "heartbeat")
	if !isIncognito &&
		!botSender &&
		!isHeartbeatTurn &&
		opts.Dispatch.Channel() != "" &&
		opts.Dispatch.ChatID() != "" &&
		!constants.IsInternalChannel(opts.Dispatch.Channel()) {
		channelKey := fmt.Sprintf("%s:%s", opts.Dispatch.Channel(), opts.Dispatch.ChatID())
		if recordErr := al.RecordLastChannel(channelKey); recordErr != nil {
			logger.WarnCF(
				"agent",
				"Failed to record last channel",
				map[string]any{"error": recordErr.Error()},
			)
		}
		// Chat type lets proactive delivery skip group/public chats.
		if opts.Dispatch.InboundContext != nil {
			if chatType := strings.TrimSpace(opts.Dispatch.InboundContext.ChatType); chatType != "" {
				if recordErr := al.RecordLastChatType(chatType); recordErr != nil {
					logger.WarnCF(
						"agent",
						"Failed to record last chat type",
						map[string]any{"error": recordErr.Error()},
					)
				}
			}
		}
	}

	if !isIncognito && !botSender {
		ensureSessionMetadata(
			agent.Sessions,
			opts.Dispatch.SessionKey,
			opts.Dispatch.SessionScope,
			opts.Dispatch.SessionAliases,
		)
	}

	turnScope := al.newTurnEventScope(
		agent.ID,
		opts.Dispatch.SessionKey,
		newTurnContext(opts.Dispatch.InboundContext, opts.Dispatch.RouteResult, opts.Dispatch.SessionScope),
	)
	ts := newTurnState(agent, opts, turnScope)
	initTurnTokenBudget(ts, al.GetConfig())
	pipeline := NewPipeline(al)
	result, err := al.runTurn(ctx, ts, pipeline)
	if err != nil {
		return "", err
	}
	if result.status == TurnEndStatusAborted {
		return "", nil
	}

	for _, followUp := range result.followUps {
		if pubErr := al.bus.PublishInbound(ctx, followUp); pubErr != nil {
			logger.WarnCF("agent", "Failed to publish follow-up after turn",
				map[string]any{
					"turn_id": ts.turnID,
					"error":   pubErr.Error(),
				})
		}
	}

	if result.finalContent != "" && (opts.SendResponse || opts.delivery != nil) {
		delivery := turnDelivery{handled: ts.finalDelivered}
		if !delivery.handled {
			delivery.msg = outboundMessageForTurnWithOptions(ts, "", outboundTurnMessageOptions{
				modelName: result.modelName,
			})
			delivery.msg.ContextUsage = result.contextUsage
		} else {
			delivery.msg.SessionKey = ts.sessionKey
		}
		if opts.delivery != nil {
			*opts.delivery = delivery
		} else {
			al.publishTurnReply(ctx, delivery, result.finalContent)
		}
	}

	if !botSender && result.finalContent != "" {
		responsePreview := utils.Truncate(result.finalContent, 120)
		logger.InfoCF("agent", fmt.Sprintf("Response: %s", responsePreview),
			map[string]any{
				"agent_id":     agent.ID,
				"session_key":  opts.Dispatch.SessionKey,
				"iterations":   ts.currentIteration(),
				"final_length": len(result.finalContent),
			})
	}

	return result.finalContent, nil
}

// selectCandidates returns the model candidates and resolved model name to use
// for a conversation turn. When model routing is configured and the incoming
// message scores below the complexity threshold, it returns the light model
// candidates instead of the primary ones.
//
// The returned (candidates, model) pair is used for all LLM calls within one
// turn — tool follow-up iterations use the same tier as the initial call so
// that a multi-step tool chain doesn't switch models mid-way.

// resolveContextManager selects the ContextManager implementation based on config.

// GetStartupInfo returns information about loaded tools and skills for logging.

// formatMessagesForLog formats messages for logging

// formatToolsForLog formats tool definitions for logging

// summarizeSession summarizes the conversation history for a session.
// findNearestUserMessage finds the nearest user message to the given index.
// It searches backward first, then forward if no user message is found.
// retryLLMCall calls the LLM with retry logic.
// summarizeBatch summarizes a batch of messages.
// estimateTokens estimates the number of tokens in a message list.
// Counts Content, ToolCalls arguments, and ToolCallID metadata so that
// tool-heavy conversations are not systematically undercounted.

// askSideQuestion handles /btw commands by creating an isolated provider instance
// that doesn't share state with the main conversation provider.

// shallowCloneLLMOptions creates a shallow copy of LLM options map.
// Note: This is a shallow copy - nested maps/slices are shared.

// hasMediaRefs checks if any message has media references.

// isolatedSideQuestionProvider creates a separate provider instance for /btw commands
// to avoid sharing state with the main conversation provider.

// sideQuestionModelConfig resolves the model config for side questions.

// sideQuestionModelName determines which model name to use for side questions.

// modelNameFromIdentityKey extracts the model name from an identity key.

// closeProviderIfStateful closes a provider if it implements StatefulProvider.

// makePendingTurnID generates a unique turn ID for placeholder turns.
// Format: "pending-{sessionKey}-{sequence}"

// isNativeSearchProvider reports whether the given LLM provider implements
// NativeSearchCapable and returns true for SupportsNativeSearch.

// filterClientWebSearch returns a copy of tools with the client-side
// web_search tool removed. Used when native provider search is preferred.

// Helper to extract provider from registry for cleanup

// isIncognitoSession reports whether sessionKey is currently marked incognito.
// State is process-local and resets to false on restart.
func (al *AgentLoop) isIncognitoSession(sessionKey string) bool {
	if al == nil {
		return false
	}
	key := strings.TrimSpace(sessionKey)
	if key == "" {
		return false
	}
	al.incognitoMu.RLock()
	enabled := al.incognitoSessions[key]
	al.incognitoMu.RUnlock()
	return enabled
}

// setIncognitoSession toggles incognito mode for sessionKey in memory.
func (al *AgentLoop) setIncognitoSession(sessionKey string, enabled bool) {
	if al == nil {
		return
	}
	key := strings.TrimSpace(sessionKey)
	if key == "" {
		return
	}
	al.incognitoMu.Lock()
	defer al.incognitoMu.Unlock()
	if !enabled {
		delete(al.incognitoSessions, key)
		return
	}
	if al.incognitoSessions == nil {
		al.incognitoSessions = make(map[string]bool)
	}
	al.incognitoSessions[key] = true
}
