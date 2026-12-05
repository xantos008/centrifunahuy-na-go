// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package cli

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
)

func TestConfigDocNamedEngines(t *testing.T) {
	fields := make(map[string]FieldDoc)
	var collect func([]FieldDoc)
	collect = func(docs []FieldDoc) {
		for _, doc := range docs {
			fields[doc.Field] = doc
			collect(doc.Children)
		}
	}
	docs := documentStruct(config.Config{}, "", 1)
	collect(docs)
	require.NotContains(t, fields, "channelPatterns")
	for _, path := range []string{"brokers", "presence_managers", "map_brokers"} {
		require.Equal(t, "[]", fields[path].Default)
		require.Equal(t, configDocEnvName(path), fields[path].Env)
		require.Contains(t, fields, path+"[].name")
		require.Empty(t, fields[path+"[].name"].Env)
		require.Contains(t, namedArrayEnvVars(), fields[path].Env)
	}
	require.Equal(t, brand.EnvVar("BROKERS_<NAME>_POSTGRES_DSN"), fields["brokers[].postgres.dsn"].Env)
	require.Equal(t, brand.EnvVar("PRESENCE_MANAGERS_<NAME>_REDIS_TLS_KEY_PEM"), fields["presence_managers[].redis.tls.key_pem"].Env)
	require.Equal(t, brand.EnvVar("MAP_BROKERS_<NAME>_REDIS_ADDRESS"), fields["map_brokers[].redis.address"].Env)
	require.Equal(t, brand.EnvVar("CONTROLLER_NATS_URL"), fields["controller.nats.url"].Env)
	require.Contains(t, convertDocsToMarkdown(docs, "brokers", 0, true), brand.EnvVar("BROKERS_<NAME>_POSTGRES_DSN"))
}
