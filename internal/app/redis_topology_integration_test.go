//go:build integration

// Modified by the Cedrazeka authors, 2026. See NOTICE.

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/websocket"
)

const redisTopologyHost = "127.0.0.1"
const redisTopologyPartitions = 16

type redisTopologyNode int

func redisTopologyPorts(t *testing.T, count int) []redisTopologyNode {
	t.Helper()
	listeners := make([]net.Listener, 0, count)
	defer func() {
		for _, listener := range listeners {
			_ = listener.Close()
		}
	}()
	ports := make([]redisTopologyNode, 0, count)
	for range count {
		listener, err := net.Listen("tcp4", redisTopologyHost+":0")
		require.NoError(t, err)
		listeners = append(listeners, listener)
		ports = append(ports, redisTopologyNode(listener.Addr().(*net.TCPAddr).Port))
	}
	return ports
}

func (n redisTopologyNode) addr() string {
	return fmt.Sprintf("%s:%d", redisTopologyHost, n)
}

func (n redisTopologyNode) run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	args = append([]string{"-e", "-p", strconv.Itoa(int(n)), "--raw"}, args...)
	out, err := exec.CommandContext(ctx, "redis-cli", args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (n redisTopologyNode) must(t *testing.T, args ...string) string {
	t.Helper()
	out, err := n.run(t, args...)
	require.NoErrorf(t, err, "%s %v returned %s", n.addr(), args, out)
	return out
}

func (n redisTopologyNode) start(t *testing.T, sentinel bool, config ...string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "redis.conf")
	settings := []string{
		"bind " + redisTopologyHost,
		fmt.Sprintf("port %d", n),
		"dir " + dir,
		"logfile " + filepath.Join(dir, "redis.log"),
		"save \"\"",
		"repl-diskless-sync-delay 0",
	}
	if sentinel {
		settings = settings[:4]
	}
	settings = append(settings, config...)
	require.NoError(t, os.WriteFile(path, []byte(strings.Join(settings, "\n")+"\n"), 0600))
	args := []string{path}
	if sentinel {
		args = append(args, "--sentinel")
	}
	cmd := exec.Command("redis-server", args...)
	var startup bytes.Buffer
	cmd.Stdout = &startup
	cmd.Stderr = &startup
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			logs, _ := os.ReadFile(filepath.Join(dir, "redis.log"))
			t.Logf("%s Redis log:\n%s%s", n.addr(), startup.String(), logs)
		}
	})
	require.Eventually(t, func() bool {
		out, err := n.run(t, "PING")
		return err == nil && out == "PONG"
	}, 10*time.Second, 100*time.Millisecond)
}

func redisTopologyEnabled(t *testing.T) {
	t.Helper()
	if os.Getenv("CEDRAZEKA_TEST_REDIS_TOPOLOGY") != "1" {
		t.Skip("run test/integration/run-redis-topology.sh")
	}
}

func redisTopologyApps(t *testing.T, redisOptions, pubSubOptions, presenceOptions string) (string, *App, *http.Client) {
	t.Helper()
	var namedPresence, namedNamespace string
	if presenceOptions != "" {
		namedPresence = fmt.Sprintf(`"presence_managers":[{"name":"named","enabled":true,"type":"redis","redis":{"prefix":"topology-named",%s%s}}],`, redisOptions, presenceOptions)
		namedNamespace = `,{"name":"named","presence_manager_name":"named","allow_subscribe_for_client":true,"presence":true}`
	}
	cfg := fmt.Sprintf(`{
		"client":{"token":{"hmac_secret_key":"secret"}},
		"http_api":{"key":"api-key"},
		"prometheus":{"enabled":true},
		"http_server":{"address":"127.0.0.1"},
		"usage_stats":{"disabled":true},
		"engine":{"type":"redis","redis":{"prefix":"topology-stream",%s%s%s}},
		"map_broker":{"type":"redis","redis":{"prefix":"topology-map",%s%s}},
		%s
		"channel":{
			"without_namespace":{"allow_subscribe_for_client":true,"presence":true,"history_size":32,"history_ttl":"10m","allow_recovery":true},
			"namespaces":[{"name":"map","subscription_type":"map","map":{"mode":"persistent"},"allow_subscribe_for_client":true}%s]
		}
	}`, redisOptions, pubSubOptions, presenceOptions, redisOptions, pubSubOptions, namedPresence, namedNamespace)
	return startRedisTopologyAppPair(t, cfg)
}

