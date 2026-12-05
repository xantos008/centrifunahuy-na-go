// Modified by the Cedrazeka authors, 2026. See NOTICE.

package app

import (
	"context"
	"encoding/base64"
	"fmt"
	"reflect"

	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/confighelpers"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/controllers"
	"github.com/xantos008/centrifunahuy-na-go/internal/mapcache"
	"github.com/xantos008/centrifunahuy-na-go/internal/natsbroker"
	"github.com/xantos008/centrifunahuy-na-go/internal/pgmapbroker"
	"github.com/xantos008/centrifunahuy-na-go/internal/pgstreambroker"
	"github.com/xantos008/centrifunahuy-na-go/internal/redisnatsbroker"

	"github.com/centrifugal/centrifuge"
	"github.com/rs/zerolog/log"
)

// configureEngines creates the broker, presence manager and controller and
// sets them on the node.
func (a *App) configureEngines() error {
	node := a.node
	cfgContainer := a.container
	cfg := cfgContainer.Config()

	var broker centrifuge.Broker
	var presenceManager centrifuge.PresenceManager

	if !cfg.Broker.Enabled || !cfg.PresenceManager.Enabled {
		var err error
		var engineMode string
		switch cfg.Engine.Type {
		case "memory":
			broker, presenceManager, err = createMemoryEngine(node)
		case "redis":
			var redisBroker *centrifuge.RedisBroker
			redisBroker, presenceManager, engineMode, err = a.createRedisEngine(node, cfgContainer)
			if redisBroker != nil {
				broker = redisBroker
			}
		default:
			return fmt.Errorf("unknown engine type: %s", cfg.Engine.Type)
		}
		event := log.Info().Str("engine_type", cfg.Engine.Type)
		if engineMode != "" {
			event.Str("engine_mode", engineMode)
		}
		event.Msg("initializing engine")
		a.closeOnStop("engine broker", broker)
		a.closeOnStop("engine presence manager", presenceManager)
		if err != nil {
			return fmt.Errorf("error creating engine: %v", err)
		}
	} else {
		log.Info().Msgf("both broker and presence manager enabled, skip engine initialization")
	}

	if cfg.Broker.Enabled {
		var err error
		var brokerMode string
		// The engine's broker is replaced: close it.
		if broker != nil {
			if c, ok := broker.(centrifuge.Closer); ok {
				_ = c.Close(context.Background())
			}
		}
		switch cfg.Broker.Type {
		case "redisnats":
			if !cfg.EnableUnreleasedFeatures {
				return fmt.Errorf("redisnats broker requires enable_unreleased_features on")
			}
			log.Warn().Msg("redisnats broker is not released, it may be changed or removed at any point")
			redisBroker, redisBrokerMode, err := a.createRedisBroker("", cfg.Broker.Redis, true)
			if err != nil {
				return fmt.Errorf("error creating redis broker: %v", err)
			}
			a.closeOnStop("redis broker", redisBroker)
			brokerMode = redisBrokerMode + "+nats"
			natsBroker, err := NatsBroker(node, cfgContainer)
			if err != nil {
				return fmt.Errorf("error creating nats broker: %v", err)
			}
			a.closeOnStop("nats broker", natsBroker)
			broker, err = redisnatsbroker.New(natsBroker, redisBroker)
			if err != nil {
				return fmt.Errorf("error creating redisnats broker: %v", err)
			}
		default:
			broker, brokerMode, err = a.newStreamBroker("", cfg.Broker)
		}
		a.closeOnStop("broker", broker)
		if err != nil {
			return fmt.Errorf("error creating broker: %v", err)
		}
		event := log.Info().Str("broker_type", cfg.Broker.Type)
		if brokerMode != "" {
			event.Str("broker_mode", brokerMode)
		}
		event.Msg("broker is enabled, using it instead of broker from engine")
	} else {
		log.Info().Msgf("explicit broker not provided, using the one from engine")
	}

	if cfg.PresenceManager.Enabled {
		var err error
		var presenceManagerMode string
		// The engine's presence manager is replaced: close it.
		if presenceManager != nil {
			if c, ok := presenceManager.(centrifuge.Closer); ok {
				_ = c.Close(context.Background())
			}
		}
		switch cfg.PresenceManager.Type {
		case "memory":
			presenceManager, err = createMemoryPresenceManager(node)
		case "redis":
			presenceManager, presenceManagerMode, err = a.createRedisPresenceManager("presence manager", cfg.PresenceManager.Redis)
		default:
			return fmt.Errorf("unknown presence manager type: %s", cfg.PresenceManager.Type)
		}
		a.closeOnStop("presence manager", presenceManager)
		if err != nil {
			return fmt.Errorf("error creating presence manager: %v", err)
		}
		event := log.Info().Str("presence_manager_type", cfg.PresenceManager.Type)
		if presenceManagerMode != "" {
			event.Str("presence_manager_mode", presenceManagerMode)
		}
		event.Msg("presence manager is enabled, using it instead of presence manager from engine")
	} else {
		log.Info().Msgf("explicit presence manager not provided, using the one from engine")
	}

	if cfg.Controller.Enabled {
		controller, err := controllers.New(node, cfg.Controller)
		if err != nil {
			return fmt.Errorf("error creating controller: %w", err)
		}
		// The node doesn't close its controller.
		a.closeOnStop("controller", controller)
		if controller != nil {
			node.SetController(controller)
		}
	}

	presenceManager, err := a.configureChannelState("", presenceManager)
	if err != nil {
		return err
	}
	node.SetBroker(broker)
	node.SetPresenceManager(presenceManager)
	return nil
}

