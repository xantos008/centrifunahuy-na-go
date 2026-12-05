// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package centrifuge

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/centrifugal/centrifuge/internal/convert"
	"github.com/centrifugal/centrifuge/internal/redispartition"
	"github.com/redis/rueidis"
)

func validateClusterSubscriptionConfig(prefix string, partitions int, grouped bool) error {
	if partitions == 0 && !grouped {
		return nil
	}
	if strings.Contains(prefix, "{") {
		return errors.New("sharded Pub/Sub prefix must not contain an opening brace")
	}
	if partitions < 1 || partitions > 4096 {
		return errors.New("tracking Redis Cluster subscriptions requires 1 to 4096 sharded Pub/Sub partitions")
	}
	return nil
}

// The public subscribe paths still index by partition. Partitions on the same
// owner share a physical connection; each Redis SSUBSCRIBE batch stays in one slot.
type clusterStreamRunner struct {
	broker *RedisBroker
	clusterSubscriptions
}

func (r *clusterStreamRunner) init(s *shardWrapper, shard *RedisShard) error {
	b := r.broker
	r.clusterSubscriptions = clusterSubscriptions{
		shard:       shard,
		mu:          &s.subClientsMu,
		subscribed:  s.subscribed,
		cb:          b.makePubSubCallbacks(s),
		groupByNode: b.config.GroupShardedPubSubByNode,
		name:        b.config.Name,
		replica:     b.config.SubscribeOnReplica,
		closeCh:     b.closeCh,
		metrics:     b.node.metrics.brokerGrouped, pubsub: b.node.metrics.brokerPubSub,
	}
	if b.config.NumShardedPubSubPartitions == 0 {
		// Global SUBSCRIBE has no Redis routing key. Select one replica
		// consistently for this application node, independent of user channels.
		s.subClients = r.initPartitions(1, b.config.numSubscribeShards, func(int) string { return b.node.ID() })
	} else {
		r.sharded = true
		s.subClients = r.initPartitions(b.config.NumShardedPubSubPartitions, b.config.numSubscribeShards, b.pubSubPartitionHashTag)
	}
	return nil
}

func (r *clusterStreamRunner) run(_ *shardWrapper, h BrokerEventHandler) error {
	if r.broker.config.SkipPubSub {
		return nil
	}
	return r.start(h)
}

type clusterMapRunner struct {
	broker *RedisMapBroker
	clusterSubscriptions
}

func (r *clusterMapRunner) init(s *brokerShardWrapper, shard *RedisShard) error {
	b := r.broker
	r.clusterSubscriptions = clusterSubscriptions{
		shard:       shard,
		mu:          &s.subClientsMu,
		subscribed:  s.subscribed,
		cb:          b.makePubSubCallbacks(s),
		groupByNode: b.conf.GroupShardedPubSubByNode,
		name:        b.conf.Name,
		replica:     b.conf.SubscribeOnReplica,
		closeCh:     b.closeCh,
		metrics:     b.node.metrics.mapBrokerGrouped, pubsub: b.node.metrics.mapBrokerPubSub,
	}
	r.sharded = true
	s.subClients = r.initPartitions(b.conf.NumShardedPubSubPartitions, b.conf.numSubscribeShards, b.pubSubPartitionHashTag)
	return nil
}

func (r *clusterMapRunner) run(_ *brokerShardWrapper, h BrokerEventHandler) error {
	if r.broker.conf.SkipPubSub {
		return nil
	}
	return r.start(h)
}

// Cluster replica subscriptions also track slot ownership. A promotion can leave
// the socket receiving publications on the wrong role. Without grouping, each
// partition retains its own physical subscription connection.
type clusterSubscriptions struct {
	groupByNode   bool
	sharded       bool
	discoveryKeys []string
	shard         *RedisShard
	mu            *sync.Mutex
	subscribed    map[string]struct{}
	clients       [][]rueidis.DedicatedClient
	slots         []int
	cb            pubSubCallbacks
	name          string
	replica       bool
	closeCh       <-chan struct{}
	metrics       redisGroupedMetrics
	pubsub        redisPubSubMetrics
}