func startRedisTopologyAppPair(t *testing.T, cfg string) (string, *App, *http.Client) {
	t.Helper()
	pub, err := newTestApp(t, cfg)
	require.NoError(t, err)
	require.NoError(t, pub.Start())
	sub, err := newTestApp(t, cfg)
	require.NoError(t, err)
	require.NoError(t, sub.Start())
	return httpAddr(t, pub), sub, testHTTPClient(t)
}

func redisTopologyPublish(t *testing.T, client *http.Client, addr, channel, marker string) namedEngineReply {
	t.Helper()
	method := "publish"
	key := ""
	if strings.HasPrefix(channel, "map:") {
		method = "map_publish"
		key = `,"key":"marker"`
	}
	reply := namedEngineAPI(t, client, addr, method, fmt.Sprintf(`{"channel":%q,"data":{"marker":%q}%s}`, channel, marker, key))
	require.Nil(t, reply.Error)
	return reply
}

func redisTopologyPush(t *testing.T, ws *websocket.Conn, channel, marker string) {
	t.Helper()
	push := namedEngineRead(t, ws).GetPush()
	require.Equal(t, channel, push.GetChannel())
	require.JSONEq(t, fmt.Sprintf(`{"marker":%q}`, marker), string(push.GetPub().GetData()))
}

func redisTopologyCommandCalls(t *testing.T, node redisTopologyNode, command string) int {
	t.Helper()
	prefix := "cmdstat_" + command + ":calls="
	for line := range strings.SplitSeq(node.must(t, "INFO", "COMMANDSTATS"), "\n") {
		if count, ok := strings.CutPrefix(line, prefix); ok {
			calls, _, _ := strings.Cut(count, ",")
			value, err := strconv.Atoi(calls)
			require.NoError(t, err)
			return value
		}
	}
	return 0
}

func TestRedisTopologySentinel(t *testing.T) {
	redisTopologyEnabled(t)
	ports := redisTopologyPorts(t, 3)
	primary, replica, sentinel := ports[0], ports[1], ports[2]
	primary.start(t, false)
	replica.start(t, false, fmt.Sprintf("replicaof %s %d", redisTopologyHost, primary))
	sentinel.start(t, true, fmt.Sprintf("sentinel monitor topology %s %d 1", redisTopologyHost, primary))
	require.Eventually(t, func() bool {
		return strings.Contains(replica.must(t, "INFO", "REPLICATION"), "master_link_status:up") &&
			strings.Contains(sentinel.must(t, "SENTINEL", "REPLICAS", "topology"), replica.addr())
	}, 20*time.Second, 100*time.Millisecond)

	options := fmt.Sprintf(`"sentinel_address":[%q],"sentinel_master_name":"topology","replica_client":{"enabled":true}`, sentinel.addr())
	pub, subscriber, client := redisTopologyApps(t, options, `,"subscribe_on_replica":true`, `,"presence_read_from_replica":true,"presence_hash_field_ttl":true,"presence_user_mapping":true`)
	sub := httpAddr(t, subscriber)
	streamWS := namedEngineConnect(t, sub)
	mapWS := namedEngineConnect(t, sub)
	namedEngineSubscribe(t, streamWS, 2, "lobby", "")
	namedEngineSubscribe(t, mapWS, 2, "map:lobby", `,"type":1,"phase":2`)

	for _, prefix := range []string{"topology-stream", "topology-map"} {
		require.Empty(t, primary.must(t, "PUBSUB", "CHANNELS", prefix+"*lobby"))
		require.Contains(t, replica.must(t, "PUBSUB", "CHANNELS", prefix+"*"), "lobby")
	}
	stream := redisTopologyPublish(t, client, pub, "lobby", "sentinel")
	redisTopologyPush(t, streamWS, "lobby", "sentinel")
	redisTopologyPublish(t, client, pub, "map:lobby", "sentinel")
	redisTopologyPush(t, mapWS, "map:lobby", "sentinel")
	require.EqualValues(t, 1, stream.Result.Offset)

	namedEngineSubscribe(t, streamWS, 3, "named:room", "")
	for _, scenario := range []struct {
		channel string
		key     string
	}{
		{channel: "lobby", key: "topology-stream.presence.data.lobby"},
		{channel: "named:room", key: "topology-named.presence.data.named:room"},
	} {
		t.Run(scenario.channel, func(t *testing.T) {
			redisTopologyPresence(t, primary, replica, client, pub, scenario.channel, scenario.key)
		})
	}
}

