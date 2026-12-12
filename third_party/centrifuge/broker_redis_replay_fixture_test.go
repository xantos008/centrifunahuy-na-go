//go:build redis_history_replay

// Copyright (c) 2026 The Cedrazeka Authors. See LICENSE.

package centrifuge

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func startHistoryReplayRedis(t *testing.T) *RedisShard {
	t.Helper()
	// Keep the socket path short enough for sun_path even on macOS.
	dir, err := os.MkdirTemp("/tmp", "history-replay-")
	if err != nil {
		t.Fatalf("create private Redis fixture directory: %v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Errorf("remove Redis fixture directory %q: %v", dir, err)
		}
	})
	socket := filepath.Join(dir, "redis.sock")
	cmd := exec.Command("redis-server",
		"--port", "0", "--unixsocket", socket, "--unixsocketperm", "700",
		"--dir", dir, "--save", "", "--appendonly", "no",
		"--slowlog-log-slower-than", "-1",
	)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatalf("start private redis-server from PATH: %v", err)
	}
	t.Cleanup(func() {
		killErr := cmd.Process.Kill()
		waitErr := cmd.Wait()
		if killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
			t.Errorf("stop private redis-server: %v", killErr)
		}
		// A successful Kill makes Wait report the expected nonzero exit status.
		if killErr != nil && waitErr != nil {
			t.Errorf("wait for private redis-server: %v", waitErr)
		}
		if t.Failed() {
			t.Logf("private redis-server output:\n%s", output.String())
		}
	})

	readyCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	var dialer net.Dialer
	for {
		conn, err := dialer.DialContext(readyCtx, "unix", socket)
		if err == nil {
			if err := conn.Close(); err != nil {
				t.Fatalf("close Redis readiness probe: %v", err)
			}
			break
		}
		select {
		case <-readyCtx.Done():
			t.Fatalf("wait for private Redis socket %q: %v (last dial: %v)", socket, readyCtx.Err(), err)
		case <-ticker.C:
		}
	}
	shard, err := NewRedisShard(nil, RedisShardConfig{Address: "unix://" + socket})
	if err != nil {
		t.Fatalf("open private Redis shard at %q: %v", socket, err)
	}
	t.Cleanup(shard.Close)
	return shard
}