func (g *clusterSubscriptions) initPartitions(count, lanes int, tag func(int) string) [][]rueidis.DedicatedClient {
	g.slots = make([]int, count)
	g.discoveryKeys = make([]string, count)
	g.clients = make([][]rueidis.DedicatedClient, count)
	for i := range g.slots {
		partitionTag := tag(i)
		g.slots[i] = redispartition.TagSlot(partitionTag)
		g.discoveryKeys[i] = "{" + partitionTag + "}"
		if g.sharded {
			g.discoveryKeys[i] = g.cb.shardChannelID(i, 0, true)
		}
		g.clients[i] = make([]rueidis.DedicatedClient, lanes)
	}
	return g.clients
}

func (*clusterSubscriptions) subClientsIndex(partition int) int { return partition }

type groupedOwner struct{ primary, subscriber string }
type groupedSlotRange struct {
	first, last int
	owner       groupedOwner
}

func groupedEndpoint(msg rueidis.RedisMessage, source string) (string, error) {
	info, err := msg.ToArray()
	if err != nil || len(info) < 2 {
		return "", errors.New("invalid Redis Cluster endpoint")
	}
	host, err := info[0].ToString()
	if err != nil && !rueidis.IsRedisNil(err) {
		return "", err
	}
	if host == "" {
		host, _, err = net.SplitHostPort(source)
		if err != nil {
			return "", err
		}
	}
	port, err := info[1].AsInt64()
	if err != nil || port < 1 || port > 65535 {
		return "", errors.New("invalid Redis Cluster port")
	}
	return net.JoinHostPort(host, strconv.FormatInt(port, 10)), nil
}

func groupedRanges(rows []rueidis.RedisMessage, source string, replica bool) ([]groupedSlotRange, error) {
	ranges := make([]groupedSlotRange, 0, len(rows))
	for _, row := range rows {
		fields, err := row.ToArray()
		if err != nil || len(fields) < 3 {
			return nil, errors.New("invalid CLUSTER SLOTS range")
		}
		first, err1 := fields[0].AsInt64()
		last, err2 := fields[1].AsInt64()
		if err1 != nil || err2 != nil || first < 0 || last >= 16384 || last < first {
			return nil, errors.New("invalid CLUSTER SLOTS boundaries")
		}
		primary, err := groupedEndpoint(fields[2], source)
		if err != nil {
			return nil, err
		}
		subscriber := primary
		if replica && len(fields) > 3 {
			// Redis can return replicas in different orders on consecutive polls.
			subscriber = ""
			for _, entry := range fields[3:] {
				addr, err := groupedEndpoint(entry, source)
				if err != nil {
					return nil, err
				}
				if subscriber == "" || addr < subscriber {
					subscriber = addr
				}
			}
		}
		ranges = append(ranges, groupedSlotRange{int(first), int(last), groupedOwner{primary, subscriber}})
	}
	sort.Slice(ranges, func(i, j int) bool { return ranges[i].first < ranges[j].first })
	for i := 1; i < len(ranges); i++ {
		if ranges[i].first <= ranges[i-1].last {
			return nil, errors.New("overlapping Redis Cluster slot ranges")
		}
	}
	return ranges, nil
}