func redisTopologyPresence(t *testing.T, primary, replica redisTopologyNode, client *http.Client, pub, channel, presenceKey string) {
	t.Helper()
	require.Eventually(t, func() bool {
		return replica.must(t, "HLEN", presenceKey) == "1"
	}, 10*time.Second, 100*time.Millisecond)
	clientID := primary.must(t, "HKEYS", presenceKey)
	require.NotEmpty(t, clientID)
	ttl, err := strconv.Atoi(primary.must(t, "HPTTL", presenceKey, "FIELDS", "1", clientID))
	require.NoError(t, err)
	require.Positive(t, ttl)
	primaryRead := redisTopologyCommandCalls(t, primary, "evalsha_ro") + redisTopologyCommandCalls(t, primary, "eval_ro")
	replicaRead := redisTopologyCommandCalls(t, replica, "evalsha_ro") + redisTopologyCommandCalls(t, replica, "eval_ro")
	body := fmt.Sprintf(`{"channel":%q}`, channel)
	presence := namedEngineAPI(t, client, pub, "presence", body)
	require.Nil(t, presence.Error)
	require.Contains(t, presence.Result.Presence, clientID)
	stats := namedEngineAPI(t, client, pub, "presence_stats", body)
	require.Nil(t, stats.Error)
	require.EqualValues(t, 1, stats.Result.NumClients)
	primaryDelta := redisTopologyCommandCalls(t, primary, "evalsha_ro") + redisTopologyCommandCalls(t, primary, "eval_ro") - primaryRead
	replicaDelta := redisTopologyCommandCalls(t, replica, "evalsha_ro") + redisTopologyCommandCalls(t, replica, "eval_ro") - replicaRead
	require.Zero(t, primaryDelta)
	require.GreaterOrEqual(t, replicaDelta, 2)
	t.Logf("Sentinel presence/presence_stats read-only script calls: primary=%d replica=%d", primaryDelta, replicaDelta)
}

type redisTopologyShard struct {
	first, last      int
	primary, replica redisTopologyNode
}

func (n redisTopologyNode) shards(t *testing.T) ([]redisTopologyShard, bool) {
	t.Helper()
	out, err := n.run(t, "--json", "CLUSTER", "SLOTS")
	if err != nil {
		return nil, false
	}
	var raw [][]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(out), &raw))
	shards := make([]redisTopologyShard, 0, len(raw))
	for _, row := range raw {
		if len(row) != 4 {
			return nil, false
		}
		var shard redisTopologyShard
		require.NoError(t, json.Unmarshal(row[0], &shard.first))
		require.NoError(t, json.Unmarshal(row[1], &shard.last))
		for i, port := range []*redisTopologyNode{&shard.primary, &shard.replica} {
			var addr []json.RawMessage
			require.NoError(t, json.Unmarshal(row[i+2], &addr))
			require.GreaterOrEqual(t, len(addr), 2)
			require.NoError(t, json.Unmarshal(addr[1], port))
		}
		shards = append(shards, shard)
	}
	return shards, true
}

func redisTopologySlotOwner(shards []redisTopologyShard, slot int) redisTopologyShard {
	for _, shard := range shards {
		if slot >= shard.first && slot <= shard.last {
			return shard
		}
	}
	return redisTopologyShard{}
}

func redisTopologyServingCluster(t *testing.T, nodes []redisTopologyNode) {
	t.Helper()
	for _, node := range nodes {
		require.Eventually(t, func() bool {
			info, err := node.run(t, "CLUSTER", "INFO")
			shards, ok := node.shards(t)
			if err != nil || !strings.Contains(info, "cluster_state:ok") || !ok || len(shards) != 3 {
				return false
			}
			replication, err := node.run(t, "INFO", "REPLICATION")
			return err == nil && (strings.Contains(replication, "master_link_status:up") ||
				strings.Contains(replication, "connected_slaves:1"))
		}, 30*time.Second, 100*time.Millisecond)
	}
}

