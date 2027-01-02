//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
)

func openLiveTurn(t *testing.T, srv *feishuTestServer) (*FeishuChannel, bus.TurnStreamer) {
	t.Helper()
	ch := newTestFeishuChannel(t, srv.server.URL, &config.FeishuSettings{
		StepPushMode: "live", Streaming: config.StreamingConfig{Enabled: true},
	})
	stream, err := ch.BeginStream(t.Context(), "oc_chat")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stream.Cancel(context.Background()) })
	return ch, stream.(bus.TurnStreamer)
}

func (s *feishuTestServer) completions() []feishuTestRequest {
	return s.requestsMatching(http.MethodPost, func(path string) bool {
		return strings.HasPrefix(path, feishuCotAPIPath+"/complete/")
	})
}

func TestLiveCotCoalescesPublicProgressAtFinish(t *testing.T) {
	for _, tc := range []struct {
		name      string
		stages    []bus.StreamStage
		want      string
		forbidden []string
	}{
		{
			name: "seven progress updates",
			stages: func() []bus.StreamStage {
				var stages []bus.StreamStage
				for i := 1; i <= 7; i++ {
					stages = append(stages, bus.StreamStage{Progress: fmt.Sprintf("阶段%d", i)})
				}
				return stages
			}(),
			want: "进度：阶段7", forbidden: []string{"阶段1", "阶段6"},
		},
		{
			name: "adjacent tools",
			stages: []bus.StreamStage{
				{Tool: "read_file", ShowTools: true},
				{Tool: "read_file", ShowTools: true, Done: true},
				{Tool: "list_dir", ShowTools: true},
				{Tool: "list_dir", ShowTools: true, Done: true},
			},
			want: "已读取资料 × 2", forbidden: []string{"read_file", "list_dir"},
		},
		{
			name: "hidden tools",
			stages: []bus.StreamStage{
				{Tool: "read_file /secret", ShowTools: false},
				{Tool: "read_file /secret", ShowTools: false, Done: true},
			},
			want: "已处理任务", forbidden: []string{"read_file", "/secret", "读取资料"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newFeishuTestServer(t)
			entered, release := make(chan struct{}), make(chan struct{})
			srv.cotReply = func(req feishuTestRequest) string {
				if req.path == feishuCotAPIPath && req.method == http.MethodPost {
					close(entered)
					<-release
				}
				return ""
			}
			_, stream := openLiveTurn(t, srv)
			ctx := t.Context()
			stream.Stage(ctx, bus.StreamStage{Round: 1})
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				close(release)
				t.Fatal("native progress creation did not start")
			}
			for _, stage := range tc.stages {
				stream.Stage(ctx, stage)
			}
			_ = stream.Update(ctx, "private draft")
			if !stream.TryDiscardRound() || stream.Visible() {
				t.Fatal("progress became a visible answer")
			}
			close(release)
			if err := stream.Finalize(ctx, "final answer"); !errors.Is(err, bus.ErrStreamFallback) {
				t.Fatalf("final answer did not fall back: %v", err)
			}
			var data strings.Builder
			for _, req := range srv.cotWrites() {
				body, _ := json.Marshal(req.body)
				data.Write(body)
			}
			if !strings.Contains(data.String(), tc.want) {
				t.Fatalf("missing final progress: %s", data.String())
			}
			for _, hidden := range append(tc.forbidden, "private draft", "final answer") {
				if strings.Contains(data.String(), hidden) {
					t.Fatalf("unexpected progress content %q: %s", hidden, data.String())
				}
			}
		})
	}
}

