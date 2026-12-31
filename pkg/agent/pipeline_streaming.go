package agent

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/providers"
)

func (p *Pipeline) tryConfiguredStreamingLLM(
	ctx context.Context,
	ts *turnState,
	exec *turnExecution,
	messagesForCall []providers.Message,
	toolDefsForCall []providers.ToolDefinition,
) (*providers.LLMResponse, bool, error) {
	exec.streamingPublisher = nil
	exec.streamingFallback = false
	streamer, streaming := exec.turnStream.(bus.Streamer)
	if exec.turnStream != nil && !streaming {
		exec.turnStream.Stage(ctx, bus.StreamStage{Round: ts.currentIteration()})
		return nil, false, nil
	}
	if exec.ordinaryPlaceholder || !p.configuredStreamingEligible(ts, exec) {
		return nil, false, nil
	}
	if p.Fallback != nil && len(exec.activeCandidates) > 0 &&
		!p.Fallback.IsCandidateAvailable(exec.activeCandidates[0]) {
		logger.DebugCF("agent", "configured streaming skipped; primary candidate in cooldown", map[string]any{
			"agent_id": ts.agent.ID,
			"channel":  ts.channel,
			"model":    exec.activeModel,
		})
		return nil, false, nil
	}
	streamProvider, ok := exec.activeProvider.(providers.StreamingProvider)
	if !ok {
		logger.DebugCF("agent", "configured streaming not used", map[string]any{
			"agent_id": ts.agent.ID,
			"channel":  ts.channel,
			"model":    exec.activeModel,
			"reason":   "provider_not_streaming",
		})
		return nil, false, nil
	}

	// Check every request, including those reusing a turn's delivery handle.
	if err := p.checkSingleTargetEgressWithGrant(
		ctx,
		exec,
		exec.summary != "" || messagesCarryMemoryContext(messagesForCall),
	); err != nil {
		return nil, true, err
	}
	if p.al != nil {
		if err := p.al.checkTurnBudgets(ts); err != nil {
			return nil, true, err
		}
	}

	if streamer == nil {
		streamCtx := bus.WithStreamTarget(bus.WithStreamTurnID(ctx, ts.turnID), ts.opts.Dispatch.InboundContext)
		opened, available := p.Bus.GetStreamer(streamCtx, ts.channel, ts.chatID, ts.sessionKey)
		if available {
			streamer = opened
			if stream, ok := opened.(bus.TurnStreamer); ok {
				exec.turnStream = stream
			}
		}
	}
	if streamer == nil {
		logger.DebugCF("agent", "configured streaming not used", map[string]any{
			"agent_id": ts.agent.ID,
			"channel":  ts.channel,
			"chat_id":  ts.chatID,
			"model":    exec.activeModel,
			"reason":   "streamer_unavailable",
		})
		return nil, false, nil
	}

	if ts.inline != nil && inlineStream(exec.turnStream) != nil {
		toolDefsForCall = ts.inline.toolDefinitions(toolDefsForCall)
	}

	publisher := &streamingChunkPublisher{
		streamer:  streamer,
		channel:   ts.channel,
		chatID:    ts.chatID,
		modelName: exec.llmModelName,
		language:  p.al.botLanguage(),
		ts:        ts,
	}

	logger.DebugCF("agent", "configured streaming enabled", map[string]any{
		"agent_id": ts.agent.ID,
		"channel":  ts.channel,
		"chat_id":  ts.chatID,
		"model":    exec.llmModel,
	})

	startedAt := time.Now()
	chunkCount := 0
	firstChunkAt := time.Time{}
	lastChunkAt := time.Time{}
	recordChunk := func() {
		now := time.Now()
		chunkCount++
		if firstChunkAt.IsZero() {
			firstChunkAt = now
		}
		lastChunkAt = now
	}
	var response *providers.LLMResponse
	var streamErr error
	if exec.turnStream != nil {
		exec.turnStream.Stage(
			ctx,
			bus.StreamStage{Round: ts.currentIteration(), ShowTools: shouldPublishToolFeedback(p.Cfg, ts)},
		)
		if exec.pendingProgress != "" {
			exec.turnStream.Stage(ctx, bus.StreamStage{Progress: exec.pendingProgress})
			exec.pendingProgress = ""
		}
	}
	if eventProvider, ok := exec.activeProvider.(providers.StreamingEventProvider); ok {
		response, streamErr = eventProvider.ChatStreamEvents(
			ctx,
			messagesForCall,
			toolDefsForCall,
			exec.llmModel,
			exec.llmOpts,
			func(chunk providers.StreamChunk) {
				recordChunk()
				if exec.turnStream == nil && !exec.suppressReasoning &&
					strings.TrimSpace(chunk.ReasoningContent) != "" {
					publisher.UpdateReasoning(ctx, chunk.ReasoningContent)
				}
				if strings.TrimSpace(chunk.Content) != "" {
					publisher.Update(ctx, chunk.Content)
				}
			},
		)
	} else {
		response, streamErr = streamProvider.ChatStream(
			ctx,
			messagesForCall,
			toolDefsForCall,
			exec.llmModel,
			exec.llmOpts,
			func(accumulated string) {
				recordChunk()
				publisher.Update(ctx, accumulated)
			},
		)
	}
	if streamErr == nil && response != nil && p.al != nil {
		providerName, _ := agentPrimaryRecipient(ts.agent)
		purpose := "chat"
		if ts != nil && ts.depth > 0 {
			purpose = "subagent"
		}
		p.al.recordTurnLLMUsage(ts, providerName, exec.llmModel, purpose, response)
	}
	logConfiguredStreamingSummary(ts, exec, chunkCount, firstChunkAt, lastChunkAt, startedAt, streamErr)
	if streamErr == nil && exec.turnStream == nil {
		if updateErr := publisher.Err(); updateErr != nil {
			logFields := map[string]any{
				"agent_id": ts.agent.ID,
				"channel":  ts.channel,
				"model":    exec.llmModel,
				"error":    updateErr.Error(),
			}
			if publisher.Published() {
				logger.WarnCF("agent", "ChatStream update failed after visible output", logFields)
				return nil, true, configuredStreamingVisibleError{err: updateErr}
			}
			// Nothing visible was published: cancel the partial stream and let
			// the normal fallback path run (it may select another candidate).
			logger.WarnCF("agent", "ChatStream update failed before visible output; falling back", logFields)
			publisher.Cancel(ctx)
			exec.streamingFallback = true
			return nil, false, nil
		}
	}
	if streamErr != nil {
		if exec.turnStream != nil && (ctx.Err() != nil || errors.Is(streamErr, ErrMemoryEgressDenied)) {
			return nil, true, streamErr
		}
		if publisher.tryDiscardRound() {
			if p.Fallback != nil && len(exec.activeCandidates) > 0 && ctx.Err() == nil {
				p.Fallback.MarkCandidateFailure(exec.activeCandidates[0], streamErr)
			}
			// Nothing visible was published: cancel the partial stream and let
			// the normal fallback path run (it may select another candidate).
			logger.WarnCF("agent", "ChatStream failed before visible output; falling back", map[string]any{
				"agent_id": ts.agent.ID,
				"channel":  ts.channel,
				"model":    exec.llmModel,
				"error":    streamErr.Error(),
			})
			if exec.turnStream == nil {
				publisher.Cancel(ctx)
			}
			exec.streamingFallback = true
			return nil, false, nil
		}
		return nil, true, configuredStreamingVisibleError{err: streamErr}
	}

	if p.Fallback != nil && len(exec.activeCandidates) > 0 {
		p.Fallback.MarkCandidateSuccess(exec.activeCandidates[0])
	}
	if response != nil {
		exec.streamingPublisher = publisher
	}

	return response, true, nil
}

