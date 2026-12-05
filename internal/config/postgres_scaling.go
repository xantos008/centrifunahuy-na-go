// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"fmt"
	"math"
	"reflect"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

type postgresLockRange struct {
	path        string
	first, last int64
}

func (c *Config) validatePostgresBrokers() error {
	ranges := make(map[string][]postgresLockRange)
	check := func(path, dsn string, shards int, defaultBase int64, cfg configtypes.PostgresBrokerScaling) error {
		if cfg.Replica.Enabled != (len(cfg.Replica.DSN) > 0) {
			return fmt.Errorf("%s.replica requires both enabled and a nonempty dsn list", path)
		}
		for i, dsn := range cfg.Replica.DSN {
			if _, err := pgxpool.ParseConfig(dsn); err != nil || strings.TrimSpace(dsn) == "" {
				return fmt.Errorf("%s.replica.dsn[%d] must be a PostgreSQL connection string", path, i)
			}
		}
		if !cfg.BrokerFanout.Enabled {
			return nil
		}
		fanout := cfg.BrokerFanout
		if fanout.Type != "redis" && fanout.Type != "nats" {
			return fmt.Errorf("%s.broker_fanout.type must be redis or nats", path)
		}
		if shards <= 0 {
			shards = 8 // Both broker constructors use eight workers by default.
		}
		if shards > math.MaxInt16+1 {
			return fmt.Errorf("%s.num_shards exceeds the SQL smallint shard ID range", path)
		}
		first := fanout.AdvisoryLockBaseID
		if first == 0 {
			first = defaultBase
		}
		if first > math.MaxInt64-int64(shards-1) {
			return fmt.Errorf("%s.broker_fanout advisory lock range overflows int64", path)
		}
		current := postgresLockRange{path: path, first: first, last: first + int64(shards-1)}
		for _, other := range ranges[dsn] {
			if current.first <= other.last && other.first <= current.last {
				return fmt.Errorf("%s and %s have overlapping PostgreSQL advisory lock ranges", path, other.path)
			}
		}
		ranges[dsn] = append(ranges[dsn], current)
		return nil
	}
	stream := func(path string, b configtypes.Broker) error {
		if !b.Enabled || b.Type != "postgres" {
			return nil
		}
		p := b.Postgres
		return check(path, p.DSN, p.NumShards, configtypes.PostgresStreamLockBase, p.PostgresBrokerScaling)
	}
	keyed := func(path string, b configtypes.MapBroker) error {
		if b.Type != "postgres" {
			return nil
		}
		p := b.Postgres
		return check(path, p.DSN, p.NumShards, configtypes.PostgresMapLockBase, p.PostgresBrokerScaling)
	}
	if err := stream("broker.postgres", c.Broker); err != nil {
		return err
	}
	if err := keyed("map_broker.postgres", c.MapBroker); err != nil {
		return err
	}
	for _, item := range c.Brokers {
		if err := stream(fmt.Sprintf("brokers %q postgres", item.Name), item.Broker); err != nil {
			return err
		}
	}
	for _, item := range c.MapBrokers {
		if item.Enabled {
			if err := keyed(fmt.Sprintf("map_brokers %q postgres", item.Name), item.MapBroker); err != nil {
				return err
			}
		}
	}
	return nil
}

// PostgresScalingChanged also checks primary identity and shard layout when
// scaling is active. Named definitions have their own reload guard.
func (c *Config) PostgresScalingChanged(next *Config) bool {
	active := func(s configtypes.PostgresBrokerScaling) bool { return s.Replica.Enabled || s.BrokerFanout.Enabled }
	if c.Broker.Enabled && c.Broker.Type == "postgres" && active(c.Broker.Postgres.PostgresBrokerScaling) ||
		next.Broker.Enabled && next.Broker.Type == "postgres" && active(next.Broker.Postgres.PostgresBrokerScaling) {
		if c.Broker.Enabled != next.Broker.Enabled || c.Broker.Type != next.Broker.Type || !reflect.DeepEqual(c.Broker.Postgres, next.Broker.Postgres) {
			return true
		}
	}
	return (c.MapBroker.Type == "postgres" && active(c.MapBroker.Postgres.PostgresBrokerScaling) ||
		next.MapBroker.Type == "postgres" && active(next.MapBroker.Postgres.PostgresBrokerScaling)) &&
		(c.MapBroker.Type != next.MapBroker.Type || !reflect.DeepEqual(c.MapBroker.Postgres, next.MapBroker.Postgres))
}