func redisTopologyCluster(t *testing.T) []redisTopologyNode {
	t.Helper()
	ports := redisTopologyPorts(t, 12)
	nodes, busPorts := ports[:6], ports[6:]
	for i, node := range nodes {
		node.start(t, false, "cluster-enabled yes", "cluster-node-timeout 2000", fmt.Sprintf("cluster-port %d", busPorts[i]))
	}
	args := []string{"--cluster", "create"}
	for _, node := range nodes {
		args = append(args, node.addr())
	}
	args = append(args, "--cluster-replicas", "1", "--cluster-yes")
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "redis-cli", args...).CombinedOutput()
	require.NoErrorf(t, err, "creating Redis Cluster: %s", out)
	require.Contains(t, string(out), "[OK] All 16384 slots covered.")
	redisTopologyServingCluster(t, nodes)
	return nodes
}

type redisTopologySubscription struct {
	shardChannel string
	slot         int
}

func redisTopologySubscriptions(t *testing.T, nodes []redisTopologyNode, shards []redisTopologyShard) map[string]redisTopologySubscription {
	t.Helper()
	channels := make(map[string]redisTopologySubscription)
	for _, node := range nodes {
		for channel := range strings.FieldsSeq(node.must(t, "PUBSUB", "SHARDCHANNELS", "topology-*.client.*")) {
			rawSlot := node.must(t, "CLUSTER", "KEYSLOT", channel)
			slot, err := strconv.Atoi(rawSlot)
			require.NoError(t, err)
			require.Equal(t, redisTopologySlotOwner(shards, slot).replica, node, "local physical subscriber for %s", channel)
			_, name, ok := strings.Cut(channel, "}.")
			require.True(t, ok)
			require.NotContains(t, channels, name)
			channels[name] = redisTopologySubscription{shardChannel: channel, slot: slot}
		}
	}
	return channels
}

func redisTopologyShardedConnections(t *testing.T, nodes []redisTopologyNode) int {
	t.Helper()
	total := 0
	for _, node := range nodes {
		for line := range strings.SplitSeq(node.must(t, "CLIENT", "LIST"), "\n") {
			for field := range strings.FieldsSeq(line) {
				if value, ok := strings.CutPrefix(field, "ssub="); ok && value != "0" {
					total++
					break
				}
			}
		}
	}
	return total
}

func redisTopologyAttached(t *testing.T, primary, replica redisTopologyNode, subscriptions ...redisTopologySubscription) {
	t.Helper()
	require.EventuallyWithT(t, func(observation *assert.CollectT) {
		for _, sub := range subscriptions {
			replicaChannels, replicaErr := replica.run(t, "PUBSUB", "SHARDCHANNELS", sub.shardChannel)
			primaryChannels, primaryErr := primary.run(t, "PUBSUB", "SHARDCHANNELS", sub.shardChannel)
			assert.NoError(observation, replicaErr)
			assert.NoError(observation, primaryErr)
			assert.Equalf(observation, sub.shardChannel, replicaChannels, "replica %s slot %d", replica.addr(), sub.slot)
			assert.Emptyf(observation, primaryChannels, "primary %s slot %d", primary.addr(), sub.slot)
		}
	}, 25*time.Second, 100*time.Millisecond)
}

func redisTopologyMoveSlot(t *testing.T, slot int, from, to redisTopologyShard, shards []redisTopologyShard) {
	t.Helper()
	src := from.primary.must(t, "CLUSTER", "MYID")
	dst := to.primary.must(t, "CLUSTER", "MYID")
	raw := strconv.Itoa(slot)
	require.Equal(t, "OK", to.primary.must(t, "CLUSTER", "SETSLOT", raw, "IMPORTING", src))
	require.Equal(t, "OK", from.primary.must(t, "CLUSTER", "SETSLOT", raw, "MIGRATING", dst))
	for key := range strings.FieldsSeq(from.primary.must(t, "CLUSTER", "GETKEYSINSLOT", raw, "1000")) {
		require.Equal(t, "OK", from.primary.must(t, "MIGRATE", redisTopologyHost, strconv.Itoa(int(to.primary)), key, "0", "3000"))
	}
	for _, primary := range []redisTopologyNode{to.primary, from.primary} {
		require.Equal(t, "OK", primary.must(t, "CLUSTER", "SETSLOT", raw, "NODE", dst))
	}
	for _, shard := range shards {
		if shard.primary != to.primary && shard.primary != from.primary {
			require.Equal(t, "OK", shard.primary.must(t, "CLUSTER", "SETSLOT", raw, "NODE", dst))
		}
	}
}

