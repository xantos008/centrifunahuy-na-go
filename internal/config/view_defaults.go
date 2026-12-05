// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import "github.com/xantos008/centrifunahuy-na-go/internal/config/envconfig"

// ViewDefaults returns the prepared configuration before file, environment,
// and flag overrides. DefaultConfig includes process environment overrides.
func ViewDefaults() (*Config, error) {
	var defaults Config
	if err := envconfig.ApplyDefaults(&defaults); err != nil {
		return nil, err
	}
	defaults, _ = applyConfigMigrations(defaults)
	return getPreparedConfig(defaults)
}

// EffectiveView combines the serving process's startup settings with the
// policies and verifiers that read or apply a new configuration after SIGHUP.
// The container also holds the requested values for components built at
// startup, such as listeners, broker connections and the admin authenticator.
func EffectiveView(startup, current *Config) *Config {
	if startup == current {
		return current
	}
	view := *startup
	view.Channel = current.Channel
	view.Channel.Proxy = startup.Channel.Proxy
	view.Channel.MaxLength = startup.Channel.MaxLength
	view.Channel.HistoryMetaTTL = startup.Channel.HistoryMetaTTL
	view.RPC.Namespaces = current.RPC.Namespaces
	view.RPC.WithoutNamespace = current.RPC.WithoutNamespace
	view.RPC.NamespaceBoundary = current.RPC.NamespaceBoundary
	view.Client.Token = current.Client.Token
	if startup.Client.SubscriptionToken.Enabled {
		view.Client.SubscriptionToken.Token = current.Client.SubscriptionToken.Token
	}
	view.Client.ConnectionLimit = current.Client.ConnectionLimit
	view.Client.WriteDelay = current.Client.WriteDelay
	view.Client.WriteWithTimer = current.Client.WriteWithTimer
	view.Client.QueueShrinkDelay = current.Client.QueueShrinkDelay
	view.Client.MaxMessagesInFrame = current.Client.MaxMessagesInFrame
	view.Client.ReplyWithoutQueue = current.Client.ReplyWithoutQueue
	view.Client.LabelLimits = current.Client.LabelLimits
	view.Client.AllowAnonymousConnectWithoutToken = current.Client.AllowAnonymousConnectWithoutToken
	view.Client.DisallowAnonymousConnectionTokens = current.Client.DisallowAnonymousConnectionTokens
	view.Client.InsecureSkipTokenSignatureVerify = current.Client.InsecureSkipTokenSignatureVerify
	view.Client.Insecure = current.Client.Insecure
	view.Client.SubscribeToUserPersonalChannel = current.Client.SubscribeToUserPersonalChannel
	view.SharedPoll = current.SharedPoll
	view.SharedPoll.ConcurrencyLimit = startup.SharedPoll.ConcurrencyLimit
	view.SharedPoll.Notification = startup.SharedPoll.Notification
	view.SharedPoll.Notification.BatchMaxSize = current.SharedPoll.Notification.BatchMaxSize
	view.SharedPoll.Notification.BatchMaxDelay = current.SharedPoll.Notification.BatchMaxDelay
	view.UserStatus.DisableForClient = current.UserStatus.DisableForClient
	view.UserStatus.StateRegex = current.UserStatus.StateRegex
	return &view
}