func createMemoryBroker(n *centrifuge.Node) (centrifuge.Broker, error) {
	brokerConf, err := memoryBrokerConfig()
	if err != nil {
		return nil, err
	}
	broker, err := centrifuge.NewMemoryBroker(n, *brokerConf)
	if err != nil {
		return nil, err
	}
	return broker, nil
}

func (a *App) postgresFanout(kind, name string, cfg configtypes.PostgresBrokerFanout) (centrifuge.Broker, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	// Scope the live transport to this logical broker, even when stream,
	// map and named routes share the same Redis or NATS deployment.
	suffix := ".postgres." + kind
	if name != "" {
		suffix += ".named-" + base64.RawURLEncoding.EncodeToString([]byte(name))
	}
	switch cfg.Type {
	case "redis":
		cfg.Redis.Prefix += suffix
		b, _, err := a.createRedisBroker(name, configtypes.RedisBroker{RedisPrefixed: cfg.Redis}, false)
		if err != nil {
			return nil, err
		}
		return b, nil
	case "nats":
		cfg.Nats.Prefix += suffix
		return natsbroker.NewPostgresFanout(a.node, cfg.Nats)
	default:
		return nil, fmt.Errorf("unknown PostgreSQL fan-out transport %q", cfg.Type)
	}
}

func (a *App) createPostgresStreamBroker(name string, pgCfg configtypes.PostgresStreamBroker, routed bool) (centrifuge.Broker, error) {
	fanout, err := a.postgresFanout("stream", name, pgCfg.BrokerFanout)
	if err != nil {
		return nil, err
	}
	pgBrokerCfg := pgstreambroker.PostgresStreamBrokerConfig{
		Broker:                 fanout,
		ReplicaDSN:             pgCfg.Replica.DSN,
		Name:                   name,
		LocalSubscriptionsOnly: routed,
		DSN:                    pgCfg.DSN,
		TLS:                    pgCfg.TLS,
		PoolSize:               pgCfg.PoolSize,
		NumShards:              pgCfg.NumShards,
		CleanupInterval:        pgCfg.CleanupInterval.ToDuration(),
		IdempotentResultTTL:    pgCfg.IdempotentResultTTL.ToDuration(),
		BinaryData:             pgCfg.BinaryData,
		StreamRetention:        pgCfg.StreamRetention.ToDuration(),
		UseNotify:              pgCfg.UseNotify,
		NotifyDSN:              pgCfg.NotifyDSN,
		TablePrefix:            pgCfg.TablePrefix,
		PartitionLookaheadDays: pgCfg.PartitionLookaheadDays,
		PartitionRetentionDays: pgCfg.PartitionRetentionDays,
		Outbox: pgstreambroker.OutboxConfig{
			AdvisoryLockBaseID: pgCfg.BrokerFanout.AdvisoryLockBaseID,
			PollInterval:       pgCfg.Outbox.PollInterval.ToDuration(),
			BatchSize:          pgCfg.Outbox.BatchSize,
		},
	}
	broker, err := pgstreambroker.NewPostgresStreamBroker(a.node, pgBrokerCfg)
	if err != nil {
		if closer, ok := fanout.(centrifuge.Closer); ok {
			_ = closer.Close(context.Background())
		}
		return nil, fmt.Errorf("error creating Postgres stream broker: %w", err)
	}
	if !pgCfg.SkipSchemaInit {
		if schemaErr := broker.EnsureSchema(context.Background()); schemaErr != nil {
			_ = broker.Close(context.Background())
			return nil, fmt.Errorf("error initializing Postgres stream broker schema: %w", schemaErr)
		}
	}
	return broker, nil
}

