// Copyright 2026 The Cedrazeka Authors. See NOTICE.

package processstats

import (
	"encoding/binary"
	"math"
	"sync"
	"testing"
	"time"
)

func TestSampler(t *testing.T) {
	now := time.Now()
	sampler := &Sampler{now: func() time.Time { return now }}
	tests := []struct {
		name        string
		elapsed     time.Duration
		cpu         float64
		rss         int64
		available   bool
		wantRead    bool
		wantSample  bool
		wantPercent float64
		wantRSS     int64
	}{
		{name: "baseline", cpu: 1, rss: 512, available: true, wantRead: true},
		{name: "early discovery reply", elapsed: 10 * time.Millisecond},
		{name: "more than one core", elapsed: 1990 * time.Millisecond, cpu: 4, rss: 1024, available: true, wantRead: true, wantSample: true, wantPercent: 150, wantRSS: 1024},
		{name: "reuse whole sample", elapsed: 50 * time.Millisecond, wantSample: true, wantPercent: 150, wantRSS: 1024},
		{name: "idle CPU", elapsed: 1950 * time.Millisecond, cpu: 4, rss: 512, available: true, wantRead: true, wantSample: true, wantRSS: 512},
		{name: "missing read clears previous result", elapsed: time.Second, wantRead: true},
		{name: "new baseline", elapsed: time.Second, cpu: 5, rss: 512, available: true, wantRead: true},
		{name: "counter reset", elapsed: time.Second, cpu: 1, rss: 512, available: true, wantRead: true},
		{name: "after reset", elapsed: time.Second, cpu: 1.5, rss: 512, available: true, wantRead: true, wantSample: true, wantPercent: 50, wantRSS: 512},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now = now.Add(tt.elapsed)
			read := false
			sampler.read = func() (float64, int64, bool) {
				read = true
				return tt.cpu, tt.rss, tt.available
			}
			data := sampler.NodeData()
			cpu, rss, ok := Decode(data)
			if read != tt.wantRead || ok != tt.wantSample || cpu != tt.wantPercent || rss != tt.wantRSS {
				t.Fatalf("read=%v and decoded sample=(%v, %d, %v)", read, cpu, rss, ok)
			}
			if !tt.wantSample && data != nil {
				t.Fatalf("unexpected unavailable heartbeat data %x", data)
			}
		})
	}
}

func TestSamplerConcurrentDiscoveries(t *testing.T) {
	now := time.Now()
	reads := 0
	sampler := &Sampler{
		now: func() time.Time { return now },
		read: func() (float64, int64, bool) {
			reads++
			return float64(reads), 4096, true
		},
	}
	sampler.NodeData()
	now = now.Add(time.Second)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			cpu, rss, ok := Decode(sampler.NodeData())
			if !ok || cpu != 100 || rss != 4096 {
				t.Errorf("decoded sample=(%v, %d, %v)", cpu, rss, ok)
			}
		})
	}
	wg.Wait()
	if reads != 2 {
		t.Fatalf("made %d reads, want 2", reads)
	}
}

func FuzzDecode(f *testing.F) {
	f.Add([]byte(nil))
	f.Add([]byte("arbitrary extension data"))
	for _, cpu := range []float64{0, 100, -1, math.NaN(), math.Inf(1)} {
		for _, rss := range []uint64{0, 4096, 1 << 63} {
			data := binary.LittleEndian.AppendUint64([]byte(dataPrefix), math.Float64bits(cpu))
			f.Add(binary.LittleEndian.AppendUint64(data, rss))
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		cpu, rss, ok := Decode(data)
		if !ok {
			if cpu != 0 || rss != 0 {
				t.Fatalf("invalid sample returned inconsistent values: %v, %d", cpu, rss)
			}
			return
		}
		if len(data) != dataSize || cpu < 0 || math.IsNaN(cpu) || math.IsInf(cpu, 0) || rss <= 0 {
			t.Fatalf("decoder accepted invalid sample: %x => %v, %d", data, cpu, rss)
		}
	})
}