func redisTopologyComparePlacement(t *testing.T, owner redisTopologyNode, stream, mapChannel string, slot int) {
	t.Helper()
	keys := owner.must(t, "CLUSTER", "GETKEYSINSLOT", strconv.Itoa(slot), "1000")
	require.Regexp(t, fmt.Sprintf(`(?m)^topology-stream\.stream\.[^\n]*%s$`, stream), keys)
	require.Regexp(t, fmt.Sprintf(`(?m)^topology-map:stream:[^\n]*%s$`, mapChannel), keys)
	require.Regexp(t, fmt.Sprintf(`(?m)^topology-map:state:[^\n]*%s$`, mapChannel), keys)
}

func TestRedisTopologyClusterRegularPubSub(t *testing.T) {
	redisTopologyEnabled(t)
	nodes := redisTopologyCluster(t)
	seed := nodes[0]
	cfg := fmt.Sprintf(`{
		"client":{"token":{"hmac_secret_key":"secret"}},
		"http_api":{"key":"api-key"},
		"http_server":{"address":"127.0.0.1"},
		"usage_stats":{"disabled":true},
		"engine":{"type":"redis","redis":{"prefix":"topology-regular","cluster_address":[%q],
			"replica_client":{"enabled":true},"subscribe_on_replica":true}},
		"channel":{"without_namespace":{"allow_subscribe_for_client":true}}
	}`, seed.addr())
	pub, sub, client := startRedisTopologyAppPair(t, cfg)
	ws := namedEngineConnect(t, httpAddr(t, sub))
	const channel = "regular-stream"
	namedEngineSubscribe(t, ws, 2, channel, "")

	findReplica := func() redisTopologyNode {
		var receiving redisTopologyNode
		require.EventuallyWithT(t, func(observation *assert.CollectT) {
			var subscribers []redisTopologyNode
			for _, node := range nodes {
				channels, err := node.run(t, "PUBSUB", "CHANNELS", "topology-regular.client.*")
				if assert.NoError(observation, err) && channels != "" {
					subscribers = append(subscribers, node)
					replication, err := node.run(t, "INFO", "REPLICATION")
					assert.NoError(observation, err)
					assert.Containsf(observation, replication, "role:slave", "ordinary subscriber at %s", node.addr())
				}
			}
			if assert.Len(observation, subscribers, 1) {
				receiving = subscribers[0]
			}
		}, 25*time.Second, 100*time.Millisecond)
		return receiving
	}
	initialReplica := findReplica()
	redisTopologyPublish(t, client, pub, channel, "before")
	redisTopologyPush(t, ws, channel, "before")

	require.Equal(t, "OK", initialReplica.must(t, "CLUSTER", "FAILOVER"))
	require.Eventually(t, func() bool {
		info, err := initialReplica.run(t, "INFO", "REPLICATION")
		return err == nil && strings.Contains(info, "role:master")
	}, 25*time.Second, 100*time.Millisecond)
	require.NotEqual(t, initialReplica, findReplica())
	redisTopologyPublish(t, client, pub, channel, "after-failover")
	redisTopologyPush(t, ws, channel, "after-failover")
}

