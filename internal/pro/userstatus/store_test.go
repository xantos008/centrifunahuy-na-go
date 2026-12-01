// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package userstatus

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/redis/rueidis"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestRedisUserStatus(t *testing.T) {
	ports := os.Getenv("CEDRAZEKA_TEST_USER_STATUS_REDIS_PORTS")
	if ports == "" {
		t.Skip("requires disposable Redis instances on loopback ports")
	}
	var addresses []string
	for _, port := range strings.Split(ports, ",") {
		n, err := strconv.Atoi(port)
		require.NoError(t, err)
		require.Positive(t, n)
		require.LessOrEqual(t, n, 65535)
		addresses = append(addresses, net.JoinHostPort("127.0.0.1", port))
	}
	cluster := os.Getenv("CEDRAZEKA_TEST_USER_STATUS_REDIS_CLUSTER") == "1"
	redis := configtypes.Redis{Address: addresses}
	if cluster {
		redis.ClusterAddress = []string{strings.Join(addresses, ",")}
		redis.User = os.Getenv("CEDRAZEKA_TEST_USER_STATUS_REDIS_USER")
		redis.Password = os.Getenv("CEDRAZEKA_TEST_USER_STATUS_REDIS_PASSWORD")
	}

	const expire = 2 * time.Second
	conf := configtypes.RedisPrefixed{
		Prefix: fmt.Sprintf("status-test-%d", time.Now().UnixNano()),
		Redis:  redis,
	}
	writer, err := New(conf, expire)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, writer.Close(t.Context())) })
	reader, err := New(conf, expire)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reader.Close(t.Context())) })

	if cluster {
		require.NotEqual(t, clusterSlot(t, writer, "test-1"), clusterSlot(t, writer, "test-2"))
	}

	users := []string{"test-2", "missing", "test-1", "test-2"}
	require.NoError(t, writer.Update(t.Context(), []string{"test-1", "test-2"}, "working"))
	statuses, err := reader.Get(t.Context(), users)
	require.NoError(t, err)
	require.Len(t, statuses, len(users))
	require.Equal(t, "test-2", statuses[0].User)
	require.Positive(t, statuses[0].Active)
	require.Equal(t, statuses[0].Active, statuses[0].Online)
	require.Equal(t, "working", statuses[0].State)
	require.Equal(t, Status{User: "missing"}, statuses[1])
	require.Equal(t, "test-1", statuses[2].User)
	require.Equal(t, statuses[0], statuses[3])
	start := statuses[2]
	require.Positive(t, start.Active)
	require.Equal(t, start.Active, start.Online)
	require.Equal(t, "working", start.State)
	require.NoError(t, writer.Update(t.Context(), []string{"test-1"}, ""))

	statuses, err = reader.Get(t.Context(), []string{"test-1"})
	require.NoError(t, err)
	start = statuses[0]
	require.Equal(t, "working", start.State)

	// A second must elapse for a Unix timestamp to change. Renewal should
	// preserve activity and extend the TTL past the original expiry.
	time.Sleep(1100 * time.Millisecond)
	require.NoError(t, writer.UpdateOnline(t.Context(), []string{"test-1", "online-only"}))
	statuses, err = reader.Get(t.Context(), []string{"test-1", "online-only"})
	require.NoError(t, err)
	require.Equal(t, start.Active, statuses[0].Active)
	require.Greater(t, statuses[0].Online, start.Online)
	require.Equal(t, "working", statuses[0].State)
	require.Zero(t, statuses[1].Active)
	require.Empty(t, statuses[1].State)
	require.Positive(t, statuses[1].Online)

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		statuses, err := reader.Get(t.Context(), []string{"test-1", "test-2"})
		require.NoError(c, err)
		require.Equal(c, start.Active, statuses[0].Active)
		require.Equal(c, Status{User: "test-2"}, statuses[1])
	}, expire, 20*time.Millisecond)

	require.NoError(t, writer.Update(t.Context(), []string{"test-2"}, "working"))
	require.NoError(t, writer.Delete(t.Context(), []string{"test-1", "test-2", "missing"}))
	statuses, err = reader.Get(t.Context(), []string{"test-1", "test-2", "missing"})
	require.NoError(t, err)
	require.Equal(t, []Status{{User: "test-1"}, {User: "test-2"}, {User: "missing"}}, statuses)
}

func clusterSlot(t *testing.T, store *Store, user string) int64 {
	t.Helper()
	digest := sha256.Sum256([]byte(user))
	key := store.prefix + hex.EncodeToString(digest[:])
	result := store.shards[0].RunOp(func(client rueidis.Client) rueidis.RedisResult {
		return client.Do(t.Context(), client.B().ClusterKeyslot().Key(key).Build())
	})
	slot, err := result.AsInt64()
	require.NoError(t, err)
	return slot
}

func TestUserStatusLimits(t *testing.T) {
	require.NoError(t, ValidateUsers([]string{strings.Repeat("x", MaxUserBytes)}))
	require.ErrorIs(t, ValidateUsers(nil), ErrInvalidUsers)
	require.ErrorIs(t, ValidateUsers([]string{"valid", ""}), ErrInvalidUsers)
	require.ErrorIs(t, ValidateUsers([]string{strings.Repeat("x", MaxUserBytes+1)}), ErrInvalidUsers)
	require.ErrorIs(t, ValidateUsers(make([]string, MaxUsers+1)), ErrInvalidUsers)
}
