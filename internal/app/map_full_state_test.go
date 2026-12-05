// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/cristalhq/jwt/v5"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/jwtverify"
)

const mapFullStateConfig = `{
	"http_server":{"address":"127.0.0.1"},
	"http_api":{"key":"api-key"},
	"client":{"token":{"hmac_secret_key":"test-key"}},
	"map_broker":{"type":"memory","cache":{"enabled":true}},
	"channel":{"namespaces":[
		{"name":"maps","subscription_type":"map","allow_tags_filter":true,
			"map":{"mode":"persistent","full_state_channel_prefix":"frames:","full_state_tick_interval":%q}},
		{"name":"frames","allow_subscribe_for_client":true,"allow_tags_filter":true,"allowed_delta_types":["fossil"]}
	]},
	"usage_stats":{"disabled":true}
}`

func TestAppMapFullState(t *testing.T) {
	for _, format := range []string{"json", "protobuf"} {
		t.Run(format, func(t *testing.T) {
			// Trigger ticks explicitly while still exercising the entire subscription path.
			a, err := newTestApp(t, fmt.Sprintf(mapFullStateConfig, "1h"))
			require.NoError(t, err)
			require.NoError(t, a.Start())
			const source, derived = "maps:room", "frames:maps:room"
			publish := func(key string, data []byte) {
				t.Helper()
				_, err := a.node.MapPublish(t.Context(), source, key, centrifuge.MapPublishOptions{Data: data})
				require.NoError(t, err)
				require.Eventually(t, func() bool {
					state, err := a.fullStateCache(source).ReadState(t.Context(), source, centrifuge.MapReadStateOptions{
						Key: key, Limit: -1, AllowCached: true,
					})
					return err == nil && len(state.Publications) == 1 && string(state.Publications[0].Data) == string(data)
				}, time.Second, time.Millisecond)
			}
			value := func(n int) []byte {
				return fmt.Appendf(nil, `{"state":%q,"version":%d}`, strings.Repeat("метео", 128), n)
			}
			frame := func(n int) []byte {
				return fmt.Appendf(nil, `[["a",%s],["z",true]]`, value(n))
			}
			publish("z", []byte("true"))
			publish("a", value(1))

			negotiated := connectBandwidthDelta(t, a, format)
			requireMapFullStateSnapshot(t, negotiated, 2, derived, "fossil", frame(1))
			publish("a", value(2))
			joining := connectBandwidthDelta(t, a, format)
			requireMapFullStateSnapshot(t, joining, 2, derived, "fossil", frame(2))
			legacy := connectBandwidthDelta(t, a, format)
			requireMapFullStateSnapshot(t, legacy, 2, derived, "", frame(2))

			// A normal publication to the derived channel cannot replace any base.
			_, err = a.node.Publish(derived, []byte(`"ordinary message"`), centrifuge.WithDelta(true))
			require.NoError(t, err)
			group := a.mapFullState.groups[0]
			state := group.channel(derived, source)
			tick := func() { group.tick(t.Context(), state, time.Now(), true) }
			tick()
			requireBandwidthDeltaPublication(t, negotiated, derived, "", frame(1), frame(2), true, true)
			requireBandwidthDeltaPublication(t, joining, derived, "", nil, frame(2), true, false)
			requireBandwidthDeltaPublication(t, legacy, derived, "", nil, frame(2), false, false)

			tick() // unchanged state must not enqueue another frame.
			publish("a", value(3))
			tick()
			requireBandwidthDeltaPublication(t, negotiated, derived, "", frame(2), frame(3), true, true)
			requireBandwidthDeltaPublication(t, joining, derived, "", frame(2), frame(3), true, true)
			requireBandwidthDeltaPublication(t, legacy, derived, "", nil, frame(3), false, false)

			publish("a", []byte{0xff})
			ch := connectBandwidthDelta(t, a, format)
			requireMapFullStateError(t, ch, &protocol.SubscribeRequest{Channel: derived, Delta: "fossil"}, centrifuge.ErrorInternal)
			tick()
			publish("a", value(4))
			tick()
			requireBandwidthDeltaPublication(t, negotiated, derived, "", frame(3), frame(4), true, true)
			requireBandwidthDeltaPublication(t, joining, derived, "", frame(3), frame(4), true, true)
			requireBandwidthDeltaPublication(t, legacy, derived, "", nil, frame(4), false, false)

			_, err = a.node.MapRemove(t.Context(), source, "a", centrifuge.MapRemoveOptions{})
			require.NoError(t, err)
			require.Eventually(t, func() bool {
				result, err := a.fullStateCache(source).ReadState(t.Context(), source, centrifuge.MapReadStateOptions{Limit: -1, AllowCached: true})
				return err == nil && len(result.Publications) == 1 && result.Publications[0].Key == "z"
			}, time.Second, time.Millisecond)
			tick()
			requireBandwidthDeltaPublication(t, negotiated, derived, "", nil, []byte(`[["z",true]]`), true, false)

			requireMapFullStateError(t, ch, &protocol.SubscribeRequest{Channel: "frames:other:secret"}, centrifuge.ErrorUnknownChannel)
			requireMapFullStateError(t, ch, &protocol.SubscribeRequest{
				Channel: derived, Tf: &protocol.FilterNode{Cmp: "eq", Key: "scope", Val: "limited"},
			}, centrifuge.ErrorPermissionDenied)

			// A failed first snapshot does not retain a ticker or a cache pin.
			const badSource, badTarget = "maps:invalid-data", "frames:maps:invalid-data"
			_, err = a.node.MapPublish(t.Context(), badSource, "binary", centrifuge.MapPublishOptions{Data: []byte{0xff}})
			require.NoError(t, err)
			requireMapFullStateError(t, ch, &protocol.SubscribeRequest{Channel: badTarget}, centrifuge.ErrorInternal)
			channels := fullStateChannels(group)
			require.Len(t, channels, 1)
			require.Same(t, state, channels[derived])

			// Active local subscribers keep the source pinned through the idle grace.
			for _, c := range []*bandwidthDeltaClient{negotiated, joining, legacy} {
				require.NoError(t, c.ws.Close())
			}
			require.Eventually(t, func() bool {
				return a.node.Hub().NumSubscribers(derived) == 0
			}, time.Second, time.Millisecond)
			now := time.Now()
			group.tick(t.Context(), state, now, false)
			group.tick(t.Context(), state, now.Add(fullStateIdle-time.Second), false)
			require.Same(t, state, fullStateChannels(group)[derived])
			group.tick(t.Context(), state, now.Add(fullStateIdle), false)
			require.Empty(t, fullStateChannels(group))
		})
	}
}