// Feishu defers the inbound placeholder until it knows whether a turn card
// will own the reply. Keep the ordinary path through retries and tool rounds.
func (p *Pipeline) sendDeferredPlaceholder(ctx context.Context, ts *turnState, exec *turnExecution) {
	if exec.turnStream != nil || exec.ordinaryPlaceholder || p.al.channelManager == nil ||
		(!ts.opts.SendResponse && !ts.opts.AllowInterimPicoPublish) {
		return
	}
	in := ts.opts.Dispatch.InboundContext
	if in == nil || in.MessageID == "" || in.ChatID != ts.chatID {
		return
	}
	ch := p.Cfg.Channels[ts.channel]
	if ch == nil || ch.Type != config.ChannelFeishu || !ch.Placeholder.Enabled {
		return
	}
	target := bus.WithStreamTarget(bus.WithStreamTurnID(ctx, ts.turnID), in)
	exec.ordinaryPlaceholder = p.al.channelManager.SendPlaceholder(target, ts.channel, ts.chatID)
}

func (p *Pipeline) streamToolStage(
	ctx context.Context,
	ts *turnState,
	exec *turnExecution,
	name string,
	done, failed bool,
) bool {
	if exec.turnStream == nil {
		return false
	}
	exec.turnStream.Stage(ctx, bus.StreamStage{
		Round: ts.currentIteration(), Tool: name, Done: done, Failed: failed,
		ShowTools: shouldPublishToolFeedback(p.Cfg, ts),
	})
	return true
}

