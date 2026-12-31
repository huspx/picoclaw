//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/config"
)

func TestFeishuTransportErrorClassification(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want error
	}{
		{"dial", &larkcore.DialFailedError{}, channels.ErrTemporary},
		{"wrapped dial", fmt.Errorf("wrapped: %w", &larkcore.DialFailedError{}), channels.ErrTemporary},
		{"nil response", nil, channels.ErrOutcomeUnknown},
		{"timeout", context.DeadlineExceeded, channels.ErrOutcomeUnknown},
		{"disconnect", io.EOF, channels.ErrOutcomeUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := feishuTransportError("send", tc.err)
			if !errors.Is(err, tc.want) {
				t.Fatalf("classification: %v, want %v", err, tc.want)
			}
		})
	}
}

func TestCardKitHTTPReceipts(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		want       error
	}{
		{"rejected", `{"code":999}`, 400, channels.ErrTemporary},
		{"server unknown", `{"code":999}`, 500, channels.ErrOutcomeUnknown},
		{"client success unknown", `{"code":0}`, 400, channels.ErrOutcomeUnknown},
		{"missing code unknown", `{}`, 200, channels.ErrOutcomeUnknown},
	} {
		for _, op := range []string{"create", "content", "update", "settings"} {
			t.Run(tc.name+"/"+op, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					if strings.Contains(r.URL.Path, "tenant_access_token") {
						_, _ = io.WriteString(w, `{"code":0,"tenant_access_token":"token","expire":7200}`)
						return
					}
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.body)
				}))
				defer srv.Close()
				s := &cardKitStream{c: newTestFeishuChannel(t, srv.URL, nil), cardID: "card"}
				var err error
				switch op {
				case "create":
					err = s.ensure(context.Background())
				case "content":
					err = s.content(context.Background(), "text")
				case "update":
					err = s.updateCard(context.Background(), `{}`)
				case "settings":
					err = s.settings(context.Background(), false)
				}
				if !errors.Is(err, tc.want) {
					t.Fatalf("error=%v, want %v", err, tc.want)
				}
			})
		}
	}
}

func TestLiveCotDialFailureUsesConfiguredFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			_, _ = io.WriteString(w, `{"code":0,"tenant_access_token":"token","expire":7200}`)
			return
		}
		_, _ = io.WriteString(w, `{"code":0}`)
	}))
	ch := newTestFeishuChannel(t, srv.URL, nil)
	_, err := ch.cotRequest(
		context.Background(),
		&larkcore.ApiReq{HttpMethod: http.MethodPut, ApiPath: feishuCotAPIPath},
	)
	if err != nil {
		srv.Close()
		t.Fatal(err)
	}
	srv.Close()
	s := newLiveCotStreamer(ch, "chat")
	s.Stage(context.Background(), bus.StreamStage{Round: 1})
	<-s.done
	if s.fallback == nil {
		t.Fatal("dial failure did not select configured fallback")
	}
	_ = s.CloseTurn(context.Background(), "stopped")
}

func TestLiveCotHTTPReceiptAndFallback(t *testing.T) {
	for _, tc := range []struct {
		name, body, mode      string
		status                int
		fallback, invalidated bool
	}{
		{"success status rejection", `{"code":999}`, "", 200, true, false},
		{"client rejection", `{"code":99991663}`, "", 400, true, true},
		{"messages only", `{"code":999}`, "messages", 400, false, false},
		{"server rejection unknown", `{"code":999}`, "", 500, false, false},
		{"client success unknown", `{"code":0}`, "", 400, false, false},
		{"client missing code unknown", `{}`, "", 400, false, false},
		{"success missing code unknown", `{}`, "", 200, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if strings.Contains(r.URL.Path, "tenant_access_token") {
					_, _ = io.WriteString(w, `{"code":0,"tenant_access_token":"token","expire":7200}`)
					return
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			ch := newTestFeishuChannel(t, srv.URL, &config.FeishuSettings{LiveFallback: tc.mode})
			_ = ch.tokenCache.Set(context.Background(), "sentinel", "cached", time.Hour)
			s := newLiveCotStreamer(ch, "chat")
			s.Stage(context.Background(), bus.StreamStage{Round: 1})
			<-s.done
			if (s.fallback != nil) != tc.fallback {
				t.Fatalf("fallback=%v, want %v", s.fallback != nil, tc.fallback)
			}
			value, _ := ch.tokenCache.Get(context.Background(), "sentinel")
			if (value == "") != tc.invalidated {
				t.Fatalf("token invalidated=%v, want %v", value == "", tc.invalidated)
			}
			_ = s.CloseTurn(context.Background(), "stopped")
		})
	}
}

func TestLiveCotCompleteExceptionRequiresSuccessfulHTTP(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusBadRequest, http.StatusInternalServerError} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if strings.Contains(r.URL.Path, "tenant_access_token") {
					_, _ = io.WriteString(w, `{"code":0,"tenant_access_token":"token","expire":7200}`)
					return
				}
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"code":10001,"msg":"ext=CompleteCOT: already in terminal status"}`)
			}))
			defer srv.Close()
			ch := newTestFeishuChannel(t, srv.URL, nil)
			_, err := ch.cotRequest(
				context.Background(),
				&larkcore.ApiReq{HttpMethod: http.MethodPost, ApiPath: feishuCotAPIPath + "/complete/id"},
			)
			var rejection *cotRejectedError
			if status == http.StatusOK && err != nil ||
				status == http.StatusBadRequest && !errors.As(err, &rejection) ||
				status == http.StatusInternalServerError && !errors.Is(err, channels.ErrOutcomeUnknown) {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestLiveCotFinalizeCancellationClosesStopped(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	terminal := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "tenant_access_token"):
			_, _ = io.WriteString(w, `{"code":0,"tenant_access_token":"token","expire":7200}`)
		case r.Method == http.MethodPost && r.URL.Path == feishuCotAPIPath:
			close(entered)
			<-release
			_, _ = io.WriteString(w, `{"code":0,"data":{"cot_id":"cot","message_id":"message"}}`)
		case r.Method == http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), "RUN_FINISHED") {
				terminal <- string(body)
			}
			_, _ = io.WriteString(w, `{"code":0}`)
		default:
			_, _ = io.WriteString(w, `{"code":0}`)
		}
	}))
	defer srv.Close()
	ch := newTestFeishuChannel(t, srv.URL, nil)
	s := newLiveCotStreamer(ch, "chat")
	s.Stage(context.Background(), bus.StreamStage{Round: 1})
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- s.Finalize(ctx, "answer") }()
	<-s.stop
	cancel()
	close(release)
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("finalize error = %v", err)
	}
	select {
	case body := <-terminal:
		if !strings.Contains(body, "interrupted") {
			t.Fatalf("terminal event = %s", body)
		}
	default:
		t.Fatal("missing terminal event")
	}
}