func TestAppMapFullStateAuthorization(t *testing.T) {
	cfg := fmt.Sprintf(mapFullStateConfig, "1h")
	cfg = strings.Replace(cfg, `"allow_subscribe_for_client":true`, `"allow_subscribe_for_client":false`, 1)
	a, err := newTestApp(t, cfg)
	require.NoError(t, err)
	require.NoError(t, a.Start())
	const channel = "frames:maps:room"
	c := connectBandwidthDelta(t, a, "json")
	requireMapFullStateError(t, c, &protocol.SubscribeRequest{Channel: channel}, centrifuge.ErrorPermissionDenied)

	signer, err := jwt.NewSignerHS(jwt.HS256, []byte("test-key"))
	require.NoError(t, err)
	filtered, err := jwt.NewBuilder(signer).Build(jwtverify.SubscribeTokenClaims{
		RegisteredClaims: jwt.RegisteredClaims{Subject: "user"},
		Channel:          channel,
		SubscribeOptions: jwtverify.SubscribeOptions{
			// The match would succeed against a publication with no tags. It
			// must not allow the caller to receive an unrestricted aggregate.
			ServerTagsFilter: json.RawMessage(`{"key":"scope","cmp":"nex"}`),
		},
	})
	require.NoError(t, err)
	requireMapFullStateError(t, c, &protocol.SubscribeRequest{
		Channel: channel, Token: filtered.String(),
	}, centrifuge.ErrorPermissionDenied)
	group := a.mapFullState.groups[0]
	require.Empty(t, fullStateChannels(group))

	result := c.command(t, &protocol.Command{Id: 4, Subscribe: &protocol.SubscribeRequest{
		Channel: channel, Token: hmacToken(t, "test-key", channel),
	}}).GetSubscribe()
	require.Len(t, result.GetPublications(), 1)
	require.Equal(t, "[]", string(result.Publications[0].Data))
}

