// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.
//go:build benchmark

// Command redis-broadcast generates fixed-rate HTTP traffic for a local Redis-backed server.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	maxChannels   = 1000
	inFlightLimit = 32
)

type broadcastResponse struct {
	Error  json.RawMessage
	Result struct {
		Responses []struct {
			Error  json.RawMessage
			Result *struct {
				Offset uint64
				Epoch  string
			}
		}
	}
}

type requestSample struct {
	finished       time.Time
	rtt, scheduled time.Duration
	err            error
}

type traffic struct {
	client        *http.Client
	baseURL       string
	key           string
	body          []byte
	payload       string
	channelCount  int
	history       bool
	freshChannels bool
}

type trial struct {
	OfferedRequests          int     `json:"offered_requests"`
	SuccessfulRequests       int     `json:"successful_requests"`
	SuccessfulPublications   int     `json:"successful_publications"`
	PublicationsWithinWindow int     `json:"publications_within_window"`
	DurationSeconds          float64 `json:"duration_s"`
	PublicationsPerSecond    float64 `json:"publication_per_s_including_drain"`
	ServerCores              float64 `json:"server_cores"`
	RedisCores               float64 `json:"redis_cores"`
	ServerRSSKiB             int64   `json:"server_rss_end_kib"`
	ServerHeapBytes          float64 `json:"server_heap_end_bytes"`
	BytesPerPublication      float64 `json:"server_alloc_bytes_per_publication"`
	AllocsPerPublication     float64 `json:"server_allocs_per_publication"`
	RTTP50                   float64 `json:"http_p50_ms"`
	RTTP99                   float64 `json:"http_p99_ms"`
	ScheduledP50             float64 `json:"scheduled_p50_ms"`
	ScheduledP99             float64 `json:"scheduled_p99_ms"`
	Errors                   int     `json:"errors"`
	Dropped                  int     `json:"dropped"`
	WarmErrors               int     `json:"warm_errors"`
	WarmDropped              int     `json:"warm_dropped"`
	FirstError               string  `json:"first_error"`
}

type processSample struct {
	cpuSeconds float64
	rssKiB     int64
}

type memorySample struct {
	bytes, allocations, heap float64
}

func broadcastBody(channelCount int, payload string, requestNumber int) ([]byte, error) {
	prefix := "bench-"
	if requestNumber != 0 {
		prefix = fmt.Sprintf("bench-%06d-", requestNumber)
	}
	names := make([]string, channelCount)
	for i := range names {
		names[i] = fmt.Sprintf("%s%04d", prefix, i)
	}
	return json.Marshal(struct {
		Channels []string `json:"channels"`
		Data     string   `json:"data"`
	}{names, payload})
}