func TestLiveCotMixedProgressAndFailedToolsAtFinish(t *testing.T) {
	for _, progressFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("progress_first_%t", progressFirst), func(t *testing.T) {
			srv := newFeishuTestServer(t)
			entered, release := make(chan struct{}), make(chan struct{})
			srv.cotReply = func(req feishuTestRequest) string {
				if req.path == feishuCotAPIPath && req.method == http.MethodPost {
					close(entered)
					<-release
				}
				return ""
			}
			_, stream := openLiveTurn(t, srv)
			ctx := t.Context()
			stream.Stage(ctx, bus.StreamStage{Round: 1})
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				close(release)
				t.Fatal("native progress creation did not start")
			}
			progress := func() {
				stream.Stage(ctx, bus.StreamStage{Progress: "旧摘要"})
				stream.Stage(ctx, bus.StreamStage{Progress: "最新摘要"})
			}
			if progressFirst {
				progress()
				stageRepeatedReads(ctx, stream)
			} else {
				stageRepeatedReads(ctx, stream)
				progress()
			}
			close(release)
			if err := stream.Finalize(ctx, "answer"); !errors.Is(err, bus.ErrStreamFallback) {
				t.Fatal(err)
			}
			var data strings.Builder
			for _, req := range srv.cotWrites() {
				body, _ := json.Marshal(req.body)
				data.Write(body)
			}
			for _, want := range []string{"进度：最新摘要", "未完成：读取资料 × 7"} {
				if !strings.Contains(data.String(), want) {
					t.Fatalf("missing %q: %s", want, data.String())
				}
			}
			if strings.Contains(data.String(), "旧摘要") || strings.Contains(data.String(), "read_file") {
				t.Fatalf("unexpected progress: %s", data.String())
			}
		})
	}
}

// Replay the same failure followed by a successful read on all three surfaces.
func stageRepeatedReads(ctx context.Context, stream bus.TurnProgress) {
	for i := range 7 {
		stream.Stage(ctx, bus.StreamStage{Round: 3, Tool: "read_file", ShowTools: true})
		stream.Stage(ctx, bus.StreamStage{Round: 3, Tool: "read_file", ShowTools: true, Done: true, Failed: i == 2})
	}
}

func TestProgressFailureAfterRepeatedReads(t *testing.T) {
	card := &cardKitStream{signal: make(chan struct{}, 1)}
	ordinary := &messageProgress{started: time.Now()}
	for _, stream := range []bus.TurnProgress{card, ordinary} {
		stageRepeatedReads(t.Context(), stream)
		stream.Stage(t.Context(), bus.StreamStage{Progress: "旧摘要"})
		stream.Stage(t.Context(), bus.StreamStage{Progress: "最新摘要", Round: 8})
	}
	data := encodeCardKit(card.snapshot, false)
	for _, want := range []string{"3 轮推理", "7 次工具", "未完成：读取资料 × 7", "最新摘要"} {
		if !strings.Contains(data, want) {
			t.Fatalf("missing %q in card: %s", want, data)
		}
	}
	if got := ordinary.status(); !strings.HasPrefix(got, "最新摘要\n\n已读取资料 · 3 轮 · 7 次操作 · ") {
		t.Fatalf("ordinary progress did not show the latest operation: %s", got)
	}
}

func TestLiveCotRejectedCreatePreservesAggregatedStages(t *testing.T) {
	srv := newFeishuTestServer(t)
	entered, release := make(chan struct{}), make(chan struct{})
	srv.cotReply = func(req feishuTestRequest) string {
		if req.path == feishuCotAPIPath && req.method == http.MethodPost {
			close(entered)
			<-release
			return `{"code":999,"msg":"rejected"}`
		}
		return ""
	}
	_, stream := openLiveTurn(t, srv)
	ctx := t.Context()
	stream.Stage(ctx, bus.StreamStage{Round: 1})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("native progress creation did not start")
	}
	stageRepeatedReads(ctx, stream)
	stream.Stage(ctx, bus.StreamStage{Round: 4, Tool: "write_file", ShowTools: true})
	stream.Stage(ctx, bus.StreamStage{Round: 4, Tool: "write_file", ShowTools: true, Done: true})
	stream.Stage(ctx, bus.StreamStage{Progress: "旧摘要"})
	stream.Stage(ctx, bus.StreamStage{Progress: "最新摘要"})
	close(release)
	if err := stream.Finalize(ctx, "最终回答"); err != nil {
		t.Fatal(err)
	}
	var data strings.Builder
	for _, req := range srv.snapshot() {
		if strings.Contains(req.path, "/cards/card_1") {
			body, _ := json.Marshal(req.body)
			data.Write(body)
		}
	}
	for _, want := range []string{"4 轮推理", "8 次工具", "未完成：读取资料 × 7", "已更新内容", "最新摘要", "最终回答"} {
		if !strings.Contains(data.String(), want) {
			t.Fatalf("missing %q: %s", want, data.String())
		}
	}
	for _, forbidden := range []string{"旧摘要", "read_file", "write_file"} {
		if strings.Contains(data.String(), forbidden) {
			t.Fatalf("unexpected %q: %s", forbidden, data.String())
		}
	}
}