func (g *clusterSubscriptions) topology(ctx context.Context, op string) ([]groupedOwner, map[string]rueidis.Client, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultRedisIOTimeout)
	defer cancel()
	fail := func(stage string, err error) ([]groupedOwner, map[string]rueidis.Client, error) {
		if g.groupByNode {
			g.metrics.errors.WithLabelValues(g.name, op, stage).Inc()
		}
		return nil, nil, err
	}
	nodes := g.shard.client.Nodes()
	var rows []rueidis.RedisMessage
	var source string
	err := errors.New("no known Redis Cluster endpoints")
	// Use a known endpoint so a null host (as allowed by Redis) can be resolved
	// relative to the connection which served CLUSTER SLOTS.
	for addr, n := range nodes {
		rows, err = n.Do(ctx, n.B().ClusterSlots().Build()).ToArray()
		if err == nil {
			source = addr
			break
		}
	}
	if source == "" {
		return fail("cluster_slots", fmt.Errorf("reading Redis Cluster slots: %w", err))
	}
	ranges, err := groupedRanges(rows, source, g.replica)
	if err != nil {
		return fail("node_mapping", err)
	}
	if g.replica {
		for addr, n := range g.shard.replicaClient.Nodes() {
			nodes[addr] = n
		}
	}
	owners := make([]groupedOwner, len(g.slots))
	for i, slot := range g.slots {
		j := sort.Search(len(ranges), func(j int) bool { return ranges[j].last >= slot })
		if j == len(ranges) || ranges[j].first > slot {
			return fail("partition_mapping", fmt.Errorf("no Redis Cluster owner for slot %d", slot))
		}
		owner := ranges[j].owner
		if nodes[owner.subscriber] == nil {
			if g.groupByNode {
				g.metrics.unknown.WithLabelValues(g.name).Inc()
			}
			// A routed command prompts the cluster client to discover a new
			// owner on MOVED. The next poll uses the refreshed node clients.
			key := g.discoveryKeys[i]
			_ = g.shard.client.Do(ctx, g.shard.client.B().Exists().Key(key).Build()).Error()
			if g.replica {
				_ = g.shard.replicaClient.Do(ctx, g.shard.replicaClient.B().Exists().Key(key).Build()).Error()
			}
			return fail("node_mapping", fmt.Errorf("unknown Redis Cluster subscriber for slot %d", slot))
		}
		owners[i] = owner
	}
	return owners, nodes, nil
}

// Each generation has a private notification channel so closing old sockets
// cannot invalidate their replacements.
type groupedGeneration struct {
	owners []groupedOwner
	cancel context.CancelFunc
	conns  []rueidis.DedicatedClient
	wake   chan string
	wg     sync.WaitGroup
}

func (gen *groupedGeneration) notify(reason string) {
	select {
	case gen.wake <- reason:
	default:
	}
}

func (g *clusterSubscriptions) detach(gen *groupedGeneration) {
	g.mu.Lock()
	for _, row := range g.clients {
		clear(row)
	}
	g.mu.Unlock()
	gen.cancel()
	for _, conn := range gen.conns {
		conn.Close()
	}
	gen.wg.Wait()
}

func (g *clusterSubscriptions) connectOwner(ctx context.Context, gen *groupedGeneration, owner groupedOwner, client rueidis.Client, services map[string]bool, handler BrokerEventHandler) (rueidis.DedicatedClient, error) {
	conn, _ := client.Dedicate()
	gen.conns = append(gen.conns, conn)
	inbox := make(chan rueidis.PubSubMessage, pubSubProcessorBufferSize)
	wait := conn.SetPubSubHooks(rueidis.PubSubHooks{
		OnMessage: func(m rueidis.PubSubMessage) {
			if services[m.Channel] {
				return
			}
			select {
			case inbox <- m:
			default:
				g.pubsub.dropped.WithLabelValues(g.name, "client").Inc()
			}
		},
		OnSubscription: func(s rueidis.PubSubSubscription) {
			if s.Kind == "sunsubscribe" && services[s.Channel] {
				gen.notify("sunsubscribe")
			}
		},
	})
	gen.wg.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case err := <-wait:
				if err != nil && ctx.Err() == nil {
					g.pubsub.incErrors(g.name, "connection")
				}
				gen.notify("poll")
				return
			case m := <-inbox:
				if err := g.cb.handleMessage(true, handler, m.Channel, convert.StringToBytes(m.Message)); err != nil {
					g.pubsub.incErrors(g.name, "handle_client_message")
				}
			}
		}
	})
	if owner.primary != owner.subscriber {
		if err := conn.Do(ctx, conn.B().Readonly().Build()).Error(); err != nil {
			return nil, err
		}
	}
	return conn, nil
}