func TestRedisTopologyCluster(t *testing.T) {
	redisTopologyEnabled(t)
	connections := make(map[bool]int, 2)
	for _, grouped := range []bool{false, true} {
		t.Run(fmt.Sprintf("grouped=%t", grouped), func(t *testing.T) {
			nodes := redisTopologyCluster(t)
			seed := nodes[0]
			shards, ok := seed.shards(t)
			require.True(t, ok)
			options := fmt.Sprintf(`"cluster_address":[%q],"replica_client":{"enabled":true}`, seed.addr())
			pubSub := fmt.Sprintf(`,"subscribe_on_replica":true,"sharded_pub_sub_partitions":%d,"use_precomputed_partition_tags":true,"group_sharded_pub_sub_by_node":%t`, redisTopologyPartitions, grouped)
			pub, subscriber, client := redisTopologyApps(t, options, pubSub, "")
			sub := httpAddr(t, subscriber)
			streamWS := namedEngineConnect(t, sub)
			mapWS := namedEngineConnect(t, sub)
			for i := uint32(0); i < 32; i++ {
				namedEngineSubscribe(t, streamWS, i+2, fmt.Sprintf("stream-%d", i), "")
				namedEngineSubscribe(t, mapWS, i+2, fmt.Sprintf("map:room-%d", i), `,"type":1,"phase":2`)
			}
			subscriptions := redisTopologySubscriptions(t, nodes, shards)
			require.Len(t, subscriptions, 64)
			connections[grouped] = redisTopologyShardedConnections(t, nodes)
			t.Logf("grouped=%t sharded Redis connections=%d", grouped, connections[grouped])
			expectedConnections := redisTopologyPartitions * 2 * 2
			if grouped {
				// One connection per owner, broker and server.
				expectedConnections = len(shards) * 2 * 2
			}
			require.Equal(t, expectedConnections, connections[grouped])

			// Pick a slot used by both brokers so one reshard moves both persisted streams.
			streamBySlot := make(map[int]string)
			for i := range 32 {
				channel := fmt.Sprintf("stream-%d", i)
				streamBySlot[subscriptions[channel].slot] = channel
			}
			var stream, mapChannel string
			for i := range 32 {
				candidate := fmt.Sprintf("map:room-%d", i)
				if previous := streamBySlot[subscriptions[candidate].slot]; previous != "" {
					stream, mapChannel = previous, candidate
					break
				}
			}
			require.NotEmpty(t, stream)
			streamSub, mapSub := subscriptions[stream], subscriptions[mapChannel]
			slot := streamSub.slot
			require.Equal(t, slot, mapSub.slot)
			owner := redisTopologySlotOwner(shards, slot)
			require.NotZero(t, owner.replica)

			originalStream := redisTopologyPublish(t, client, pub, stream, "before")
			redisTopologyPush(t, streamWS, stream, "before")
			originalMap := redisTopologyPublish(t, client, pub, mapChannel, "before")
			redisTopologyPush(t, mapWS, mapChannel, "before")
			require.EqualValues(t, 1, originalStream.Result.Offset)
			require.EqualValues(t, 1, originalMap.Result.Offset)
			redisTopologyComparePlacement(t, owner.primary, stream, mapChannel, slot)

			require.Equal(t, "OK", owner.replica.must(t, "CLUSTER", "FAILOVER"))
			require.Eventually(t, func() bool {
				current, ok := seed.shards(t)
				currentOwner := redisTopologySlotOwner(current, slot)
				if ok && currentOwner.primary == owner.replica && currentOwner.replica == owner.primary {
					shards = current
					return true
				}
				return false
			}, 30*time.Second, 100*time.Millisecond)
			promoted := redisTopologySlotOwner(shards, slot)
			redisTopologyAttached(t, promoted.primary, promoted.replica, streamSub, mapSub)
			redisTopologyComparePlacement(t, promoted.primary, stream, mapChannel, slot)
			redisTopologyPublish(t, client, pub, stream, "after-failover")
			redisTopologyPush(t, streamWS, stream, "after-failover")
			redisTopologyPublish(t, client, pub, mapChannel, "after-failover")
			redisTopologyPush(t, mapWS, mapChannel, "after-failover")

			var destination redisTopologyShard
			for _, candidate := range shards {
				if candidate.primary != promoted.primary {
					destination = candidate
					break
				}
			}
			require.NotZero(t, destination.replica)
			redisTopologyMoveSlot(t, slot, promoted, destination, shards)
			require.Eventually(t, func() bool {
				current, ok := seed.shards(t)
				return ok && redisTopologySlotOwner(current, slot).primary == destination.primary
			}, 20*time.Second, 100*time.Millisecond)
			redisTopologyAttached(t, destination.primary, destination.replica, streamSub, mapSub)
			require.Empty(t, promoted.replica.must(t, "PUBSUB", "SHARDCHANNELS", streamSub.shardChannel))
			require.Empty(t, promoted.replica.must(t, "PUBSUB", "SHARDCHANNELS", mapSub.shardChannel))
			redisTopologyComparePlacement(t, destination.primary, stream, mapChannel, slot)
			lastStream := redisTopologyPublish(t, client, pub, stream, "after-reshard")
			redisTopologyPush(t, streamWS, stream, "after-reshard")
			lastMap := redisTopologyPublish(t, client, pub, mapChannel, "after-reshard")
			redisTopologyPush(t, mapWS, mapChannel, "after-reshard")

			require.EqualValues(t, 3, lastStream.Result.Offset)
			require.Equal(t, originalStream.Result.Epoch, lastStream.Result.Epoch)
			require.EqualValues(t, 3, lastMap.Result.Offset)
			require.Equal(t, originalMap.Result.Epoch, lastMap.Result.Epoch)
			reconnect := namedEngineConnect(t, sub)
			recovered := namedEngineSubscribe(t, reconnect, 2, stream, fmt.Sprintf(`,"recoverable":true,"recover":true,"offset":%d,"epoch":%q`, originalStream.Result.Offset, originalStream.Result.Epoch))
			require.True(t, recovered.Recovered)
			require.Len(t, recovered.Publications, 2)
			require.EqualValues(t, 2, recovered.Publications[0].Offset)
			require.EqualValues(t, 3, recovered.Publications[1].Offset)
			require.JSONEq(t, `{"marker":"after-failover"}`, string(recovered.Publications[0].Data))
			require.JSONEq(t, `{"marker":"after-reshard"}`, string(recovered.Publications[1].Data))

			replayed := namedEngineSubscribe(t, reconnect, 3, mapChannel, fmt.Sprintf(`,"type":1,"phase":1,"recover":true,"offset":%d,"epoch":%q`, originalMap.Result.Offset, originalMap.Result.Epoch))
			require.Zero(t, replayed.Phase)
			require.True(t, replayed.WasRecovering)
			require.True(t, replayed.Recovered)
			require.Len(t, replayed.Publications, 2)
			require.Equal(t, "marker", replayed.Publications[0].Key)
			require.Equal(t, "marker", replayed.Publications[1].Key)
			require.JSONEq(t, `{"marker":"after-failover"}`, string(replayed.Publications[0].Data))
			require.JSONEq(t, `{"marker":"after-reshard"}`, string(replayed.Publications[1].Data))
			state := namedEngineAPI(t, client, sub, "map_read_state", fmt.Sprintf(`{"channel":%q,"limit":8}`, mapChannel))
			require.Nil(t, state.Error)
			require.Len(t, state.Result.Entries, 1)
			require.JSONEq(t, `{"marker":"after-reshard"}`, string(state.Result.Entries[0].Data))
			redisTopologyMetrics(t, subscriber, grouped)
		})
	}
	if len(connections) == 2 {
		require.Less(t, connections[true], connections[false])
	}
}

