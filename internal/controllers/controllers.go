// Modified by the Cedrazeka authors, 2026. See NOTICE.

package controllers

import (
	"context"
	"fmt"

	"github.com/xantos008/centrifunahuy-na-go/internal/confighelpers"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/natsbroker"

	"github.com/centrifugal/centrifuge"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog/log"
)

// New creates and initializes a controller from the given config.
// Returns nil, nil when config.Enabled is false.
func New(node *centrifuge.Node, config configtypes.Controller) (centrifuge.Controller, error) {
	if !config.Enabled {
		return nil, nil
	}

	var controller centrifuge.Controller
	var err error
	switch config.Type {
	case "redis":
		controller, err = newRedisController(node, config.Redis)
	case "nats":
		controller, err = natsbroker.New(node, configtypes.NatsBroker{NatsPrefixed: config.Nats})
	case "postgres":
		controller, err = newConfiguredPostgresController(node, config.Postgres)
	default:
		return nil, fmt.Errorf("unknown controller type: %s", config.Type)
	}
	if err != nil {
		return nil, err
	}
	log.Info().Str("controller_type", config.Type).Msg("controller is enabled")
	return controller, nil
}

type redisController struct {
	*centrifuge.RedisBroker
	shards []*centrifuge.RedisShard
}

func newRedisController(node *centrifuge.Node, cfg configtypes.RedisPrefixed) (*redisController, error) {
	shards, _, err := confighelpers.CentrifugeRedisShards(node, cfg.Redis, configtypes.RedisPubSub{})
	if err != nil {
		return nil, fmt.Errorf("error initializing Redis controller shards: %w", err)
	}
	broker, err := centrifuge.NewRedisBroker(node, centrifuge.RedisBrokerConfig{
		Name:       "controller",
		Prefix:     cfg.Prefix,
		Shards:     shards,
		SkipPubSub: true,
	})
	if err != nil {
		for _, shard := range shards {
			shard.Close()
		}
		return nil, fmt.Errorf("error initializing Redis controller: %w", err)
	}
	return &redisController{RedisBroker: broker, shards: shards}, nil
}

func (c *redisController) Close(ctx context.Context) error {
	err := c.RedisBroker.Close(ctx)
	for _, shard := range c.shards {
		shard.Close()
	}
	return err
}

func newConfiguredPostgresController(node *centrifuge.Node, cfg configtypes.PostgresController) (*PostgresController, error) {
	conf := PostgresControllerConfig{
		DSN:                      cfg.DSN,
		TLS:                      cfg.TLS,
		PoolSize:                 cfg.PoolSize,
		NumShards:                cfg.NumShards,
		TablePrefix:              cfg.TablePrefix,
		PollInterval:             cfg.PollInterval.ToDuration(),
		UseNotify:                cfg.UseNotify,
		NotifyDSN:                cfg.NotifyDSN,
		PartitionRetentionDays:   cfg.PartitionRetentionDays,
		PartitionLookaheadDays:   cfg.PartitionLookaheadDays,
		PartitionCleanupInterval: cfg.PartitionCleanupInterval.ToDuration(),
		BatchSize:                cfg.BatchSize,
	}
	if cfg.ReplicaDSN != "" {
		conf.setDefaults()
		pool, err := newPostgresControllerReplicaPool(cfg.ReplicaDSN, conf)
		if err != nil {
			return nil, err
		}
		conf.ReadPool = pool
	}
	controller, err := NewPostgresController(node, conf)
	if err != nil {
		if conf.ReadPool != nil {
			conf.ReadPool.Close()
		}
		return nil, fmt.Errorf("error initializing Postgres controller: %w", err)
	}
	if !cfg.SkipSchemaInit {
		if err := controller.EnsureSchema(context.Background()); err != nil {
			_ = controller.Close(context.Background())
			return nil, fmt.Errorf("error initializing Postgres controller schema: %w", err)
		}
	}
	return controller, nil
}

func newPostgresControllerReplicaPool(dsn string, conf PostgresControllerConfig) (*pgxpool.Pool, error) {
	poolConfig, err := configtypes.ParsePostgresControllerReplicaDSN(dsn)
	if err != nil {
		return nil, err
	}
	poolConfig.MaxConns = int32(conf.PoolSize)
	if conf.TLS.Enabled {
		tlsConfig, err := conf.TLS.ToGoTLSConfig("postgres-controller")
		if err != nil {
			return nil, fmt.Errorf("postgres controller: replica TLS config: %w", err)
		}
		conn := poolConfig.ConnConfig
		conn.TLSConfig = tlsConfig.Clone()
		if conn.TLSConfig.ServerName == "" {
			conn.TLSConfig.ServerName = conn.Host
		}
		for _, fallback := range conn.Fallbacks {
			fallback.TLSConfig = tlsConfig.Clone()
			if fallback.TLSConfig.ServerName == "" {
				fallback.TLSConfig.ServerName = fallback.Host
			}
		}
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), poolConfig)
	if err != nil {
		return nil, fmt.Errorf("error creating postgres controller replica pool: %w", err)
	}
	return pool, nil
}
