// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"context"
	"errors"
	"reflect"

	"github.com/centrifugal/centrifuge"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/revocation"
)

func revocationSettings(cfg *config.Config) map[revocation.Kind]configtypes.Revocation {
	return map[revocation.Kind]configtypes.Revocation{revocation.Block: cfg.UserBlock, revocation.Token: cfg.TokenRevoke, revocation.Invalidate: cfg.UserTokensInvalidate}
}
func (a *App) configureRevocation() error {
	cfg := a.container.ConfigRef()
	stores := map[revocation.Kind]revocation.Store{}
	postgresReady := false
	for k, setting := range revocationSettings(cfg) {
		if !setting.Active() {
			continue
		}
		var store revocation.Store
		var err error
		switch setting.StorageType {
		case "redis":
			store, err = revocation.NewRedis(setting.Redis, k)
		case "database":
			pool := a.database.Primary()
			if !postgresReady {
				if err := revocation.InitPostgresSchema(a.lifecycle.Context(), pool); err != nil {
					return err
				}
				postgresReady = true
			}
			store = revocation.UsePostgres(pool, k)
		}
		if err != nil {
			return err
		}
		stores[k] = store
		if setting.StorageType == "redis" && store != nil {
			a.lifecycle.OnStop(string(k)+" rule storage", func(context.Context) error { store.Close(); return nil })
		}
	}
	if len(stores) == 0 {
		return nil
	}
	m := revocation.New(a.node, stores, a.clientHandler.ApplyAccessChange)
	if err := m.Load(a.lifecycle.Context()); err != nil {
		return err
	}
	a.revocation = m
	a.clientHandler.SetRevocation(m)
	a.survey.Register(revocation.Op, func(_ *centrifuge.Node, data []byte) centrifuge.SurveyReply { return m.Handle(data) })
	a.httpAPIExecutor.SetRevocation(m)
	a.grpcAPIExecutor.SetRevocation(m)
	a.consumingAPIExecutor.SetRevocation(m)
	return nil
}
func checkRevocationReload(old, next *config.Config) error {
	oldSettings := revocationSettings(old)
	for k, b := range revocationSettings(next) {
		a := oldSettings[k]
		if !a.Active() && !b.Active() {
			continue
		}
		if !reflect.DeepEqual(a, b) || a.StorageType == "database" && !old.Database.Equal(next.Database) {
			return errors.New("access revocation storage changed and requires a restart")
		}
	}
	return nil
}