func redisTopologyMetrics(t *testing.T, app *App, grouped bool) {
	t.Helper()
	for _, subsystem := range []string{"broker", "map_broker"} {
		prefix := brand.Ident() + "_" + subsystem + "_redis_node_grouped_"
		require.Eventually(t, func() bool {
			all := scrapePrometheusMetrics(t, app)
			var successes float64
			var gapSamples uint64
			for suffix, labels := range map[string]map[string][]string{
				"topology_rebuild_count": {
					"trigger": {"poll", "sunsubscribe"},
					"result":  {"success", "error"},
				},
				"topology_error_count": {
					"op":    {"detect", "rebuild"},
					"stage": {"cluster_slots", "node_mapping", "partition_mapping"},
				},
				"unknown_slot_owner_count":    {},
				"topology_change_gap_seconds": {},
			} {
				family := all[prefix+suffix]
				samples := family.GetMetric()
				if !grouped {
					require.Empty(t, samples, prefix+suffix)
					continue
				}
				// A single configured broker can emit at most one sample per value combination.
				require.LessOrEqual(t, len(samples), 6, prefix+suffix)
				for _, sample := range samples {
					actualLabels := make(map[string]string, len(sample.GetLabel()))
					for _, label := range sample.GetLabel() {
						actualLabels[label.GetName()] = label.GetValue()
					}
					require.Contains(t, actualLabels, "broker_name", prefix+suffix)
					require.Contains(t, []string{"", "default"}, actualLabels["broker_name"])
					delete(actualLabels, "broker_name")
					require.Len(t, actualLabels, len(labels), prefix+suffix)
					for key, values := range labels {
						require.Contains(t, values, actualLabels[key], prefix+suffix)
					}
					if suffix == "topology_rebuild_count" && actualLabels["result"] == "success" {
						require.Equal(t, dto.MetricType_COUNTER, family.GetType())
						successes += sample.GetCounter().GetValue()
					}
					if suffix == "topology_change_gap_seconds" {
						require.Equal(t, dto.MetricType_HISTOGRAM, family.GetType())
						gapSamples += sample.GetHistogram().GetSampleCount()
					}
				}
			}
			return !grouped || (successes >= 2 && gapSamples >= 2)
		}, 15*time.Second, 100*time.Millisecond, subsystem)
	}
}