func logConfiguredStreamingSummary(
	ts *turnState,
	exec *turnExecution,
	chunkCount int,
	firstChunkAt time.Time,
	lastChunkAt time.Time,
	startedAt time.Time,
	streamErr error,
) {
	fields := map[string]any{
		"chunks": chunkCount,
	}
	if ts != nil {
		fields["agent_id"] = ts.agent.ID
		fields["turn_id"] = ts.turnID
		fields["channel"] = ts.channel
	}
	if exec != nil {
		fields["model"] = exec.llmModel
	}
	if !firstChunkAt.IsZero() && !startedAt.IsZero() {
		fields["ttft_ms"] = firstChunkAt.Sub(startedAt).Milliseconds()
	}
	if !firstChunkAt.IsZero() && !lastChunkAt.IsZero() {
		fields["chunk_span_ms"] = lastChunkAt.Sub(firstChunkAt).Milliseconds()
	}
	if streamErr != nil {
		fields["error"] = streamErr.Error()
	}
	// INFO level so production deployments can measure TTFT and chunk volume
	// without enabling debug logging.
	logger.InfoCF("agent", "configured streaming completed", fields)
}

type configuredStreamingVisibleError struct {
	err error
}

func (e configuredStreamingVisibleError) Error() string {
	if e.err == nil {
		return "configured streaming failed after visible output"
	}
	return e.err.Error()
}

func (e configuredStreamingVisibleError) Unwrap() error {
	return e.err
}

func isConfiguredStreamingVisibleError(err error) bool {
	var visibleErr configuredStreamingVisibleError
	return errors.As(err, &visibleErr)
}

// Completing a model request is not the end of a turn. Legacy streams still
// cancel on tool calls, but a turn stream keeps its message and stage history.
func (p *Pipeline) endModelRound(ctx context.Context, ts *turnState, exec *turnExecution) {
	if exec.turnStream != nil {
		exec.turnStream.Stage(
			ctx,
			bus.StreamStage{Round: ts.currentIteration(), Done: true, ShowTools: shouldPublishToolFeedback(p.Cfg, ts)},
		)
	}
	cancelConfiguredStreamingLLM(ctx, exec)
}

func (exec *turnExecution) closeTurnStream(ctx context.Context, ts *turnState, reason string) {
	if exec.turnStream == nil {
		return
	}
	stream := exec.turnStream
	exec.turnStream = nil
	exec.streamingPublisher = nil
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := stream.CloseTurn(cleanup, reason); err != nil {
		logger.WarnCF("agent", "Turn stream cleanup failed", map[string]any{
			"turn_id": ts.turnID, "reason": reason, "error": err.Error(),
		})
	}
}

func finalizeConfiguredStreamingLLM(
	ctx context.Context,
	ts *turnState,
	exec *turnExecution,
	content string,
	contextUsage *bus.ContextUsage,
	parts []bus.InlinePart,
) error {
	if exec != nil && exec.turnStream != nil {
		// A pre-visible provider failure may have finished via a non-streaming
		// fallback. The original card still owns the answer in that case.
		stream := exec.turnStream
		exec.turnStream = nil
		exec.streamingPublisher = nil
		var err error
		if rich := inlineStream(stream); len(parts) != 0 && rich != nil {
			err = rich.FinalizeInline(ctx, parts)
		} else {
			err = stream.Finalize(ctx, content)
		}
		if err != nil && !errors.Is(err, bus.ErrStreamFallback) {
			return turnStreamError{configuredStreamingVisibleError{err: err}}
		}
		return err
	}
	if exec == nil || exec.streamingPublisher == nil {
		return nil
	}
	publisher := exec.streamingPublisher
	exec.streamingPublisher = nil
	visibleBeforeFinalize := publisher.Published()
	if err := publisher.Finalize(ctx, content, contextUsage); err != nil {
		if visibleBeforeFinalize {
			logger.WarnCF("agent", "stream final flush failed after visible output", map[string]any{
				"agent_id": ts.agent.ID,
				"channel":  ts.channel,
				"model":    exec.llmModel,
				"error":    err.Error(),
			})
			return configuredStreamingVisibleError{err: err}
		}
		publisher.Cancel(ctx)
		logger.WarnCF("agent", "stream final flush failed", map[string]any{
			"agent_id": ts.agent.ID,
			"channel":  ts.channel,
			"model":    exec.llmModel,
			"error":    err.Error(),
		})
		return err
	}
	return nil
}

