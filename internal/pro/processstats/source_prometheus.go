// Copyright 2026 The Cedrazeka Authors. See NOTICE.

//go:build !darwin || cgo || ios

package processstats

import (
	"math"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
)

func newProcessReader() func() (float64, int64, bool) {
	// Gather only process metrics, independently of the Prometheus endpoint.
	registry := prometheus.NewRegistry()
	registry.MustRegister(collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return func() (float64, int64, bool) {
		return readProcess(registry)
	}
}

func readProcess(gatherer prometheus.Gatherer) (float64, int64, bool) {
	families, err := gatherer.Gather()
	if err != nil {
		return 0, 0, false
	}
	cpu, rss := -1.0, 0.0
	for _, family := range families {
		records := family.GetMetric()
		if len(records) != 1 {
			continue
		}
		switch family.GetName() {
		case "process_cpu_seconds_total":
			if counter := records[0].GetCounter(); counter != nil {
				cpu = counter.GetValue()
			}
		case "process_resident_memory_bytes":
			rss = records[0].GetGauge().GetValue()
		}
	}
	if !validCPU(cpu) || !(rss > 0 && rss < 1<<63) || math.Trunc(rss) != rss {
		return 0, 0, false
	}
	return cpu, int64(rss), true
}