func createMemoryPresenceManager(n *centrifuge.Node) (centrifuge.PresenceManager, error) {
	presenceManagerConf, err := memoryPresenceManagerConfig()
	if err != nil {
		return nil, err
	}
	return centrifuge.NewMemoryPresenceManager(n, *presenceManagerConf)
}

func createMemoryEngine(n *centrifuge.Node) (centrifuge.Broker, centrifuge.PresenceManager, error) {
	broker, err := createMemoryBroker(n)
	if err != nil {
		return nil, nil, err
	}
	presenceManager, err := createMemoryPresenceManager(n)
	if err != nil {
		return nil, nil, err
	}
	return broker, presenceManager, nil
}

func memoryBrokerConfig() (*centrifuge.MemoryBrokerConfig, error) {
	return &centrifuge.MemoryBrokerConfig{}, nil
}

func memoryPresenceManagerConfig() (*centrifuge.MemoryPresenceManagerConfig, error) {
	return &centrifuge.MemoryPresenceManagerConfig{}, nil
}

func NatsBroker(node *centrifuge.Node, cfgContainer *config.Container) (*natsbroker.NatsBroker, error) {
	return newNatsBroker(node, cfgContainer, cfgContainer.Config().Broker.Nats)
}

func newNatsBroker(node *centrifuge.Node, cfgContainer *config.Container, cfg configtypes.NatsBroker) (*natsbroker.NatsBroker, error) {
	broker, err := natsbroker.New(node, cfg)
	if err != nil {
		return nil, err
	}
	broker.SetRawModeDataCheck(rawModeDataCheck(cfgContainer))
	return broker, nil
}

// rawModeDataCheck applies publication_data_format of a channel to messages
// which come from Nats in raw mode. They do not go through the publish API,
// where the format is checked otherwise. Only a format which asks for JSON is
// checked: raw mode has always passed on messages without data.
func rawModeDataCheck(cfgContainer *config.Container) func(channel string, data []byte) error {
	return func(channel string, data []byte) error {
		chOpts, ok, err := cfgContainer.ChannelOptionsRef(channel)
		if err != nil || !ok {
			return nil
		}
		switch chOpts.PublicationDataFormat {
		case configtypes.PublicationDataFormatJSON, configtypes.PublicationDataFormatJSONObject:
			return config.ValidatePublicationData(data, chOpts.PublicationDataFormat)
		}
		return nil
	}
}

func (a *App) createRedisEngine(n *centrifuge.Node, cfgContainer *config.Container) (*centrifuge.RedisBroker, centrifuge.PresenceManager, string, error) {
	cfg := cfgContainer.Config()
	pubSub := cfg.Engine.Redis.RedisPubSub
	if cfg.Broker.Enabled {
		pubSub = configtypes.RedisPubSub{}
	}
	redisShards, mode, err := a.redisShards("engine", n, cfg.Engine.Redis.Redis, pubSub)
	if err != nil {
		return nil, nil, mode, fmt.Errorf("error creating Redis shards: %w", err)
	}

	var broker *centrifuge.RedisBroker
	if !cfg.Broker.Enabled {
		broker, err = confighelpers.CentrifugeRedisBroker(
			n, "", cfg.Engine.Redis.Prefix, redisShards, cfg.Engine.Redis.RedisBrokerCommon, false)
		if err != nil {
			return nil, nil, mode, fmt.Errorf("error creating Redis broker: %w", err)
		}
	}
	var presenceManager centrifuge.PresenceManager
	if !cfg.PresenceManager.Enabled {
		presenceManager, err = confighelpers.CentrifugeRedisPresenceManager(
			n, cfg.Engine.Redis.Prefix, redisShards, cfg.Engine.Redis.RedisPresenceManagerCommon)
		if err != nil {
			return broker, nil, mode, fmt.Errorf("error creating Redis presence manager: %w", err)
		}
	}
	return broker, presenceManager, mode, nil
}

