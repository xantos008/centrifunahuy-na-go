// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestValidatePublicationGrouping(t *testing.T) {
	cfg := DefaultConfig()
	opts := cfg.Channel.WithoutNamespace
	validate := func() error {
		return validateChannelOptions(opts, cfg.Channel.HistoryMetaTTL, []string{DefaultProxyName}, cfg)
	}
	opts.PublicationGroupingMaxDelay = configtypes.Duration(250 * time.Microsecond)
	require.NoError(t, validate())
	opts.PublicationGroupingDisabled = true
	require.ErrorContains(t, validate(), "publication_grouping_max_delay")
	opts.PublicationGroupingDisabled = false
	cfg.Broker.Enabled, cfg.Broker.Type = true, "postgres"
	require.ErrorContains(t, validate(), "memory or Redis")
	cfg.Brokers = configtypes.NamedBrokers{{Name: "pub", Broker: configtypes.Broker{Enabled: true, Type: "redis"}}}
	opts.BrokerName = "pub"
	require.NoError(t, validate())
	cfg.Brokers[0].Type = "nats"
	require.ErrorContains(t, validate(), "memory or Redis")
	opts.PublicationGroupingMaxDelay = -1
	require.ErrorContains(t, validate(), "non-negative")
	opts.PublicationGroupingMaxDelay = 0
	require.NoError(t, validate())
}
