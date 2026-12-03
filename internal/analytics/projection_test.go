// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package analytics

import (
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

var projectedAt = time.Unix(1_800_000_000, 0).UTC()

func allProjectionExports() configtypes.ClickHouseAnalytics {
	cfg := configtypes.ClickHouseAnalytics{Enabled: true}
	cfg.Export.Connections.Enabled = true
	cfg.Export.Subscriptions.Enabled = true
	cfg.Export.Operations.Enabled = true
	cfg.Export.Publications.Enabled = true
	cfg.Export.Notifications.Enabled = true
	return cfg
}

type capturedParameters struct{ values []any }

func (c *capturedParameters) Append(values ...any) error {
	c.values = values
	return nil
}

func requireProjected(t *testing.T, project func() (Row, bool), kind string, values ...any) {
	t.Helper()
	row, ok := project()
	require.True(t, ok)
	require.True(t, isProjectedRow(row))
	require.Equal(t, kind, row.Kind())
	var captured capturedParameters
	require.NoError(t, row.AppendTo(&captured))
	require.Equal(t, values, captured.values)
}

func TestProjectionFiltersAndBindings(t *testing.T) {
	cfg := allProjectionExports()
	cfg.Export.Connections.ExportUsers = []string{"fixture-a"}
	cfg.Export.Subscriptions.ExportUsers = []string{"fixture-b"}
	cfg.Export.Publications.ExportChannels = []string{"chat:fixture"}
	cfg.SuppressFields = []string{"user", "client", "method", "recipient"}

	channelNamespace := func(channel string) string {
		if strings.HasPrefix(channel, "chat:") {
			return "chat"
		}
		return ""
	}
	rpcNamespace := func(method string) string {
		if strings.HasPrefix(method, "admin:") {
			return "admin"
		}
		return ""
	}
	p, err := NewProjector(cfg, channelNamespace, rpcNamespace)
	require.NoError(t, err)

	_, ok := p.ProjectConnection(ConnectionEvent{User: "fixture-b", Time: projectedAt})
	require.False(t, ok)
	requireProjected(t, func() (Row, bool) {
		return p.ProjectConnection(ConnectionEvent{
			User: "fixture-a", Client: "client-fixture", Time: projectedAt, ConnectedAt: projectedAt.Add(-time.Hour),
			Name: "sdk", Version: "1.2.3", Transport: "websocket", Latency: 75, Node: "n1", Protocol: "json",
		})
	}, "connections", "", "", "sdk", "1.2.3", "websocket", map[string][]string(nil), map[string][]string(nil),
		map[string]string(nil), int64(75), "n1", "json", projectedAt.Add(-time.Hour), projectedAt, "default")

	_, ok = p.ProjectSubscription(SubscriptionEvent{User: "fixture-a", Channel: "chat:fixture", Time: projectedAt})
	require.False(t, ok)
	requireProjected(t, func() (Row, bool) {
		return p.ProjectSubscription(SubscriptionEvent{User: "fixture-b", Channel: "chat:fixture", Node: "n1", Time: projectedAt})
	}, "subscriptions", "", "", "chat:fixture", "chat", "n1", projectedAt, "default")

	requireProjected(t, func() (Row, bool) {
		return p.ProjectOperation(OperationEvent{
			Op: "rpc", Method: "admin:fixture", Error: 101, Disconnect: 211, Duration: 321, Node: "n1",
			User: "fixture-b", Time: projectedAt, Labels: map[string]string{"plan": "test"},
		})
	}, "operations", "", "", "rpc", "", "", uint32(101), uint32(211), uint64(321), map[string]string{"plan": "test"},
		"admin", "n1", projectedAt, "default")

	_, ok = p.ProjectPublication(PublicationEvent{Channel: "chat:another", Time: projectedAt})
	require.False(t, ok)
	requireProjected(t, func() (Row, bool) {
		return p.ProjectPublication(PublicationEvent{UID: "uid", Channel: "chat:fixture", Source: "api", Size: 3, Node: "n1", Time: projectedAt})
	}, "publications", "uid", "chat:fixture", "api", uint64(3), "", "", "chat", "n1", projectedAt, "default")

	requireProjected(t, func() (Row, bool) {
		return p.ProjectNotification(NotificationEvent{
			UID: "uid", Provider: "apns", Type: "device", Recipient: "fixture", DeviceID: "device",
			Platform: "ios", User: "fixture-a", MsgID: "message", Status: "failed", ErrorCode: "UNREGISTERED", Time: projectedAt,
		})
	}, "notifications", "uid", "apns", "device", "", "device", "ios", "", "message", "failed", "", "UNREGISTERED", projectedAt, "default")
}

func TestProjectionOwnsRetainedValues(t *testing.T) {
	cfg := allProjectionExports()
	cfg.Export.Connections.HTTPHeaders = []string{
		"User-Agent", "Origin", "Authorization", "X-Api-Key", "Cookie", "X-Allowed",
		"X-Payload", "X-Body", "X-CSRF", "Sec-WebSocket-Protocol",
	}
	cfg.Export.Connections.GRPCMetadata = []string{"x-region", "x-auth-token", "grpc-status-details-bin"}
	cfg.Export.Connections.ExportUsers = []string{"fixture"}
	p, err := NewProjector(cfg, nil, nil)
	require.NoError(t, err)

	// Changes to the caller's config cannot broaden the immutable policy.
	cfg.Export.Connections.HTTPHeaders[0] = "X-Extra"
	cfg.Export.Connections.ExportUsers[0] = "another"
	headers := map[string][]string{
		"uSeR-AgEnT":             {"fixture-sdk", "fixture-sdk-2"},
		"ORIGIN":                 {"https://example.test", "https://fixture:password@example.test", "https://example.test?test=private"},
		"Authorization":          {"Basic fixture-credential"},
		"X-API-KEY":              {"fixture-credential"},
		"Cookie":                 {"fixture-credential"},
		"X-Extra":                {"fixture-not-allowed"},
		"X-Allowed":              {"Bearer fixture-credential", "eyJheader.eyJbody.fixture", "fixture\r\nAuthorization: private", `{"fixture":"private"}`},
		"X-Payload":              {"fixture-body"},
		"X-Body":                 {"fixture-body"},
		"X-Csrf":                 {"fixture-csrf"},
		"Sec-WebSocket-Protocol": {"fixture-subprotocol"},
	}
	e := ConnectionEvent{
		User: "fixture", Transport: "websocket", Time: projectedAt,
		Headers: headers,
		Metadata: map[string][]string{
			"x-region": {"fixture"}, "X-Region": {"bad casing"}, "grpc-status-details-bin": {"fixture-bin"},
			"x-auth-token": {"fixture-credential"}, "unlisted": {"fixture-not-allowed"},
		},
		Labels: map[string]string{"plan": "free", "access_token": "fixture-credential",
			"bad-value": "eyJheader.eyJbody.fixture", "message": `["fixture-body"]`},
	}
	row, ok := p.ProjectConnection(e)
	require.True(t, ok)
	e.Transport = "uni_grpc"
	grpc, ok := p.ProjectConnection(e)
	require.True(t, ok)
	headers["uSeR-AgEnT"][0] = "changed"
	e.Metadata["x-region"][0] = "changed"
	e.Labels["plan"] = "changed"
	r := row.(connectionRow).event
	require.Equal(t, http.Header{"user-agent": {"fixture-sdk", "fixture-sdk-2"}, "origin": {"https://example.test"}}, r.Headers)
	require.Empty(t, r.Metadata)
	require.Equal(t, map[string]string{"plan": "free"}, r.Labels)
	g := grpc.(connectionRow).event
	require.Empty(t, g.Headers)
	require.Equal(t, map[string][]string{"x-region": {"fixture"}}, g.Metadata)
	require.Equal(t, map[string]string{"plan": "free"}, g.Labels)
}

func TestProjectionSuppressionAndBounds(t *testing.T) {
	cfg := allProjectionExports()
	cfg.Export.Connections.HTTPHeaders = []string{"Origin"}
	cfg.Export.Connections.GRPCMetadata = []string{"x-region"}
	cfg.Export.Operations.ExportUsers = []string{"fixture"}
	cfg.SuppressFields = []string{"headers", "metadata", "labels", "latency", "namespace", "connected_at"}
	p, err := NewProjector(cfg, func(string) string {
		t.Fatal("suppressed namespace invoked resolver")
		return ""
	}, nil)
	require.NoError(t, err)
	row, ok := p.ProjectConnection(ConnectionEvent{Time: projectedAt, ConnectedAt: projectedAt, Latency: 7, Transport: "websocket",
		Headers: http.Header{"Origin": {"https://example.test"}}, Metadata: map[string][]string{"x-region": {"one"}},
		Labels: map[string]string{"plan": "free"},
	})
	require.True(t, ok)
	e := row.(connectionRow).event
	require.Zero(t, e.Latency)
	require.Equal(t, time.Unix(0, 0).UTC(), e.ConnectedAt)
	require.Nil(t, e.Headers)
	require.Nil(t, e.Metadata)
	require.Nil(t, e.Labels)

	row, ok = p.ProjectOperation(OperationEvent{User: "fixture", Channel: "chat:private", Time: projectedAt,
		Labels: map[string]string{"plan": "free"}})
	require.True(t, ok)
	require.Empty(t, row.(operationRow).namespace)
	require.Nil(t, row.(operationRow).event.Labels)
	_, ok = p.ProjectOperation(OperationEvent{User: "not-fixture", Time: projectedAt})
	require.False(t, ok)

	for _, invalidTime := range []time.Time{{}, time.Unix(-1, 0), time.Unix(math.MaxUint32+1, 0)} {
		row, ok := p.ProjectPublication(PublicationEvent{Time: invalidTime})
		require.False(t, ok)
		require.Nil(t, row)
	}
	cfg.SuppressFields = nil
	p, err = NewProjector(cfg, nil, nil)
	require.NoError(t, err)
	row, ok = p.ProjectConnection(ConnectionEvent{Time: projectedAt, Name: strings.Repeat("x", maxTextBytes+1), Transport: "websocket",
		Headers: http.Header{"origin": make([]string, maxValuesPerHeader+1)},
	})
	require.True(t, ok)
	require.Empty(t, row.(connectionRow).event.Name)
	require.Empty(t, row.(connectionRow).event.Headers)

	row, ok = p.ProjectNotification(NotificationEvent{Time: projectedAt, ErrorCode: "provider said that a private request failed"})
	require.True(t, ok)
	require.Empty(t, row.(notificationRow).event.ErrorCode)
}

func TestProjectionExportToggles(t *testing.T) {
	cfg := allProjectionExports()
	cfg.Enabled = false
	p, err := NewProjector(cfg, nil, nil)
	require.NoError(t, err)
	row, ok := p.ProjectPublication(PublicationEvent{Time: projectedAt})
	require.False(t, ok)
	require.Nil(t, row)

	cfg.Enabled = true
	cfg.Export.Publications.Enabled = false
	p, err = NewProjector(cfg, nil, nil)
	require.NoError(t, err)
	row, ok = p.ProjectPublication(PublicationEvent{Time: projectedAt})
	require.False(t, ok)
	require.Nil(t, row)
}

type embeddedProjectionRow struct{ Row }

func TestProjectionRejectsEmbeddedRow(t *testing.T) {
	p, err := NewProjector(allProjectionExports(), nil, nil)
	require.NoError(t, err)
	row, ok := p.ProjectPublication(PublicationEvent{Time: projectedAt})
	require.True(t, ok)
	require.False(t, isProjectedRow(embeddedProjectionRow{Row: row}))
	require.False(t, isProjectedRow(nil))
}

func FuzzProjectionSensitiveHeaders(f *testing.F) {
	for _, seed := range []string{"synthetic", "token\r\n", "eyJheader.eyJbody.fixture", strings.Repeat("a", maxTextBytes+1)} {
		f.Add(seed)
	}
	cfg := allProjectionExports()
	cfg.Export.Connections.HTTPHeaders = []string{"Authorization", "Cookie", "X-Api-Key", "User-Agent"}
	cfg.Export.Connections.GRPCMetadata = []string{"x-secret", "x-region"}
	p, err := NewProjector(cfg, nil, nil)
	require.NoError(f, err)

	f.Fuzz(func(t *testing.T, value string) {
		event := ConnectionEvent{
			Transport: "websocket",
			Time:      projectedAt, Headers: http.Header{"AUTHORIZATION": {value}, "cookie": {value}, "x-API-key": {value}, "USER-AGENT": {value}},
			Metadata: map[string][]string{"x-secret": {value}, "x-region": {value}}, Labels: map[string]string{"bearer_token": value},
		}
		row, ok := p.ProjectConnection(event)
		require.True(t, ok)
		event.Transport = "uni_grpc"
		grpc, ok := p.ProjectConnection(event)
		require.True(t, ok)
		projected := row.(connectionRow).event
		projectedGRPC := grpc.(connectionRow).event
		require.NotContains(t, projected.Headers, "authorization")
		require.NotContains(t, projected.Headers, "cookie")
		require.NotContains(t, projected.Headers, "x-api-key")
		require.NotContains(t, projectedGRPC.Metadata, "x-secret")
		require.Empty(t, projected.Labels)
		for _, values := range []map[string][]string{projected.Headers, projectedGRPC.Metadata} {
			for _, retained := range values {
				require.Len(t, retained, 1)
				require.LessOrEqual(t, len(retained[0]), maxTextBytes)
			}
		}
	})
}

func BenchmarkConnectionProjection(b *testing.B) {
	cfg := allProjectionExports()
	cfg.Export.Connections.HTTPHeaders = []string{"Origin", "User-Agent"}
	event := ConnectionEvent{
		Client: "fixture-client", User: "fixture-user", Name: "js", Version: "6.10.3",
		Transport: "websocket", Node: "fixture-node", Protocol: "json", Time: projectedAt,
		ConnectedAt: projectedAt.Add(-time.Hour), Latency: 1_000_000,
		Headers: http.Header{"Origin": {"https://example.test"}, "User-Agent": {"fixture-sdk"}},
		Labels:  map[string]string{"plan": "free", "region": "west"},
	}
	for _, mode := range []struct {
		name    string
		enabled bool
	}{{"disabled", false}, {"enabled", true}} {
		b.Run(mode.name, func(b *testing.B) {
			cfg.Enabled = mode.enabled
			p, err := NewProjector(cfg, nil, nil)
			require.NoError(b, err)
			for b.Loop() {
				p.ProjectConnection(event)
			}
		})
	}
}
