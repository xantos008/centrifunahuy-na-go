// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"errors"
	"reflect"

	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/userstatus"
)

func (a *App) configureUserStatus() error {
	cfg := a.container.ConfigRef()
	if !cfg.UserStatus.Enabled {
		return nil
	}
	store, err := userstatus.New(cfg.UserStatusRedis(), cfg.UserStatus.ExpireInterval.ToDuration())
	if err != nil {
		return err
	}
	a.lifecycle.OnStop("user status store", store.Close)
	a.httpAPIExecutor.SetUserStatusStore(store)
	a.grpcAPIExecutor.SetUserStatusStore(store)
	a.consumingAPIExecutor.SetUserStatusStore(store)
	if !a.lifecycle.Go("user status online updates", a.clientHandler.SetupUserStatus(store)) {
		return errShutdownDuringStart
	}
	return nil
}

func checkUserStatusReload(old, next *config.Config) error {
	if !old.UserStatus.Enabled && !next.UserStatus.Enabled {
		return nil
	}
	if old.UserStatus.Enabled != next.UserStatus.Enabled ||
		old.UserStatus.ExpireInterval != next.UserStatus.ExpireInterval ||
		!reflect.DeepEqual(old.UserStatusRedis(), next.UserStatusRedis()) {
		return errors.New("user status storage settings changed and require a restart")
	}
	return nil
}