func (a *App) newStreamBroker(name string, cfg configtypes.Broker) (centrifuge.Broker, string, error) {
	switch cfg.Type {
	case "memory":
		b, err := createMemoryBroker(a.node)
		return b, "", err
	case "redis":
		return a.createRedisBroker(name, cfg.Redis, false)
	case "nats":
		b, err := newNatsBroker(a.node, a.container, cfg.Nats)
		return b, "nats", err
	case "postgres":
		b, err := a.createPostgresStreamBroker(name, cfg.Postgres, a.named.brokers != nil || a.named.maps != nil)
		return b, "postgres", err
	default:
		return nil, "", fmt.Errorf("unknown broker type: %s", cfg.Type)
	}
}

func (a *App) createRedisBroker(name string, cfg configtypes.RedisBroker, skipPubSub bool) (*centrifuge.RedisBroker, string, error) {
	n := a.node
	pubSub := cfg.RedisPubSub
	if skipPubSub {
		pubSub = configtypes.RedisPubSub{}
	}
	redisShards, mode, err := a.redisShards("broker "+name, n, cfg.Redis, pubSub)
	if err != nil {
		return nil, "", fmt.Errorf("error creating Redis shards: %w", err)
	}
	broker, err := confighelpers.CentrifugeRedisBroker(
		n, name, cfg.Prefix, redisShards, cfg.RedisBrokerCommon, skipPubSub)
	if err != nil {
		return nil, mode, fmt.Errorf("error creating Redis broker: %w", err)
	}
	return broker, mode, nil
}

func (a *App) createRedisPresenceManager(section string, cfg configtypes.RedisPresenceManager) (centrifuge.PresenceManager, string, error) {
	n := a.node
	redisShards, mode, err := a.redisShards(section, n, cfg.Redis, configtypes.RedisPubSub{})
	if err != nil {
		return nil, "", fmt.Errorf("error creating Redis shards: %w", err)
	}
	presenceManager, err := confighelpers.CentrifugeRedisPresenceManager(
		n, cfg.Prefix, redisShards, cfg.RedisPresenceManagerCommon)
	if err != nil {
		return nil, mode, fmt.Errorf("error creating Redis presence manager: %w", err)
	}
	return presenceManager, mode, nil
}

// configureMapBroker creates the map broker and sets it on the node.
func (a *App) configureMapBroker() error {
	cfg := a.container.ConfigRef().MapBroker
	mapBroker, mode, err := a.newMapBroker("", cfg)
	if err != nil {
		return fmt.Errorf("error creating map broker: %w", err)
	}
	a.closeOnStop("map broker", mapBroker)
	event := log.Info().Str("map_broker_type", cfg.Type)
	if mode != "" {
		event.Str("map_broker_mode", mode)
	}
	event.Msg("initializing map broker")
	a.node.SetMapBroker(mapBroker)
	return nil
}

