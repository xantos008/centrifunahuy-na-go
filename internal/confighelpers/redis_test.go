// Modified by the Cedrazeka authors, 2026. See NOTICE.

package confighelpers

import (
	"strings"
	"testing"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"

	"github.com/centrifugal/centrifuge"
	"github.com/redis/rueidis"
	"github.com/stretchr/testify/require"
)

func TestGetRedisShardConfigsAWSIAMAuth(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIDEXAMPLE")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secret")

	shardConfigs, err := getRedisShardConfigs(configtypes.Redis{
		ClusterAddress: []string{"127.0.0.1:7000,127.0.0.1:7001"},
		User:           "iam-user-01",
		AWSIAMAuth:     configtypes.RedisAWSIAMAuth{Enabled: true, ServerlessCacheName: "cache-01", Region: "us-east-1"},
	}, configtypes.RedisPubSub{})
	require.NoError(t, err)
	require.Len(t, shardConfigs, 1)
	require.NotNil(t, shardConfigs[0].AuthCredentialsFn)
	creds, err := shardConfigs[0].AuthCredentialsFn(centrifuge.RedisAuthCredentialsContext{})
	require.NoError(t, err)
	require.Equal(t, "iam-user-01", creds.Username)
	require.True(t, strings.HasPrefix(creds.Password, "cache-01/?Action=connect&ResourceType=ServerlessCache&User=iam-user-01&"))
	require.False(t, creds.RefreshAfter.IsZero())
}

func TestGetRedisShardConfigsBadIAMAuth(t *testing.T) {
	_, err := getRedisShardConfigs(configtypes.Redis{
		Password:   "pass",
		GCPIAMAuth: configtypes.RedisGCPIAMAuth{Enabled: true},
	}, configtypes.RedisPubSub{})
	require.ErrorContains(t, err, "password must not be set")
}

func TestGetRedisShardConfigsReplicaClient(t *testing.T) {
	for _, cfg := range []configtypes.Redis{
		{Address: []string{"localhost:7000", "redis+cluster://localhost:7001"}},
		{ClusterAddress: []string{"localhost:7000", "localhost:7001"}},
		{SentinelAddress: []string{"localhost:26379", "localhost:26380"}, SentinelMasterName: "primary"},
	} {
		cfg.ReplicaClient.Enabled = true
		shards, err := getRedisShardConfigs(cfg, configtypes.RedisPubSub{})
		require.NoError(t, err)
		require.Len(t, shards, 2)
		for _, shard := range shards {
			require.True(t, shard.ReplicaClientEnabled)
		}
	}
}

func TestGetRedisShardConfigsPubSubConnectionBudget(t *testing.T) {
	for _, tt := range []struct {
		name       string
		partitions int
		group      bool
		pool       int
	}{
		{"default", 0, false, 0},
		{"small", 16, false, rueidis.DefaultPoolSize},
		{"maximum", 4096, false, 4100},
		{"grouped maximum", 4096, true, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			shards, err := getRedisShardConfigs(configtypes.Redis{ClusterAddress: []string{"localhost:7000"}}, configtypes.RedisPubSub{
				ShardedPubSubPartitions:  tt.partitions,
				GroupShardedPubSubByNode: tt.group,
			})
			require.NoError(t, err)
			require.Len(t, shards, 1)
			require.Equal(t, tt.pool, shards[0].BlockingPoolSize)
		})
	}
}

func TestMergeModes(t *testing.T) {
	tests := []struct {
		input    []string
		expected string
	}{
		{
			input:    []string{"cluster", "cluster", "standalone", "sentinel", "sentinel", "cluster"},
			expected: "cluster-x2,standalone,sentinel-x2,cluster",
		},
		{
			input:    []string{"standalone"},
			expected: "standalone",
		},
		{
			input:    []string{"sentinel", "sentinel", "sentinel"},
			expected: "sentinel-x3",
		},
		{
			input:    []string{"cluster", "standalone", "sentinel"},
			expected: "cluster,standalone,sentinel",
		},
		{
			input:    []string{},
			expected: "",
		},
		{
			input:    []string{"a", "a", "a", "b", "b", "c", "a"},
			expected: "a-x3,b-x2,c,a",
		},
		{
			input:    []string{"a", "b", "b", "b", "c", "c", "d", "d", "d", "d"},
			expected: "a,b-x3,c-x2,d-x4",
		},
	}

	for _, test := range tests {
		got := mergeModes(test.input)
		if got != test.expected {
			t.Errorf("mergeModes(%v) = %q; want %q", test.input, got, test.expected)
		}
	}
}
