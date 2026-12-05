// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const publishDebounceConfig = `{
	"client":{"token":{"hmac_secret_key":"test-key"}},
	"channel":{
		"without_namespace":{"allow_subscribe_for_client":true,"allow_publish_for_client":true,"publication_data_format":%q},
		"namespaces":[
			{"name":"cursors","allow_subscribe_for_client":true,"allow_publish_for_client":true,
				"client_publish_debounce_interval":"173ms","publication_data_format":%q},
			{"name":"maps","allow_subscribe_for_client":true,"subscription_type":"map",
				"client_publish_debounce_interval":"173ms","publication_data_format":%q,
				"map":{"mode":"ephemeral","key_ttl":"1m","allow_publish_for_client":true}}
		]
	},
	"http_server":{"address":"127.0.0.1"},
	"usage_stats":{"disabled":true}
}`

func TestAppPublishDebounceSubscribeResult(t *testing.T) {
	a, err := newTestApp(t, fmt.Sprintf(publishDebounceConfig, "json", "json", "json"))
	require.NoError(t, err)
	require.NoError(t, a.Start())
	ws := connectRateLimitClient(t, a)
	for id, tt := range []struct {
		channel      string
		subType      int
		wantInterval uint32
	}{
		{channel: "cursors:room", wantInterval: 173},
		{channel: "maps:room", subType: 1, wantInterval: 173},
		{channel: "plain"},
	} {
		reply := rateLimitCommand(t, ws, fmt.Sprintf(
			`{"id":%d,"subscribe":{"channel":%q,"type":%d}}`, id+2, tt.channel, tt.subType))
		require.Nil(t, reply.Error)
		require.NotNil(t, reply.Subscribe)
		require.Equal(t, tt.wantInterval, reply.Subscribe.PublishDebounce)
	}
}

func TestAppPublishDebounceJavaScript(t *testing.T) {
	sdk := os.Getenv("TEST_CENTRIFUGE_JS_PACKAGE")
	if sdk == "" {
		t.Skip("set TEST_CENTRIFUGE_JS_PACKAGE to an extracted centrifuge 5.6.0 or 5.8.0 npm package directory")
	}
	sdk, err := filepath.Abs(sdk)
	require.NoError(t, err)
	for _, encoding := range []string{"json", "protobuf"} {
		t.Run(encoding, func(t *testing.T) {
			dataFormat := "json"
			if encoding == "protobuf" {
				dataFormat = "binary"
			}
			a, err := newTestApp(t, fmt.Sprintf(publishDebounceConfig, dataFormat, dataFormat, dataFormat))
			require.NoError(t, err)
			require.NoError(t, a.Start())
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			result, err := exec.CommandContext(ctx, "node",
				"../../test/compat/javascript/publish-debounce.cjs", sdk, encoding,
				"ws://"+httpAddr(t, a)+"/connection/websocket", hmacToken(t, "test-key", "")).CombinedOutput()
			require.NoError(t, err, "%s", result)
		})
	}
}
