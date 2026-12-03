// Copyright 2026 The Cedrazeka Authors. See NOTICE.

//go:build !cgo && !ios

package processstats

import (
	"os"
	"testing"
	"time"
)

func TestDarwinProcessRead(t *testing.T) {
	sampler := New()
	now := time.Now()
	sampler.now = func() time.Time { return now }
	if data := sampler.NodeData(); data != nil {
		t.Fatalf("first read returned a sample: %x", data)
	}
	now = now.Add(time.Second)
	cpu, rss, ok := Decode(sampler.NodeData())
	if !ok || !validCPU(cpu) || rss <= 0 || rss%int64(os.Getpagesize()) != 0 {
		t.Fatalf("expected a real, page-aligned RSS in bytes, got cpu=%v rss=%d available=%v", cpu, rss, ok)
	}
}

func BenchmarkDarwinProcessRead(b *testing.B) {
	read := newProcessReader()
	b.ReportAllocs()
	for b.Loop() {
		if _, _, ok := read(); !ok {
			b.Fatal("process metrics unavailable")
		}
	}
}
