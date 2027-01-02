// PicoClaw - Ultra-lightweight personal AI agent

package agent

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	runtimeevents "github.com/sipeed/picoclaw/pkg/events"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/memstore"
	"github.com/sipeed/picoclaw/pkg/providers"
	toolshared "github.com/sipeed/picoclaw/pkg/tools/shared"
)

// Finalize handles turn finalization, either:
// - Early return when allResponsesHandled=true (ExecuteTools already finalized)
// - Normal finalization for allResponsesHandled=false (sets finalContent, saves session, compact)
func (p *Pipeline) Finalize(
	ctx context.Context,
	turnCtx context.Context,
	ts *turnState,
	exec *turnExecution,
	turnStatus TurnEndStatus,
	finalContent string,
) (turnResult, error) {
	al := p.al

	// When allResponsesHandled=true, ExecuteTools already finalized
	// (added handledToolResponseSummary, saved session, set phase to Completed).
	// But still check for hard abort - if requested, abort the turn.
	if exec.allResponsesHandled {
		if ts.hardAbortRequested() {
			return al.abortTurn(ts)
		}
		exec.closeTurnStream(turnCtx, ts, "handled")
		ts.setPhase(TurnPhaseCompleted)
		return turnResult{
			finalContent: finalContent,
			modelName:    exec.llmModelName,
			status:       turnStatus,
			followUps:    append([]bus.InboundMessage(nil), ts.followUps...),
		}, nil
	}

	ts.setPhase(TurnPhaseFinalizing)
	var inline []bus.InlinePart
	if ts.inline != nil && strings.Contains(finalContent, "pico-inline:") {
		guarded := GuardAssistantText(finalContent, al.botLanguage())
		if inlineStream(exec.turnStream) != nil && turnCtx.Err() == nil && !ts.hardAbortRequested() {
			parts := inlineParts(guarded, ts.inline.registered)
			for _, part := range parts {
				if part.ID != "" {
					inline = parts
					break
				}
			}
		}
		finalContent = inlineCaptions(guarded, true)
	}
	ts.setFinalContent(finalContent)
	if !ts.opts.NoHistory {
		finalMsg := providers.Message{
			Role:             "assistant",
			Content:          finalContent,
			ModelName:        exec.llmModelName,
			ReasoningContent: responseReasoningContent(exec.response),
		}
		if ts.inline != nil {
			finalMsg.ReasoningContent = inlineCaptions(finalMsg.ReasoningContent, true)
		}
		ts.agent.Sessions.AddFullMessage(ts.sessionKey, finalMsg)
		ts.recordPersistedMessage(finalMsg)
		ts.ingestMessage(turnCtx, al, finalMsg)
	}

	// Publish the final frame before persistence and compaction. The client
	// should stop typing as soon as the model is done; disk I/O and summary
	// generation must not delay the last content update. Usage still includes
	// the final assistant message because it was added above.
	var contextUsage *bus.ContextUsage
	if !ts.botSender {
		contextUsage = computeContextUsage(ts.agent, ts.sessionKey)
	}
	exec.contextUsage = contextUsage
	var streamErr error
	liveTurn := exec.turnStream != nil
	if len(inline) == 0 && ts.matchesConfirmedText(finalContent, false) &&
		(exec.streamingPublisher == nil || !exec.streamingPublisher.Published()) {
		cancelConfiguredStreamingLLM(turnCtx, exec)
		exec.closeTurnStream(turnCtx, ts, "handled")
		ts.finalDelivered = true
		if al.channelManager != nil {
			al.channelManager.DismissToolFeedback(turnCtx, ts.channel, ts.chatID, ts.opts.Dispatch.InboundContext)
		}
		logger.InfoCF("agent", "Final response already confirmed by message tool", map[string]any{
			"turn_id": ts.turnID, "agent_id": ts.agentID, "channel": ts.channel,
		})
	} else {
		hasStream := exec.streamingPublisher != nil || exec.turnStream != nil
		streamContent := finalContent
		if exec.turnStream != nil {
			streamContent = GuardAssistantText(finalContent, al.botLanguage())
		}
		streamErr = finalizeConfiguredStreamingLLM(turnCtx, ts, exec, streamContent, contextUsage, inline)
		if liveTurn && ts.hardAbortRequested() {
			ts.setFinalContent("")
			return al.abortTurn(ts)
		}
		ts.finalDelivered = hasStream && streamErr == nil && finalContent != ""
		if ts.finalDelivered {
			logger.InfoCF("agent", "Final response delivered by stream", map[string]any{
				"turn_id": ts.turnID, "agent_id": ts.agentID, "channel": ts.channel,
			})
		}
	}

	var saveErr error
	if !ts.opts.NoHistory {
		if err := ts.agent.Sessions.Save(ts.sessionKey); err != nil {
			al.emitEvent(
				runtimeevents.KindAgentError,
				ts.eventMeta("runTurn", "turn.error"),
				ErrorPayload{
					Stage:   "session_save",
					Message: err.Error(),
				},
			)
			saveErr = err
		}
	}

	// Compact may start a background summary that outlives the turn. Only
	// expose committed history to it, after /stop can no longer roll it back.
	if liveTurn && !ts.commitStreamHandoff() {
		ts.setFinalContent("")
		return al.abortTurn(ts)
	}

	if !ts.opts.NoHistory && ts.opts.EnableSummary {
		if cm := al.getContextManager(); cm != nil {
			cm.Compact(
				turnCtx,
				&CompactRequest{
					SessionKey: ts.sessionKey,
					Reason:     ContextCompressReasonSummarize,
					Budget:     ts.agent.ContextWindow,
				},
			)
		}
	}

	// Persist memory provenance edges for non-incognito turns.
	recordTurnMemoryManifest(turnCtx, ts)

	// Extract durable memories after the response path; failures never affect
	// the turn result. Group/public chats are skipped: shared conversation is
	// not private evidence and must not enter the owner's profile (0.7.3).
	// Async follow-ups carry session-derived tool output without trusted
	// domain/source provenance, so they are never auto-extracted.
	if !ts.opts.NoHistory && shouldAutoExtractMemoryForConfig(ts, p.Cfg.Memory) {
		domainID := ts.opts.DomainID
		if domainID == "" {
			domainID = memstore.DomainLegacyUnassigned
		}
		extract := func(messageID, content string, at time.Time, start, end int) {
			originID := memstore.BuildOriginEventID(ts.channel, ts.chatID, ts.sessionKey, messageID, "user")
			source := memstore.ExtractSource{
				EventID: originID, OriginRevision: 1, Backend: "jsonl",
				Locator: ts.sessionKey, SessionKey: ts.sessionKey, MessageID: messageID,
				Role: "user", EventAt: at.UnixMilli(), DomainID: domainID,
			}
			if end > start {
				p.al.extractMemorySourceAsync(
					ts.agent.Workspace,
					p.Cfg.Memory,
					source,
					content,
					ts.userMessage,
					start,
					end,
				)
			} else {
				p.al.extractMemoryAsync(ts.agent.Workspace, p.Cfg.Memory, source, content)
			}
		}
		inbound := ts.opts.Dispatch.InboundContext
		if inbound != nil && len(inbound.Segments) > 1 {
			for _, segment := range inbound.Segments {
				start := len(ts.userMessage) - segment.EvidenceStartFromEnd
				end := len(ts.userMessage) - segment.EvidenceEndFromEnd
				if start < 0 || end <= start || end > len(ts.userMessage) ||
					strings.TrimSpace(segment.MessageID) == "" {
					continue
				}
				content := ts.userMessage[start:end]
				if strings.TrimSpace(content) == "" {
					continue
				}
				at := segment.ReceivedAt
				if at.IsZero() {
					at = time.Now()
				}
				extract(segment.MessageID, content, at, start, end)
			}
		} else {
			nativeMessageID := strings.TrimSpace(ts.opts.Dispatch.MessageID())
			if nativeMessageID == "" {
				nativeMessageID = ts.turnID
			}
			extract(nativeMessageID, ts.userMessage, time.Now(), 0, 0)
		}
	}

	// Standalone turns have no outer publisher. Gateway and SendResponse turns
	// use their normal final path even when the stream never became visible.
	if ts.opts.delivery == nil && !ts.finalDelivered && !ts.opts.SendResponse && ts.opts.AllowInterimPicoPublish &&
		!isConfiguredStreamingVisibleError(
			streamErr,
		) && (streamErr != nil || exec.streamingFallback) && finalContent != "" {
		msg := outboundMessageForTurnWithOptions(ts, finalContent, outboundTurnMessageOptions{
			modelName: exec.llmModelName,
		})
		msg.ContextUsage = contextUsage
		al.publishTurnReply(turnCtx, turnDelivery{msg: msg}, finalContent)
	}
	if streamErr != nil && isConfiguredStreamingVisibleError(streamErr) {
		ts.setPhase(TurnPhaseCompleted)
		return turnResult{
			finalContent: finalContent,
			status:       TurnEndStatusError,
			followUps:    append([]bus.InboundMessage(nil), ts.followUps...),
		}, streamErr
	}
	if saveErr != nil {
		if !liveTurn || (!ts.finalDelivered && !errors.Is(streamErr, bus.ErrStreamFallback)) {
			ts.setPhase(TurnPhaseCompleted)
			return turnResult{status: TurnEndStatusError}, saveErr
		}
		// A completed live answer, or one explicitly rejected for ordinary
		// delivery, must not be replaced by a persistence error bubble.
		logger.WarnCF("agent", "Failed to save session after live response", map[string]any{
			"turn_id": ts.turnID, "error": saveErr.Error(),
		})
	}
	ts.setPhase(TurnPhaseCompleted)
	return turnResult{
		finalContent: finalContent,
		modelName:    exec.llmModelName,
		status:       turnStatus,
		followUps:    append([]bus.InboundMessage(nil), ts.followUps...),
		contextUsage: exec.contextUsage,
	}, nil
}

func recordTurnMemoryManifest(ctx context.Context, ts *turnState) {
	if ts == nil || ts.opts.NoHistory || toolshared.ToolIncognito(ctx) {
		return
	}
	manifest := ts.MemoryManifest()
	if manifest == nil || manifest.IsEmpty() {
		return
	}
	if ts.agent == nil || ts.agent.ContextBuilder == nil || ts.agent.ContextBuilder.longTerm == nil {
		return
	}
	childID := ts.sessionKey + ":" + ts.turnID
	if err := ts.agent.ContextBuilder.longTerm.RecordUseManifest(
		ctx, memstore.ChildKindTurn, childID, *manifest,
	); err != nil {
		logger.WarnCF("memory", "failed to record turn memory use manifest", map[string]any{
			"session_key": ts.sessionKey,
			"turn_id":     ts.turnID,
			"error":       err.Error(),
		})
	}
}