func (g *clusterSubscriptions) install(ctx context.Context, owners []groupedOwner, nodes map[string]rueidis.Client, handler BrokerEventHandler) (*groupedGeneration, error) {
	life, cancel := context.WithCancel(ctx)
	gen := &groupedGeneration{owners: owners, cancel: cancel, wake: make(chan string, 1)}
	ok := false
	defer func() {
		if !ok {
			g.detach(gen)
		}
	}()
	services := make(map[string]bool, len(owners))
	for i := range owners {
		services[g.cb.shardChannelID(i, 0, g.sharded)] = true
	}
	g.mu.Lock()
	channels := make([]string, 0, len(g.subscribed))
	for ch := range g.subscribed {
		channels = append(channels, ch)
	}
	g.mu.Unlock()
	byPartition := make([][]string, len(owners))
	for _, ch := range channels {
		i := consistentIndex(ch, len(owners))
		byPartition[i] = append(byPartition[i], ch)
	}
	shared := make(map[string]rueidis.DedicatedClient)
	for i, owner := range owners {
		conn := shared[owner.subscriber]
		if conn == nil {
			var err error
			conn, err = g.connectOwner(life, gen, owner, nodes[owner.subscriber], services, handler)
			if err != nil {
				return nil, err
			}
		}
		if g.groupByNode {
			shared[owner.subscriber] = conn
		}
		// Subscribe the service channel even for an idle partition. Redis
		// issues SUNSUBSCRIBE when the slot migrates away from this owner.
		names := []string{g.cb.shardChannelID(i, 0, g.sharded)}
		for _, ch := range byPartition[i] {
			names = append(names, g.cb.messageChannelID(ch))
		}
		for batch := range slices.Chunk(names, redisSubscribeBatchLimit) {
			var cmd rueidis.Completed
			if g.sharded {
				cmd = conn.B().Ssubscribe().Channel(batch...).Build()
			} else {
				cmd = conn.B().Subscribe().Channel(batch...).Build()
			}
			if err := conn.Do(life, cmd).Error(); err != nil {
				return nil, err
			}
		}
		lanes := make([][]string, len(g.clients[i]))
		for _, ch := range byPartition[i] {
			lane := index(ch, len(lanes))
			lanes[lane] = append(lanes[lane], ch)
		}
		for lane, restored := range lanes {
			if !publishResubscribed(conn, g.mu, g.clients, g.subscribed, [][]string{restored}, i, lane, g.sharded, g.cb) {
				return nil, errors.New("restoring grouped Redis subscriptions")
			}
		}
	}
	ok = true
	return gen, nil
}

func (g *clusterSubscriptions) start(handler BrokerEventHandler) error {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		select {
		case <-g.closeCh:
		case <-g.shard.closeCh:
		case <-ctx.Done():
		}
		cancel()
	}()
	owners, nodes, err := g.topology(ctx, "rebuild")
	if err != nil {
		cancel()
		return err
	}
	gen, err := g.install(ctx, owners, nodes, handler)
	if err != nil {
		cancel()
		return err
	}
	go g.monitor(ctx, gen, handler)
	return nil
}

func (g *clusterSubscriptions) monitor(ctx context.Context, gen *groupedGeneration, handler BrokerEventHandler) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	defer func() {
		if gen != nil {
			g.detach(gen)
		}
	}()
	var gap time.Time
	trigger := "poll"
	forced := false
	for {
		var wake <-chan string
		if gen != nil {
			wake = gen.wake
		}
		select {
		case <-ctx.Done():
			return
		case trigger = <-wake:
			forced = true
		case <-ticker.C:
			if gap.IsZero() && !forced {
				trigger = "poll"
			}
		}
		op := "detect"
		if gen == nil || forced {
			op = "rebuild"
		}
		owners, nodes, err := g.topology(ctx, op)
		if err != nil {
			continue
		}
		if gen != nil {
			if !forced && slices.Equal(owners, gen.owners) {
				continue
			}
			gap = time.Now()
			g.detach(gen)
			gen = nil
		}
		gen, err = g.install(ctx, owners, nodes, handler)
		if err != nil {
			if g.groupByNode {
				g.metrics.errors.WithLabelValues(g.name, "rebuild", "partition_mapping").Inc()
				g.metrics.rebuild.WithLabelValues(g.name, trigger, "error").Inc()
			}
			continue
		}
		if g.groupByNode {
			g.metrics.gap.WithLabelValues(g.name).Observe(time.Since(gap).Seconds())
			g.metrics.rebuild.WithLabelValues(g.name, trigger, "success").Inc()
		}
		gap = time.Time{}
		forced = false
	}
}
