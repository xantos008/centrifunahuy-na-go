// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"context"

	"github.com/xantos008/centrifunahuy-na-go/internal/database"
)

func (a *App) setupDatabase() error {
	if !a.cfg.Database.Enabled {
		return nil
	}
	pools, err := database.Open(a.lifecycle.Context(), a.cfg.Database.PostgreSQL)
	if err != nil {
		return a.fatal(err, "error initializing shared PostgreSQL storage")
	}
	metrics := pools.Metrics()
	if err := a.metricsRegistry.Register(metrics); err != nil {
		pools.Close()
		return a.fatal(err, "error registering shared PostgreSQL pool metrics")
	}
	a.lifecycle.OnStop("shared PostgreSQL storage", func(context.Context) error {
		a.metricsRegistry.Unregister(metrics)
		pools.Close()
		return nil
	})
	a.database = pools
	return nil
}
