// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"context"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/analytics"
)

func (a *App) setupAnalytics() error {
	cfg := a.cfg.ClickHouseAnalytics
	if !cfg.Enabled {
		return nil
	}
	kinds := cfg.Export.EnabledKinds()
	if len(kinds) == 0 && cfg.Snapshots.Enabled {
		return nil
	} // Snapshot storage owns this pool.
	store, err := analytics.Open(a.lifecycle.Context(), cfg)
	if err != nil {
		return a.fatal(err, "error initializing ClickHouse analytics")
	}
	a.lifecycle.OnStop("ClickHouse analytics storage", func(context.Context) error { return store.Close() })
	if len(kinds) == 0 {
		return nil
	}
	a.analyticsReader = store
	a.analyticsProjector, err = analytics.NewProjector(cfg, func(channel string) string {
		ns, _ := a.container.OperationNamespace(channel)
		return ns
	}, a.container.RPCNamespace)
	if err != nil {
		return a.fatal(err, "error configuring analytics projection")
	}
	metrics, err := analytics.NewMetrics(a.metricsRegistry, a.cfg.Prometheus.NativeHistograms)
	if err != nil {
		return a.fatal(err, "error registering analytics metrics")
	}
	a.analyticsExporter = analytics.NewExporter(cfg.Export, store, metrics)
	a.lifecycle.OnStop("ClickHouse analytics flush", func(ctx context.Context) error {
		// Leave time for cancellation, drop accounting and closing the native pool
		// before the lifecycle's outer watchdog marks the stop step as hung.
		if deadline, ok := ctx.Deadline(); ok {
			margin := min(20*time.Millisecond, time.Until(deadline)/10)
			if margin > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithDeadline(ctx, deadline.Add(-margin))
				defer cancel()
			}
		}
		return a.analyticsExporter.Shutdown(ctx)
	})
	return nil
}
