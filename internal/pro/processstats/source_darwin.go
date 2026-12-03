// Copyright 2026 The Cedrazeka Authors. See NOTICE.

//go:build !cgo && !ios

package processstats

import (
	"context"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const rssReadTimeout = 100 * time.Millisecond

func newProcessReader() func() (float64, int64, bool) {
	pid := strconv.Itoa(os.Getpid())
	return func() (float64, int64, bool) {
		var usage unix.Rusage
		if err := unix.Getrusage(unix.RUSAGE_SELF, &usage); err != nil {
			return 0, 0, false
		}

		// Darwin's getrusage reports peak RSS. The bundled ps reports
		// current residency in 1024-byte units without requiring cgo.
		ctx, cancel := context.WithTimeout(context.Background(), rssReadTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/bin/ps", "-o", "rss=", "-p", pid) //nolint:gosec // The argument is this process's numeric PID.
		cmd.Env = []string{"LC_ALL=C"}
		out, err := cmd.Output()
		if err != nil {
			return 0, 0, false
		}
		rssKiB, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
		if err != nil || rssKiB <= 0 || rssKiB > math.MaxInt64/1024 {
			return 0, 0, false
		}
		cpu := time.Duration(usage.Utime.Nano() + usage.Stime.Nano()).Seconds()
		return cpu, rssKiB * 1024, true
	}
}
