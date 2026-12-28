//go:build !windows

package deltachat

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeFakeRPCServer writes a shell script that behaves like a minimal
// deltachat-rpc-server: it records its pid in DC_ACCOUNTS_PATH and answers
// "ping" requests until stdin closes.
func writeFakeRPCServer(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "fake-rpc-server.sh")
	script := `#!/bin/sh
printf '%s\n' $$ > "$DC_ACCOUNTS_PATH/pid"
while IFS= read -r line; do
	case "$line" in
	*'"method":"ping"'*)
		id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
		printf '{"jsonrpc":"2.0","id":%s,"result":"pong"}\n' "$id"
		;;
	esac
done
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func readPIDFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil && len(data) > 0 {
			pid := 0
			for _, ch := range string(data) {
				if ch < '0' || ch > '9' {
					break
				}
				pid = pid*10 + int(ch-'0')
			}
			if pid > 0 {
				return pid
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out reading pid file %s", path)
	return 0
}

func waitProcessGone(t *testing.T, pid int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !unixProcessAlive(pid) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("process %d still alive after %s", pid, timeout)
}

func TestRPCCloseTerminatesProcess(t *testing.T) {
	dir := t.TempDir()
	server := writeFakeRPCServer(t, dir)
	dataDir := t.TempDir()

	c, err := startRPC(server, dataDir)
	if err != nil {
		t.Fatalf("startRPC: %v", err)
	}
	pid := readPIDFile(t, filepath.Join(dataDir, "pid"))

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := c.call(ctx, "ping"); err != nil {
		t.Fatalf("ping: %v", err)
	}

	c.close()
	waitProcessGone(t, pid, 3*time.Second)
}

func TestRPCRequestCancelDoesNotKillServer(t *testing.T) {
	dir := t.TempDir()
	server := writeFakeRPCServer(t, dir)
	dataDir := t.TempDir()

	c, err := startRPC(server, dataDir)
	if err != nil {
		t.Fatalf("startRPC: %v", err)
	}
	defer c.close()
	pid := readPIDFile(t, filepath.Join(dataDir, "pid"))

	// A per-request context cancellation must only fail that call; the
	// long-lived server process must survive.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.call(canceledCtx, "ping"); err == nil {
		t.Fatal("expected canceled request to fail")
	}

	time.Sleep(100 * time.Millisecond)
	if !unixProcessAlive(pid) {
		t.Fatal("server process died after request context cancellation")
	}

	ctx, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	if _, err := c.call(ctx, "ping"); err != nil {
		t.Fatalf("ping after canceled request: %v", err)
	}
}

func TestRPCCallAfterCloseErrors(t *testing.T) {
	dir := t.TempDir()
	server := writeFakeRPCServer(t, dir)
	dataDir := t.TempDir()

	c, err := startRPC(server, dataDir)
	if err != nil {
		t.Fatalf("startRPC: %v", err)
	}
	c.close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := c.call(ctx, "ping"); err == nil {
		t.Fatal("expected call after close to fail")
	}
}

func TestRPCCloseNilCancelSafe(t *testing.T) {
	reqR, reqW := io.Pipe()
	respR, respW := io.Pipe()
	c := &rpcClient{
		stdin:   reqW,
		stdout:  respR,
		pending: make(map[uint64]chan rpcResponse),
	}
	go c.readLoop()
	go func() {
		scanner := bufio.NewScanner(reqR)
		for scanner.Scan() {
			var req rpcRequest
			if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
				continue
			}
			_, _ = respW.Write([]byte(`{"jsonrpc":"2.0","id":` + itoa(req.ID) + `,"result":"pong"}` + "\n"))
		}
	}()
	defer func() { _ = respW.Close() }()

	// Must not panic even though cancel was never set (test-constructed client).
	c.close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := c.call(ctx, "ping"); err == nil {
		t.Fatal("expected call after close to fail")
	}
}