func (work traffic) send(ctx context.Context, due time.Time, requestNumber int) requestSample {
	body := work.body
	if work.freshChannels {
		var err error
		body, err = broadcastBody(work.channelCount, work.payload, requestNumber)
		if err != nil {
			return requestSample{err: err}
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, work.baseURL+"/api/broadcast", bytes.NewReader(body))
	if err != nil {
		return requestSample{err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", work.key)
	start := time.Now()
	resp, err := work.client.Do(req)
	if err != nil {
		return requestSample{err: err}
	}
	data, readErr := io.ReadAll(resp.Body)
	closeErr := resp.Body.Close()
	finish := time.Now()
	sample := requestSample{finished: finish, rtt: finish.Sub(start), scheduled: finish.Sub(due), err: errors.Join(readErr, closeErr)}
	if sample.err != nil {
		return sample
	}
	if resp.StatusCode != http.StatusOK {
		sample.err = fmt.Errorf("HTTP %d: %.200s", resp.StatusCode, data)
		return sample
	}
	var reply broadcastResponse
	if err := json.Unmarshal(data, &reply); err != nil {
		sample.err = err
		return sample
	}
	if hasError(reply.Error) || len(reply.Result.Responses) != work.channelCount {
		sample.err = fmt.Errorf("broadcast error %s, expected %d responses and received %d", reply.Error, work.channelCount, len(reply.Result.Responses))
		return sample
	}
	for i, entry := range reply.Result.Responses {
		if hasError(entry.Error) || entry.Result == nil {
			sample.err = fmt.Errorf("channel %d failed with %s", i, entry.Error)
			return sample
		}
		if work.history && (entry.Result.Offset == 0 || entry.Result.Epoch == "") {
			sample.err = fmt.Errorf("channel %d has no history position", i)
			return sample
		}
		if work.freshChannels && entry.Result.Offset != 1 {
			sample.err = fmt.Errorf("fresh channel %d returned history offset %d, want 1", i, entry.Result.Offset)
			return sample
		}
	}
	return sample
}

func hasError(data []byte) bool {
	return len(data) != 0 && !bytes.Equal(data, []byte("null"))
}

func (work traffic) run(ctx context.Context, rate, seconds, firstRequest int) ([]requestSample, time.Time, time.Duration, int) {
	total := seconds * rate
	samples := make(chan requestSample, total)
	inFlight := make(chan struct{}, inFlightLimit)
	start := time.Now()
	dropped := 0
	for i := range total {
		due := start.Add(time.Duration(i+1) * time.Second / time.Duration(rate))
		time.Sleep(time.Until(due))
		select {
		case inFlight <- struct{}{}:
			go func() {
				sample := work.send(ctx, due, firstRequest+i)
				<-inFlight
				samples <- sample
			}()
		default:
			dropped++
		}
	}
	all := make([]requestSample, 0, total-dropped)
	for range total - dropped {
		all = append(all, <-samples)
	}
	return all, start.Add(time.Duration(seconds) * time.Second), time.Since(start), dropped
}

func processStats(ctx context.Context, pid int) (processSample, error) {
	// The fixture supplies a numeric child-process PID and runs ps without a shell.
	out, err := exec.CommandContext(ctx, "/bin/ps", "-o", "time=,rss=", "-p", strconv.Itoa(pid)).Output() //nolint:gosec
	if err != nil {
		return processSample{}, fmt.Errorf("read process %d: %w", pid, err)
	}
	parts := strings.Fields(string(out))
	if len(parts) != 2 {
		return processSample{}, fmt.Errorf("unexpected ps output for %d: %q", pid, out)
	}
	dayPart, clockPart, hasDays := strings.Cut(parts[0], "-")
	var days float64
	if hasDays {
		days, err = strconv.ParseFloat(dayPart, 64)
		if err != nil {
			return processSample{}, err
		}
	} else {
		clockPart = dayPart
	}
	var seconds float64
	for component := range strings.SplitSeq(clockPart, ":") {
		value, err := strconv.ParseFloat(component, 64)
		if err != nil {
			return processSample{}, err
		}
		seconds = seconds*60 + value
	}
	rss, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return processSample{}, err
	}
	return processSample{cpuSeconds: days*86400 + seconds, rssKiB: rss}, nil
}

func (work traffic) memoryStats(ctx context.Context) (memorySample, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, work.baseURL+"/metrics", nil)
	if err != nil {
		return memorySample{}, err
	}
	resp, err := work.client.Do(req)
	if err != nil {
		return memorySample{}, err
	}
	data, readErr := io.ReadAll(resp.Body)
	if err := errors.Join(readErr, resp.Body.Close()); err != nil {
		return memorySample{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return memorySample{}, fmt.Errorf("metrics HTTP %d", resp.StatusCode)
	}
	values := make(map[string]float64, 3)
	for line := range strings.SplitSeq(string(data), "\n") {
		name, value, _ := strings.Cut(line, " ")
		switch name {
		case "go_memstats_alloc_bytes_total", "go_memstats_mallocs_total", "go_memstats_heap_alloc_bytes":
			number, err := strconv.ParseFloat(value, 64)
			if err != nil {
				return memorySample{}, err
			}
			values[name] = number
		}
	}
	if len(values) != 3 {
		return memorySample{}, fmt.Errorf("metrics returned %d of 3 required Go memory counters and gauges", len(values))
	}
	return memorySample{
		bytes:       values["go_memstats_alloc_bytes_total"],
		allocations: values["go_memstats_mallocs_total"],
		heap:        values["go_memstats_heap_alloc_bytes"],
	}, nil
}

func percentiles(samples []time.Duration) (float64, float64) {
	if len(samples) == 0 {
		return 0, 0
	}
	slices.Sort(samples)
	ms := func(p int) float64 {
		return float64(samples[(len(samples)*p+99)/100-1]) / float64(time.Millisecond)
	}
	return ms(50), ms(99)
}

func (work traffic) measure(ctx context.Context, rate, warm, seconds, pid, redisPID int) (trial, error) {
	var stats trial
	warmSamples, _, _, warmDropped := work.run(ctx, rate, warm, 1)
	stats.WarmDropped = warmDropped
	for _, sample := range warmSamples {
		if sample.err != nil {
			stats.WarmErrors++
			if stats.FirstError == "" {
				stats.FirstError = sample.err.Error()
			}
		}
	}
	before, err := work.memoryStats(ctx)
	if err != nil {
		return stats, err
	}
	redisBefore, err := processStats(ctx, redisPID)
	if err != nil {
		return stats, err
	}
	serverBefore, err := processStats(ctx, pid)
	if err != nil {
		return stats, err
	}
	cpuStart := time.Now()
	samples, deadline, elapsed, dropped := work.run(ctx, rate, seconds, rate*warm+1)
	serverAfter, err := processStats(ctx, pid)
	if err != nil {
		return stats, err
	}
	cpuElapsed := time.Since(cpuStart).Seconds()
	redisAfter, err := processStats(ctx, redisPID)
	if err != nil {
		return stats, err
	}
	after, err := work.memoryStats(ctx)
	if err != nil {
		return stats, err
	}

	stats.OfferedRequests = rate * seconds
	stats.Dropped = dropped
	stats.DurationSeconds = elapsed.Seconds()
	rtt := make([]time.Duration, 0, len(samples))
	scheduled := make([]time.Duration, 0, len(samples))
	for _, sample := range samples {
		if sample.err != nil {
			stats.Errors++
			if stats.FirstError == "" {
				stats.FirstError = sample.err.Error()
			}
			continue
		}
		if !sample.finished.After(deadline) {
			stats.PublicationsWithinWindow += work.channelCount
		}
		rtt = append(rtt, sample.rtt)
		scheduled = append(scheduled, sample.scheduled)
	}
	stats.SuccessfulRequests = len(rtt)
	stats.SuccessfulPublications = len(rtt) * work.channelCount
	if stats.SuccessfulPublications > 0 {
		count := float64(stats.SuccessfulPublications)
		stats.BytesPerPublication = (after.bytes - before.bytes) / count
		stats.AllocsPerPublication = (after.allocations - before.allocations) / count
		stats.PublicationsPerSecond = count / elapsed.Seconds()
	}
	stats.ServerCores = (serverAfter.cpuSeconds - serverBefore.cpuSeconds) / cpuElapsed
	stats.RedisCores = (redisAfter.cpuSeconds - redisBefore.cpuSeconds) / cpuElapsed
	stats.ServerRSSKiB = serverAfter.rssKiB
	stats.ServerHeapBytes = after.heap
	stats.RTTP50, stats.RTTP99 = percentiles(rtt)
	stats.ScheduledP50, stats.ScheduledP99 = percentiles(scheduled)
	return stats, nil
}

func run() error {
	port := flag.Int("port", 0, "local fixture HTTP port")
	rate := flag.Int("rate", 100, "broadcast requests per second")
	warm := flag.Int("warm", 2, "warm-up in seconds")
	seconds := flag.Int("seconds", 6, "trial in seconds of scheduled requests")
	payloadBytes := flag.Int("bytes", 256, "length of the encoded JSON string in bytes")
	channelCount := flag.Int("channels", maxChannels, "channels per broadcast")
	history := flag.Bool("history", false, "require nonempty history position acknowledgements")
	freshChannels := flag.Bool("fresh-channels", false, "use new channels per request and require history offsets of 1")
	pid := flag.Int("pid", 0, "server PID")
	redisPID := flag.Int("redis-pid", 0, "Redis PID")
	flag.Parse()
	key := os.Getenv("BENCHMARK_HTTP_KEY")
	if *rate < 1 || *rate > 1000 || *warm < 0 || *warm > 60 || *seconds < 1 || *seconds > 60 ||
		*channelCount < 1 || *channelCount > maxChannels || (*freshChannels && !*history) ||
		*payloadBytes < 2 || *payloadBytes > 1<<20 || *pid < 1 || *redisPID < 1 || *port < 1 || *port > 65535 || key == "" {
		return errors.New("invalid fixture parameters; launch through run.py")
	}
	payload := strings.Repeat("x", *payloadBytes-2)
	var body []byte
	if !*freshChannels {
		var err error
		body, err = broadcastBody(*channelCount, payload, 0)
		if err != nil {
			return err
		}
	}
	client := &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{
		MaxIdleConnsPerHost: inFlightLimit,
		MaxConnsPerHost:     inFlightLimit,
	}}
	defer client.CloseIdleConnections()
	work := traffic{
		client:        client,
		baseURL:       fmt.Sprintf("http://127.0.0.1:%d", *port),
		key:           key,
		body:          body,
		payload:       payload,
		channelCount:  *channelCount,
		history:       *history,
		freshChannels: *freshChannels,
	}
	stats, err := work.measure(context.Background(), *rate, *warm, *seconds, *pid, *redisPID)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(stats)
}

func main() {
	if err := run(); err != nil {
		slog.Error("Redis broadcast benchmark failed", "error", err)
		os.Exit(1)
	}
}