func cancelConfiguredStreamingLLM(ctx context.Context, exec *turnExecution) {
	if exec == nil || exec.streamingPublisher == nil {
		return
	}
	publisher := exec.streamingPublisher
	exec.streamingPublisher = nil
	if exec.turnStream == nil {
		publisher.Cancel(ctx)
	}
}

func (p *Pipeline) configuredStreamingEligible(ts *turnState, exec *turnExecution) bool {
	if p == nil || ts == nil || exec == nil || p.Bus == nil {
		logger.DebugCF("agent", "configured streaming not used", map[string]any{
			"reason": "missing_pipeline_state",
		})
		return false
	}
	if strings.TrimSpace(ts.channel) == "" || strings.TrimSpace(ts.chatID) == "" {
		logger.DebugCF("agent", "configured streaming not used", map[string]any{
			"agent_id": ts.agent.ID,
			"channel":  ts.channel,
			"chat_id":  ts.chatID,
			"model":    exec.activeModel,
			"reason":   "missing_channel_context",
		})
		return false
	}
	if !ts.opts.SendResponse && !ts.opts.AllowInterimPicoPublish {
		logger.DebugCF("agent", "configured streaming not used", map[string]any{
			"agent_id": ts.agent.ID,
			"channel":  ts.channel,
			"chat_id":  ts.chatID,
			"model":    exec.activeModel,
			"reason":   "turn_output_disabled",
		})
		return false
	}
	// Stream the primary candidate even when fallbacks are configured. If the
	// stream fails before anything is visible, tryConfiguredStreamingLLM hands
	// the turn back to the regular fallback chain. Once output is visible we
	// never switch candidates, so the user cannot receive mixed responses.
	if exec.activeModelConfig == nil || !exec.activeModelConfig.Streaming.Enabled {
		modelName := ""
		modelStreaming := false
		if exec.activeModelConfig != nil {
			modelName = exec.activeModelConfig.ModelName
			modelStreaming = exec.activeModelConfig.Streaming.Enabled
		}
		logger.DebugCF("agent", "configured streaming not used", map[string]any{
			"agent_id":         ts.agent.ID,
			"channel":          ts.channel,
			"model":            exec.activeModel,
			"model_name":       modelName,
			"model_streaming":  modelStreaming,
			"has_model_config": exec.activeModelConfig != nil,
			"reason":           "model_streaming_disabled",
		})
		return false
	}
	channelStreaming, ok := p.channelStreamingConfig(ts.channel)
	if !ok || !channelStreaming.Enabled {
		logger.DebugCF("agent", "configured streaming not used", map[string]any{
			"agent_id":           ts.agent.ID,
			"channel":            ts.channel,
			"model":              exec.activeModel,
			"channel_streaming":  channelStreaming.Enabled,
			"has_channel_config": ok,
			"reason":             "channel_streaming_disabled",
		})
		return false
	}
	return true
}

func (p *Pipeline) channelStreamingConfig(channelName string) (config.StreamingConfig, bool) {
	if p == nil || p.Cfg == nil || p.Cfg.Channels == nil {
		return config.StreamingConfig{}, false
	}
	ch := p.Cfg.Channels[channelName]
	if ch == nil {
		return config.StreamingConfig{}, false
	}
	decoded, err := ch.GetDecoded()
	if err != nil {
		logger.WarnCF("agent", "channel streaming config decode failed", map[string]any{
			"channel": channelName,
			"error":   err.Error(),
		})
		return config.StreamingConfig{}, false
	}
	return streamingConfigFromDecodedSettings(decoded)
}

func streamingConfigFromDecodedSettings(decoded any) (config.StreamingConfig, bool) {
	value := reflect.ValueOf(decoded)
	if !value.IsValid() {
		return config.StreamingConfig{}, false
	}
	if value.Kind() == reflect.Ptr {
		if value.IsNil() {
			return config.StreamingConfig{}, false
		}
		value = value.Elem()
	}
	if value.Kind() != reflect.Struct {
		return config.StreamingConfig{}, false
	}

	field := value.FieldByName("Streaming")
	if !field.IsValid() || !field.CanInterface() {
		return config.StreamingConfig{}, false
	}
	streaming, ok := field.Interface().(config.StreamingConfig)
	return streaming, ok
}

type streamingChunkPublisher struct {
	streamer           bus.Streamer
	channel            string
	chatID             string
	modelName          string
	language           string
	published          bool
	reasoningPublished bool
	err                error
	ts                 *turnState
}