func TestLiveCotRejectedCreateRoundAloneDoesNotCreateCard(t *testing.T) {
	srv := newFeishuTestServer(t)
	entered, release := make(chan struct{}), make(chan struct{})
	srv.cotReply = func(req feishuTestRequest) string {
		if req.path == feishuCotAPIPath && req.method == http.MethodPost {
			close(entered)
			<-release
			return `{"code":999,"msg":"rejected"}`
		}
		return ""
	}
	ch := newTestFeishuChannel(t, srv.server.URL, &config.FeishuSettings{StepPushMode: "live"})
	stream := newLiveCotStreamer(ch, "oc_chat")
	t.Cleanup(func() { stream.Cancel(context.Background()) })
	stream.Stage(t.Context(), bus.StreamStage{Round: 2})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("native progress creation did not start")
	}
	close(release)
	select {
	case <-stream.done:
	case <-time.After(5 * time.Second):
		t.Fatal("native progress rejection was not processed")
	}
	stream.Cancel(t.Context())
	if len(srv.requestsMatching(http.MethodPost, func(path string) bool {
		return path == "/open-apis/cardkit/v1/cards" || path == "/open-apis/im/v1/messages"
	})) != 0 {
		t.Fatal("round alone created a fallback card")
	}
}

func TestLiveCotKeepsAnswerOutsideProcess(t *testing.T) {
	srv := newFeishuTestServer(t)
	progress := make(chan struct{}, 1)
	srv.cotReply = func(req feishuTestRequest) string {
		data, _ := json.Marshal(req.body)
		if strings.Contains(string(data), "读取资料") {
			select {
			case progress <- struct{}{}:
			default:
			}
		}
		return ""
	}
	ch, stream := openLiveTurn(t, srv)
	ctx := t.Context()
	for round := 1; round <= 15; round++ {
		stream.Stage(ctx, bus.StreamStage{Round: round})
		if err := stream.Update(ctx, "sensitive candidate"); err != nil {
			t.Fatal(err)
		}
		stream.Stage(ctx, bus.StreamStage{Round: round, Done: true})
		stream.Stage(ctx, bus.StreamStage{Tool: "read_file", ShowTools: true})
		stream.Stage(ctx, bus.StreamStage{Tool: "read_file", ShowTools: true, Done: true})
	}
	select {
	case <-progress:
	case <-time.After(5 * time.Second):
		t.Fatal("no public progress before final answer")
	}
	if stream.Visible() {
		t.Fatal("a progress update claimed delivery of the answer")
	}
	const answer = "final answer"
	if err := stream.Finalize(ctx, answer); !errors.Is(err, bus.ErrStreamFallback) {
		t.Fatalf("ordinary answer was not requested: %v", err)
	}
	stream.Cancel(ctx)
	creates := srv.cotCreates()
	if len(creates) != 1 || creates[0].query.Get("receive_id_type") != "chat_id" ||
		creates[0].body["cot_hidden"] != false {
		t.Fatalf("unexpected COT creation: %v", creates)
	}
	writes := srv.cotWrites()
	types := cotEventTypes(t, writes)
	if len(types) < 7 || types[0] != "RUN_STARTED" || types[len(types)-1] != "RUN_FINISHED" ||
		slices.Contains(
			types[1:],
			"RUN_STARTED",
		) || slices.Contains(types[:len(types)-1], "RUN_FINISHED") || len(srv.completions()) != 0 {
		t.Fatalf("unexpected lifecycle: %v", types)
	}
	var last int64
	for _, req := range writes {
		if req.body["message_id"] != "om_cot" || req.body["cot_id"] != "cot_1" {
			t.Fatal("lost the original COT target")
		}
		for _, item := range req.body["events"].([]any) {
			event := item.(map[string]any)
			stamp, err := strconv.ParseInt(event["timestamp"].(string), 10, 64)
			if err != nil || stamp <= last {
				t.Fatalf("event order %d after %d", stamp, last)
			}
			last = stamp
			content := event["content"].(string)
			if strings.Contains(content, "candidate") || strings.Contains(content, "read_file") ||
				strings.Contains(content, answer) {
				t.Fatalf("unexpected text in native progress: %s", content)
			}
		}
	}
	if len(srv.creates()) != 0 {
		t.Fatal("progress transport sent its own answer")
	}
	if _, err := ch.Send(ctx, bus.OutboundMessage{ChatID: "oc_chat", Content: answer}); err != nil {
		t.Fatal(err)
	}
	if messages := srv.creates(); len(messages) != 1 ||
		cardMarkdown(t, messages[0].body["content"].(string)) != answer {
		t.Fatalf("unexpected ordinary reply: %v", messages)
	}
}

func TestLiveCotTerminalOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name, reason, terminal, complete                     string
		failStart, failTerminal, failComplete, alreadyClosed bool
	}{
		{name: "handled by tool", reason: "handled", terminal: "RUN_FINISHED"},
		{name: "provider failed", reason: "failed", terminal: "RUN_ERROR", complete: "error"},
		{name: "native stop won", reason: "stopped", terminal: "RUN_FINISHED", complete: "error", alreadyClosed: true},
		{name: "start rejected", reason: "done", terminal: "RUN_ERROR", complete: "error", failStart: true},
		{name: "lost terminal", reason: "done", terminal: "RUN_FINISHED", complete: "done", failTerminal: true},
		{name: "both receipts lost", reason: "done", terminal: "RUN_FINISHED", complete: "done", failTerminal: true, failComplete: true},
		{name: "failed cleanup", reason: "failed", terminal: "RUN_ERROR", complete: "error", failComplete: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newFeishuTestServer(t)
			srv.cotReply = func(req feishuTestRequest) string {
				if req.method == http.MethodPut {
					data, _ := json.Marshal(req.body)
					if tc.failStart && strings.Contains(string(data), "RUN_STARTED") {
						return `{"code":999}`
					}
					if tc.failTerminal && strings.Contains(string(data), tc.terminal) {
						return `{}`
					}
				}
				if strings.Contains(req.path, "/complete/") {
					if tc.alreadyClosed {
						return `{"code":10001,"msg":"ext=CompleteCOT: already in terminal status"}`
					}
					if tc.failComplete {
						return `{"code":10001,"msg":"unrelated error"}`
					}
				}
				return ""
			}
			_, stream := openLiveTurn(t, srv)
			ctx := t.Context()
			stream.Stage(ctx, bus.StreamStage{Round: 1})
			stream.Stage(ctx, bus.StreamStage{Tool: "read_file", ShowTools: false})
			if tc.reason == "done" {
				if err := stream.Finalize(ctx, "answer"); !errors.Is(err, bus.ErrStreamFallback) {
					t.Fatalf("progress failure swallowed final answer: %v", err)
				}
			} else if err := stream.CloseTurn(ctx, tc.reason); (err != nil) != tc.failComplete {
				t.Fatalf("cleanup error: %v", err)
			}
			stream.Cancel(ctx)
			stream.Stage(ctx, bus.StreamStage{Round: 2})
			writes := srv.cotWrites()
			kinds := cotEventTypes(t, writes)
			if len(srv.cotCreates()) != 1 || len(kinds) == 0 || kinds[len(kinds)-1] != tc.terminal ||
				slices.Contains(kinds[:len(kinds)-1], tc.terminal) || len(srv.creates()) != 0 {
				t.Fatalf("unexpected lifecycle: %v", kinds)
			}
			for _, req := range writes {
				data, _ := json.Marshal(req.body)
				if strings.Contains(string(data), "读取资料") || strings.Contains(string(data), "read_file") {
					t.Fatal("hidden tool detail leaked")
				}
			}
			completions := srv.completions()
			if tc.complete == "" {
				if len(completions) != 0 {
					t.Fatal("normal finish sent a second terminal request")
				}
			} else if len(completions) != 1 || completions[0].path != feishuCotAPIPath+"/complete/cot_1" ||
				completions[0].query.Get(
					"message_id",
				) != "om_cot" || completions[0].query.Get("reason") != tc.complete {
				t.Fatalf("wrong complete target or reason: %v", completions)
			}
		})
	}
}

