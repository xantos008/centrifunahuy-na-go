// Modified by the Cedrazeka authors, 2026. See NOTICE.

package app

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/build"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/logging"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/metriclabels"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/processstats"

	"github.com/centrifugal/centrifuge"
)

func (a *App) setupProcessStats() {
	sampler := processstats.New()
	a.node.OnNodeInfoSend(func() centrifuge.NodeInfoSendReply {
		return centrifuge.NodeInfoSendReply{Data: sampler.NodeData()}
	})
}

// centrifugeNodeConfig builds the node config from options.
func (a *App) centrifugeNodeConfig() centrifuge.Config {
	version := build.Version
	cfgContainer := a.container
	appCfg := cfgContainer.Config()
	cfg := centrifuge.Config{}
	a.setNamedEngineSelectors(&cfg)
	if a.mapFullState != nil {
		cfg.Map.GetFullStateSnapshot = a.mapFullState.resolve
	}
	cfg.GetPublicationGrouping = func(channel string) (bool, time.Duration) {
		opts, ok, err := cfgContainer.ChannelOptionsRef(channel)
		if !ok || err != nil {
			return true, 0
		}
		return opts.PublicationGroupingDisabled, opts.PublicationGroupingMaxDelay.ToDuration()
	}
	cfg.Version = version + " " + strings.ToUpper(edition)
	cfg.Metrics = centrifuge.MetricsConfig{
		MetricsNamespace:                     brand.Ident(),
		RegisteredClientNames:                append([]string{"js", "go", "swift", "java", "dart", "python", "rust", "csharp"}, appCfg.Prometheus.AdditionalClientNames...),
		ExposeTransportAcceptProtocol:        appCfg.Prometheus.ExposeTransportAcceptProtocol,
		EnableRecoveredPublicationsHistogram: appCfg.Prometheus.RecoveredPublicationsHistogram,
		EnableNativeHistograms:               appCfg.Prometheus.NativeHistograms,
		RegistererGatherer:                   a.metricsRegistry,
	}
	if keys := appCfg.Prometheus.ClientLabels; len(keys) != 0 {
		cfg.Metrics.ClientLabels = keys
		cfg.Metrics.GetClientMetricLabels = metriclabels.New(keys).Labels
	}
	if appCfg.Prometheus.ChannelNamespaceResolution {
		cfg.Metrics.GetChannelNamespaceLabel = func(ch string) string {
			ns, _ := cfgContainer.OperationNamespace(ch)
			return ns
		}
		cfg.Metrics.ChannelNamespaceCacheSize = -1
	} else if appCfg.Admin.Enabled {
		// The pinned library carries the channel into its transport write hook
		// only when a namespace resolver is installed. Preserve its default
		// empty metric label without allocating a cache of channel names.
		cfg.Metrics.GetChannelNamespaceLabel = func(string) string { return "" }
		cfg.Metrics.ChannelNamespaceCacheSize = -1
	}
	cfg.Name = nodeName(appCfg)
	cfg.ChannelMaxLength = appCfg.Channel.MaxLength
	cfg.ClientPresenceUpdateInterval = appCfg.Client.PresenceUpdateInterval.ToDuration()
	cfg.ClientExpiredCloseDelay = appCfg.Client.ExpiredCloseDelay.ToDuration()
	cfg.ClientExpiredSubCloseDelay = appCfg.Client.ExpiredSubCloseDelay.ToDuration()
	cfg.ClientStaleCloseDelay = appCfg.Client.StaleCloseDelay.ToDuration()
	cfg.ClientQueueMaxSize = appCfg.Client.QueueMaxSize
	cfg.ClientChannelLimit = appCfg.Client.ChannelLimit
	cfg.ClientChannelPositionCheckDelay = appCfg.Client.ChannelPositionCheckDelay.ToDuration()
	cfg.ClientChannelPositionMaxTimeLag = appCfg.Client.ChannelPositionMaxTimeLag.ToDuration()
	cfg.UserConnectionLimit = appCfg.Client.UserConnectionLimit
	cfg.NodeInfoMetricsAggregateInterval = appCfg.Node.InfoMetricsAggregateInterval.ToDuration()
	cfg.HistoryMaxPublicationLimit = appCfg.Client.HistoryMaxPublicationLimit
	cfg.RecoveryMaxPublicationLimit = appCfg.Client.RecoveryMaxPublicationLimit
	cfg.UseReadSingleFlight = appCfg.Singleflight.Enabled
	if hasSharedPositionSync(appCfg.Channel) || hasKeepLatestPublication(appCfg.Channel) {
		cfg.GetChannelMediumOptions = func(channel string) centrifuge.ChannelMediumOptions {
			opts, ok, err := cfgContainer.ChannelOptionsRef(channel)
			if err != nil || !ok {
				return centrifuge.ChannelMediumOptions{}
			}
			return centrifuge.ChannelMediumOptions{
				SharedPositionSync:    opts.SharedPositionSync,
				KeepLatestPublication: opts.KeepLatestPublication,
			}
		}
	}
	if hasChannelBatching(appCfg.Channel) {
		cfg.GetChannelBatchConfig = func(channel string) centrifuge.ChannelBatchConfig {
			opts, ok, err := cfgContainer.ChannelOptionsRef(channel)
			if err != nil || !ok {
				return centrifuge.ChannelBatchConfig{}
			}
			return channelBatchConfig(opts)
		}
	}
	cfg.Map.GetMapChannelOptions = a.mapChannelOptions
	hasSharedPoll := appCfg.Channel.WithoutNamespace.SubscriptionType == "shared_poll"
	if !hasSharedPoll {
		for _, ns := range appCfg.Channel.Namespaces {
			if ns.SubscriptionType == "shared_poll" {
				hasSharedPoll = true
				break
			}
		}
	}
	if hasSharedPoll {
		cfg.SharedPoll.ConcurrencyLimit = appCfg.SharedPoll.ConcurrencyLimit
		cfg.SharedPoll.GetSharedPollChannelOptions = func(channel string) (centrifuge.SharedPollChannelOptions, bool) {
			chOpts, ok, err := cfgContainer.ChannelOptionsRef(channel)
			if err != nil || !ok {
				return centrifuge.SharedPollChannelOptions{}, false
			}
			if chOpts.SubscriptionType != "shared_poll" {
				return centrifuge.SharedPollChannelOptions{}, false
			}
			return centrifuge.SharedPollChannelOptions{
				MaxKeysPerConnection:      chOpts.SharedPoll.MaxKeysPerConnection,
				RefreshInterval:           chOpts.SharedPoll.RefreshInterval.ToDuration(),
				RefreshBatchSize:          chOpts.SharedPoll.RefreshBatchSize,
				Mode:                      chOpts.SharedPoll.Mode,
				ChannelShutdownDelay:      chOpts.SharedPoll.ChannelShutdownDelay.ToDuration(),
				TrackExpiredExtraDelay:    chOpts.SharedPoll.TrackExpiredExtraDelay.ToDuration(),
				PublishEnabled:            chOpts.SharedPoll.PublishEnabled,
				KeepLatestData:            chOpts.SharedPoll.KeepLatestData,
				BackpressureMaxInterval:   chOpts.SharedPoll.BackpressureMaxInterval.ToDuration(),
				NotificationBatchMaxSize:  *chOpts.SharedPoll.Notification.BatchMaxSize,
				NotificationBatchMaxDelay: chOpts.SharedPoll.Notification.BatchMaxDelay.ToDuration(),
			}, true
		}
	}
	cfg.HistoryMetaTTL = appCfg.Channel.HistoryMetaTTL.ToDuration()
	cfg.ClientConnectIncludeServerTime = appCfg.Client.ConnectIncludeServerTime
	cfg.LogLevel = logging.CentrifugeLogLevel(strings.ToLower(appCfg.Log.Level))
	cfg.LogHandler = a.logHandler
	if appCfg.Client.ConnectCodeToUnidirectionalDisconnect.Enabled {
		uniCodeTransforms := make(map[uint32]centrifuge.Disconnect)
		for _, transform := range appCfg.Client.ConnectCodeToUnidirectionalDisconnect.Transforms {
			uniCodeTransforms[transform.Code] = centrifuge.Disconnect{Code: transform.To.Code, Reason: transform.To.Reason}
		}
		cfg.UnidirectionalCodeToDisconnect = uniCodeTransforms
	}
	return cfg
}