func (p *streamingChunkPublisher) Update(ctx context.Context, accumulated string) {
	if p == nil || p.streamer == nil || strings.TrimSpace(accumulated) == "" {
		return
	}
	accumulated = GuardAssistantText(accumulated, p.language)
	if p.ts != nil && p.ts.inline != nil && len(p.ts.inline.registered) > 0 {
		accumulated = inlineCaptions(accumulated, false)
		if strings.TrimSpace(accumulated) == "" {
			return
		}
	}
	if !p.published && p.ts != nil && p.ts.matchesConfirmedText(accumulated, true) {
		return
	}
	if setter, ok := p.streamer.(interface{ SetModelName(modelName string) }); ok {
		setter.SetModelName(p.modelName)
	}
	if err := p.streamer.Update(ctx, accumulated); err != nil {
		p.err = err
		logger.WarnCF("agent", "stream update failed", map[string]any{
			"channel": p.channel,
			"chat_id": p.chatID,
			"error":   err.Error(),
		})
		return
	}
	p.published = true
}

func (p *streamingChunkPublisher) UpdateReasoning(ctx context.Context, accumulated string) {
	if p == nil || p.streamer == nil || strings.TrimSpace(accumulated) == "" {
		return
	}
	accumulated = GuardAssistantText(accumulated, p.language)
	if setter, ok := p.streamer.(interface{ SetModelName(modelName string) }); ok {
		setter.SetModelName(p.modelName)
	}
	reasoningStreamer, ok := p.streamer.(bus.ReasoningStreamer)
	if !ok {
		return
	}
	if err := reasoningStreamer.UpdateReasoning(ctx, accumulated); err != nil {
		p.err = err
		logger.WarnCF("agent", "stream reasoning update failed", map[string]any{
			"channel": p.channel,
			"chat_id": p.chatID,
			"error":   err.Error(),
		})
		return
	}
	p.reasoningPublished = true
}

func (p *streamingChunkPublisher) tryDiscardRound() bool {
	if stream, ok := p.streamer.(bus.TurnStreamer); ok {
		return stream.TryDiscardRound()
	}
	return !p.published
}

func (p *streamingChunkPublisher) Published() bool {
	if p == nil {
		return false
	}
	if stream, ok := p.streamer.(bus.TurnStreamer); ok {
		return stream.Visible()
	}
	return p.published
}

func (p *streamingChunkPublisher) ReasoningPublished() bool {
	return p != nil && p.reasoningPublished
}

func (p *streamingChunkPublisher) Err() error {
	if p == nil {
		return nil
	}
	return p.err
}

func (p *streamingChunkPublisher) Finalize(ctx context.Context, content string, contextUsage *bus.ContextUsage) error {
	if p == nil || p.streamer == nil {
		return nil
	}
	if strings.TrimSpace(content) == "" && !p.published {
		return nil
	}
	content = GuardAssistantText(content, p.language)
	if setter, ok := p.streamer.(interface{ SetModelName(modelName string) }); ok {
		setter.SetModelName(p.modelName)
	}
	if usage := p.ts.GetLastUsage(); usage != nil {
		if setter, ok := p.streamer.(interface{ SetTurnUsage(in, out int) }); ok {
			setter.SetTurnUsage(usage.PromptTokens, usage.CompletionTokens)
		}
	}
	var err error
	if streamer, ok := p.streamer.(bus.ContextUsageStreamer); ok {
		err = streamer.FinalizeWithContext(ctx, content, contextUsage)
	} else {
		err = p.streamer.Finalize(ctx, content)
	}
	if err != nil {
		return fmt.Errorf("stream finalize: %w", err)
	}
	p.published = true
	return nil
}

func (p *streamingChunkPublisher) FinalizeReasoning(ctx context.Context, content string) error {
	if p == nil || p.streamer == nil || !p.reasoningPublished || strings.TrimSpace(content) == "" {
		return nil
	}
	reasoningStreamer, ok := p.streamer.(bus.ReasoningStreamer)
	if !ok {
		return nil
	}
	if err := reasoningStreamer.FinalizeReasoning(ctx, content); err != nil {
		return fmt.Errorf("stream reasoning finalize: %w", err)
	}
	return nil
}

func (p *streamingChunkPublisher) ClearFinalizedStreamMarker() {
	if p == nil || p.streamer == nil {
		return
	}
	if cleaner, ok := p.streamer.(interface{ ClearFinalizedStreamMarker() }); ok {
		cleaner.ClearFinalizedStreamMarker()
	}
}

func (p *streamingChunkPublisher) Cancel(ctx context.Context) {
	if p == nil || p.streamer == nil {
		return
	}
	p.streamer.Cancel(ctx)
}