func fullStateChannels(group *fullStateGroup) map[string]*fullStateChannel {
	group.mu.Lock()
	defer group.mu.Unlock()
	return maps.Clone(group.channels)
}

func requireMapFullStateSnapshot(t *testing.T, c *bandwidthDeltaClient, id uint32, channel, delta string, want []byte) {
	t.Helper()
	result := c.command(t, &protocol.Command{Id: id, Subscribe: &protocol.SubscribeRequest{
		Channel: channel, Delta: delta, Recover: true, Positioned: true, Recoverable: true, Offset: 123, Epoch: "old",
	}}).GetSubscribe()
	require.NotNil(t, result)
	require.Equal(t, delta != "", result.GetDelta())
	require.False(t, result.GetPositioned())
	require.False(t, result.GetRecoverable())
	require.False(t, result.GetWasRecovering())
	require.False(t, result.GetRecovered())
	require.Zero(t, result.GetOffset())
	require.Empty(t, result.GetEpoch())
	require.Len(t, result.Publications, 1)
	pub := result.Publications[0]
	require.False(t, pub.Delta)
	data := []byte(pub.Data)
	if c.json && delta != "" {
		var decoded string
		require.NoError(t, json.Unmarshal(data, &decoded))
		data = []byte(decoded)
	}
	require.Equal(t, want, data)
}

func requireMapFullStateError(t *testing.T, c *bandwidthDeltaClient, req *protocol.SubscribeRequest, want *centrifuge.Error) {
	t.Helper()
	cmd := &protocol.Command{Id: 3, Subscribe: req}
	data, err := c.encoder.Encode(cmd)
	require.NoError(t, err)
	require.NoError(t, c.ws.WriteMessage(c.messageType, data))
	reply := c.next(t)
	require.Equal(t, cmd.Id, reply.GetId())
	require.Nil(t, reply.GetSubscribe())
	require.Equal(t, want.Code, reply.GetError().GetCode())
}

func TestAppMapFullStateJavaScript(t *testing.T) {
	sdk := os.Getenv("TEST_CENTRIFUGE_JS_PACKAGE")
	if sdk == "" {
		t.Skip("set TEST_CENTRIFUGE_JS_PACKAGE to an extracted centrifuge npm package directory")
	}
	sdk, err := filepath.Abs(sdk)
	require.NoError(t, err)
	a, err := newTestApp(t, fmt.Sprintf(mapFullStateConfig, "10ms"))
	require.NoError(t, err)
	require.NoError(t, a.Start())
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	addr := httpAddr(t, a)
	result, err := exec.CommandContext(ctx, "node", "../../test/compat/javascript/map-full-state.cjs",
		sdk, addr, hmacToken(t, "test-key", "")).CombinedOutput()
	require.NoError(t, err, "%s", result)
}

func BenchmarkMapFullStateSnapshot(b *testing.B) {
	for _, keys := range []int{50, 1000} {
		b.Run(fmt.Sprint(keys), func(b *testing.B) {
			a, err := newTestApp(b, fmt.Sprintf(mapFullStateConfig, "1h"))
			require.NoError(b, err)
			require.NoError(b, a.Start())
			const source, derived = "maps:room", "frames:maps:room"
			for i := range keys {
				_, err := a.node.MapPublish(b.Context(), source, fmt.Sprintf("key-%06d", i), centrifuge.MapPublishOptions{
					Data: []byte(`{"x":1234,"y":5678,"updated_at":1796428800}`),
				})
				require.NoError(b, err)
			}
			group := a.mapFullState.groups[0]
			payload, _, release, err := group.snapshot(b.Context(), derived, source, a.fullStateCache(source))
			require.NoError(b, err)
			release()
			state := group.channel(derived, source)
			revision := state.revision

			b.Run("unchanged", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					current, _, err := state.read(b.Context(), revision)
					if err != nil || current != nil {
						b.Fatalf("unchanged snapshot returned %d bytes and error %v", len(current), err)
					}
				}
			})
			b.Run("render", func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(payload)))
				for b.Loop() {
					current, _, err := state.read(b.Context(), 0)
					if err != nil || len(current) != len(payload) {
						b.Fatalf("snapshot returned %d bytes and error %v, want %d bytes", len(current), err, len(payload))
					}
				}
			})
		})
	}
}