func (a *App) newMapBroker(name string, cfg configtypes.MapBroker) (centrifuge.MapBroker, string, error) {
	node := a.node
	var mapBroker centrifuge.MapBroker
	var mapBrokerMode string
	var err error
	switch cfg.Type {
	case "memory":
		mapBroker, err = centrifuge.NewMemoryMapBroker(node, centrifuge.MemoryMapBrokerConfig{})
	case "redis":
		var redisShards []*centrifuge.RedisShard
		pubSub := cfg.Redis.RedisPubSub
		if cfg.Redis.SkipPubSub {
			pubSub = configtypes.RedisPubSub{}
		}
		redisShards, mapBrokerMode, err = a.redisShards("map broker "+name, node, cfg.Redis.Redis, pubSub)
		if err != nil {
			return nil, "", fmt.Errorf("error creating Redis shards for map broker: %w", err)
		}
		mapBroker, err = confighelpers.CentrifugeRedisMapBroker(
			node, name, cfg.Redis.Prefix, redisShards, cfg.Redis.RedisMapBrokerCommon)
	case "postgres":
		pgCfg := cfg.Postgres
		fanout, err := a.postgresFanout("map", name, pgCfg.BrokerFanout)
		if err != nil {
			return nil, "", err
		}
		pgBrokerCfg := pgmapbroker.PostgresMapBrokerConfig{
			Broker:                 fanout,
			ReplicaDSN:             pgCfg.Replica.DSN,
			Name:                   name,
			LocalSubscriptionsOnly: a.named.brokers != nil || a.named.maps != nil,
			DSN:                    pgCfg.DSN,
			TLS:                    pgCfg.TLS,
			PoolSize:               pgCfg.PoolSize,
			NumShards:              pgCfg.NumShards,
			TTLCheckInterval:       pgCfg.TTLCheckInterval.ToDuration(),
			CleanupInterval:        pgCfg.CleanupInterval.ToDuration(),
			IdempotentResultTTL:    pgCfg.IdempotentResultTTL.ToDuration(),
			BinaryData:             pgCfg.BinaryData,
			StreamRetention:        pgCfg.StreamRetention.ToDuration(),
			UseNotify:              pgCfg.UseNotify,
			NotifyDSN:              pgCfg.NotifyDSN,
			TablePrefix:            pgCfg.TablePrefix,
			PartitionLookaheadDays: pgCfg.PartitionLookaheadDays,
			PartitionRetentionDays: pgCfg.PartitionRetentionDays,
			Outbox: pgmapbroker.OutboxConfig{
				AdvisoryLockBaseID: pgCfg.BrokerFanout.AdvisoryLockBaseID,
				PollInterval:       pgCfg.Outbox.PollInterval.ToDuration(),
				BatchSize:          pgCfg.Outbox.BatchSize,
			},
		}
		pgBroker, err := pgmapbroker.NewPostgresMapBroker(node, pgBrokerCfg)
		if err != nil {
			if closer, ok := fanout.(centrifuge.Closer); ok {
				_ = closer.Close(context.Background())
			}
			return nil, "", fmt.Errorf("error creating Postgres map broker: %w", err)
		}
		if !pgCfg.SkipSchemaInit {
			if schemaErr := pgBroker.EnsureSchema(context.Background()); schemaErr != nil {
				_ = pgBroker.Close(context.Background())
				return nil, "", fmt.Errorf("error initializing Postgres map broker schema: %w", schemaErr)
			}
		}
		mapBroker = pgBroker
		mapBrokerMode = "postgres"
	default:
		return nil, "", fmt.Errorf("unknown map broker type: %s", cfg.Type)
	}
	if err == nil && cfg.Cache.Enabled {
		cache := mapcache.New(mapBroker, cfg.Cache, a.mapChannelOptions)
		if a.mapCaches == nil {
			a.mapCaches = make(map[string]*mapcache.Broker)
		}
		a.mapCaches[name] = cache
		mapBroker = cache
	}
	return mapBroker, mapBrokerMode, err
}

// closeOnStop registers a stop step closing v when it is a centrifuge.Closer.
// Engines are closed by the node too: their Close may be called twice.
func (a *App) closeOnStop(name string, v any) {
	c, ok := v.(centrifuge.Closer)
	if !ok || isNilPointer(v) {
		return
	}
	a.lifecycle.OnStop(name, c.Close)
}

// isNilPointer reports whether v holds a nil pointer.
func isNilPointer(v any) bool {
	rv := reflect.ValueOf(v)
	return rv.Kind() == reflect.Pointer && rv.IsNil()
}

// redisShards creates the Redis shards of an engine section and registers a
// stop step closing them. They are closed after the engines using them, which
// register their steps later.
func (a *App) redisShards(section string, n *centrifuge.Node, conf configtypes.Redis, pubSub configtypes.RedisPubSub) ([]*centrifuge.RedisShard, string, error) {
	shards, mode, err := confighelpers.CentrifugeRedisShards(n, conf, pubSub)
	if err != nil {
		return nil, mode, err
	}
	a.lifecycle.OnStop(section+" redis shards", func(context.Context) error {
		for _, s := range shards {
			s.Close()
		}
		return nil
	})
	return shards, mode, nil
}