func TestLiveCotUnknownCreationOnlyHandsOffAnswer(t *testing.T) {
	srv := newFeishuTestServer(t)
	srv.cotReply = func(feishuTestRequest) string { return `{"code":0,"data":{}}` }
	_, stream := openLiveTurn(t, srv)
	stream.Stage(t.Context(), bus.StreamStage{Round: 1})
	err := stream.Finalize(t.Context(), "answer")
	if !errors.Is(err, bus.ErrStreamFallback) || stream.Visible() || len(srv.cotCreates()) != 1 ||
		len(srv.creates()) != 0 ||
		len(srv.cotWrites()) != 0 {
		t.Fatalf("ambiguous progress creation blocked the answer or replayed progress: %v", err)
	}
}

func TestLiveCotCancellationDuringCreate(t *testing.T) {
	srv := newFeishuTestServer(t)
	entered, release := make(chan struct{}), make(chan struct{})
	srv.cotReply = func(req feishuTestRequest) string {
		if req.path == feishuCotAPIPath && req.method == http.MethodPost {
			close(entered)
			<-release
		}
		return ""
	}
	_, stream := openLiveTurn(t, srv)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stream.Stage(ctx, bus.StreamStage{Round: 1})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("native progress did not start")
	}
	cancel()
	close(release)
	stream.Cancel(ctx)
	stream.Cancel(ctx)
	if len(srv.completions()) != 1 || len(srv.cotCreates()) != 1 || len(srv.creates()) != 0 {
		t.Fatal("canceled creation did not settle exactly once")
	}
	writes := srv.cotWrites()
	if len(writes) == 0 {
		t.Fatal("no terminal event after cancellation")
	}
	data, _ := json.Marshal(writes[len(writes)-1].body)
	if !strings.Contains(string(data), "interrupted") {
		t.Fatal("cancellation reported successful completion")
	}
}

func TestLiveCotLateCancelDoesNotEndReplacement(t *testing.T) {
	srv := newFeishuTestServer(t)
	started := make(chan struct{}, 2)
	srv.cotReply = func(req feishuTestRequest) string {
		if req.method == http.MethodPost && req.path == feishuCotAPIPath {
			if len(srv.cotCreates()) == 1 {
				return `{"code":0,"data":{"cot_id":"old","message_id":"om_old"}}`
			}
			return `{"code":0,"data":{"cot_id":"new","message_id":"om_new"}}`
		}
		if req.method == http.MethodPut {
			data, _ := json.Marshal(req.body)
			if strings.Contains(string(data), "RUN_STARTED") {
				started <- struct{}{}
			}
		}
		return ""
	}
	ch, old := openLiveTurn(t, srv)
	start := func(stream bus.TurnStreamer) {
		stream.Stage(t.Context(), bus.StreamStage{Round: 1})
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("missing start")
		}
	}
	start(old)
	next, err := ch.BeginStream(t.Context(), "oc_chat")
	if err != nil {
		t.Fatal(err)
	}
	defer next.Cancel(context.Background())
	start(next.(bus.TurnStreamer))
	old.Cancel(t.Context())
	if err := next.Finalize(t.Context(), "answer"); !errors.Is(err, bus.ErrStreamFallback) {
		t.Fatal(err)
	}
	closed := srv.completions()
	if len(closed) != 1 || closed[0].path != feishuCotAPIPath+"/complete/old" ||
		closed[0].query.Get("message_id") != "om_old" {
		t.Fatalf("old turn affected another progress bubble: %v", closed)
	}
	writes := srv.cotWrites()
	last := writes[len(writes)-1]
	if last.body["cot_id"] != "new" || !slices.Contains(cotEventTypes(t, []feishuTestRequest{last}), "RUN_FINISHED") {
		t.Fatal("replacement did not complete independently")
	}
}

func TestLiveCotCancelBeforeStart(t *testing.T) {
	srv := newFeishuTestServer(t)
	_, stream := openLiveTurn(t, srv)
	stream.Cancel(t.Context())
	if len(srv.snapshot()) != 0 {
		t.Fatal("unused turn created a progress message")
	}
}