func hasSharedPositionSync(cfg configtypes.Channel) bool {
	return cfg.WithoutNamespace.SharedPositionSync || slices.ContainsFunc(cfg.Namespaces, func(ns configtypes.ChannelNamespace) bool {
		return ns.SharedPositionSync
	})
}

func hasKeepLatestPublication(cfg configtypes.Channel) bool {
	return cfg.WithoutNamespace.KeepLatestPublication || slices.ContainsFunc(cfg.Namespaces, func(ns configtypes.ChannelNamespace) bool {
		return ns.KeepLatestPublication
	})
}

// nodeName returns a name for this Centrifugo node. If no name provided
// in configuration then it constructs node name based on hostname and port
func nodeName(cfg config.Config) string {
	name := cfg.Node.Name
	if name != "" {
		return name
	}
	port := strconv.Itoa(cfg.HTTP.Port)
	var hostname string
	hostname, err := os.Hostname()
	if err != nil {
		hostname = "?"
	}
	return hostname + "_" + port
}

func (a *App) mapChannelOptions(channel string) centrifuge.MapChannelOptions {
	_, _, chOpts, ok, err := a.container.ChannelOptions(channel)
	if err != nil || !ok {
		return centrifuge.MapChannelOptions{}
	}
	var mode centrifuge.MapMode
	switch chOpts.Map.Mode {
	case "ephemeral":
		mode = centrifuge.MapModeEphemeral
	case "recoverable":
		mode = centrifuge.MapModeRecoverable
	case "persistent":
		mode = centrifuge.MapModePersistent
	}
	return centrifuge.MapChannelOptions{
		Mode:                              mode,
		KeyTTL:                            chOpts.Map.KeyTTL.ToDuration(),
		StreamSize:                        chOpts.Map.StreamSize,
		StreamTTL:                         chOpts.Map.StreamTTL.ToDuration(),
		MetaTTL:                           chOpts.Map.MetaTTL.ToDuration(),
		DefaultPageSize:                   chOpts.Map.DefaultPageSize,
		MinPageSize:                       chOpts.Map.MinPageSize,
		MaxPageSize:                       chOpts.Map.MaxPageSize,
		LiveTransitionMaxPublicationLimit: chOpts.Map.LiveTransitionMaxPublicationLimit,
		SubscribeCatchUpTimeout:           chOpts.Map.SubscribeCatchUpTimeout.ToDuration(),
	}
}
