// Copyright 2026 The Cedrazeka Authors. See NOTICE.

// Package processstats samples CPU and RSS for the node control heartbeat.
package processstats

import (
	"encoding/binary"
	"math"
	"sync"
	"time"
)

const (
	// Targeted node-discovery replies can run between periodic heartbeats.
	minSampleInterval = time.Second
	dataPrefix        = "cedrazeka/process/v1\x00"
	dataSize          = len(dataPrefix) + 2*8
)

// Sampler reads the current process and calculates CPU use between samples.
type Sampler struct {
	mu          sync.Mutex
	now         func() time.Time
	read        func() (cpuSeconds float64, rssBytes int64, ok bool)
	lastAt      time.Time
	lastCPU     float64
	hasBaseline bool
	cached      []byte
}

// New creates a sampler for the current process.
func New() *Sampler {
	return &Sampler{
		now:  time.Now,
		read: newProcessReader(),
	}
}

// NodeData returns immutable heartbeat data. The first call establishes a
// baseline and returns nil. Unsupported reads and counter resets clear the
// last reported sample.
func (s *Sampler) NodeData() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	elapsed := now.Sub(s.lastAt)
	if !s.lastAt.IsZero() && elapsed >= 0 && elapsed < minSampleInterval {
		return s.cached
	}

	cpu, rss, ok := s.read()
	available := ok && validCPU(cpu) && rss > 0
	s.cached = nil
	if available && s.hasBaseline && elapsed > 0 && cpu >= s.lastCPU {
		// 100% is one CPU core of process time per unit of elapsed time.
		percent := 100 * ((cpu - s.lastCPU) / elapsed.Seconds())
		if validCPU(percent) {
			s.cached = make([]byte, len(dataPrefix), dataSize)
			copy(s.cached, dataPrefix)
			s.cached = binary.LittleEndian.AppendUint64(s.cached, math.Float64bits(percent))
			s.cached = binary.LittleEndian.AppendUint64(s.cached, uint64(rss))
		}
	}
	s.lastAt = now
	s.lastCPU = cpu
	s.hasBaseline = available
	return s.cached
}

// Decode reads a valid process sample from a node control heartbeat. Data
// carried by older nodes and unrelated extensions has no process sample.
func Decode(data []byte) (cpuPercent float64, rssBytes int64, ok bool) {
	if len(data) != dataSize || string(data[:len(dataPrefix)]) != dataPrefix {
		return 0, 0, false
	}
	cpu := math.Float64frombits(binary.LittleEndian.Uint64(data[len(dataPrefix):]))
	rss := int64(binary.LittleEndian.Uint64(data[len(dataPrefix)+8:]))
	if !validCPU(cpu) || rss <= 0 {
		return 0, 0, false
	}
	return cpu, rss, true
}

func validCPU(cpu float64) bool {
	return cpu >= 0 && !math.IsInf(cpu, 1)
}
