// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package scenarios

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"testing"
	"time"

	api "github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	h "github.com/xantos008/centrifunahuy-na-go/test/compat/harness"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
)

type targetedConnection struct {
	ws                     *h.WS
	id, user, name, region string
}

const inspectionTokenIssuedAt int64 = 1577836800

// CS-CONNECTION-TARGETS-01 checks PRO-12.02 and PRO-14.01 on two Redis-backed
// nodes. Expectations come from the public contracts at docs commit
// 69da71466274f741bfe924bbf4a62a9124ec5776, docs/pro/server_api_enhancements.md
// and docs/pro/connections.md.
func TestCS_CONNECTION_TARGETS_01(t *testing.T) {
	a, b := connectionTargetSessions(t)
	marker := a.Ch("targets-marker")
	alice := a.Ch("targets-alice")
	bob := a.Ch("targets-bob")
	const meta = `{"tier":"pro","enabled":true}`
	open := func(s *h.Session, user, name, region string) targetedConnection {
		t.Helper()
		params := fmt.Sprintf(`{"name":%q,"version":"1.0"}`, name)
		if user != "" {
			claims := h.Claims{Sub: user, Meta: json.RawMessage(meta), Labels: map[string]string{"region": region}}
			if name == "alice-eu" {
				claims.JTI, claims.IAT = "alice-connection", inspectionTokenIssuedAt
			}
			token := h.HS256(claims)
			params = fmt.Sprintf(`{"name":%q,"version":"1.0","token":%q}`, name, token)
		}
		ws, id := connectCallbackClient(s, params, "")
		subscribe := fmt.Sprintf(`{"channel":%q}`, marker)
		if name == "alice-eu" {
			token := h.HS256(h.Claims{Sub: user, Channel: marker, JTI: "alice-subscription", IAT: inspectionTokenIssuedAt})
			subscribe = fmt.Sprintf(`{"channel":%q,"token":%q}`, marker, token)
		}
		ws.Send(fmt.Sprintf(`{"id":2,"subscribe":%s}`, subscribe))
		if reply := readProtocolReply(ws); reply.GetId() != 2 || reply.GetSubscribe() == nil || reply.GetError() != nil {
			t.Fatalf("%s could not subscribe to marker channel: %v", name, reply)
		}
		return targetedConnection{ws: ws, id: id, user: user, name: name, region: region}
	}
	aliceEU := open(a, alice, "alice-eu", "eu")
	aliceUS := open(b, alice, "alice-us", "us")
	bobEU := open(b, bob, "bob-eu", "eu")
	anonymous := open(a, "", "anonymous", "")
	eu := []targetedConnection{aliceEU, bobEU}
	all := []targetedConnection{aliceEU, aliceUS, bobEU, anonymous}
	const region = `{"key":"region","cmp":"eq","val":"eu"}`
	const invalidFilter = `{"key":"region","cmp":"unknown","val":"eu"}`
	checkConnections(t, a, fmt.Sprintf(`{"user":%q}`, alice), marker, meta, aliceEU, aliceUS)
	checkConnections(t, b, `{"label_filter":`+region+`}`, marker, meta, eu...)
	checkConnections(t, a, fmt.Sprintf(`{"user":%q,"label_filter":%s}`, alice, region), marker, meta, aliceEU)
	checkConnections(t, a, `{"expression":"has(labels.region) && labels.region == 'eu' && meta.tier == 'pro'"}`, marker, meta, eu...)
	grpcCall := connectionTargetGRPC(t)
	var listing api.ConnectionsResponse
	grpcCall("Connections", &api.ConnectionsRequest{
		LabelFilter: &api.FilterNode{Key: "region", Cmp: "eq", Val: "eu"},
	}, &listing)
	group := listing.GetResult().GetConnections()
	if listing.GetError() != nil || len(group) != 2 || group[aliceEU.id].GetUser() != alice || group[bobEU.id].GetUser() != bob {
		t.Fatalf("gRPC connections did not return the matching clients on both nodes: %v", &listing)
	}
	requireConnectionAPIError(t, a, "connections", `{}`, 107)
	requireConnectionAPIError(t, a, "connections", `{"expression":"42"}`, 107)

	// With a nonempty user the all_users flag cannot broaden the selection.
	perUser := a.Ch("targets-per-user")
	requireEmptyConnectionResult(t, b, "subscribe", fmt.Sprintf(`{"user":%q,"all_users":true,"label_filter":%s,"channel":%q}`, alice, region, perUser))
	requireTargetSubscribe(t, perUser, aliceEU)
	publishTargetMarker(t, b, perUser, "user-only", aliceEU)
	publishTargetMarker(t, a, marker, "after-user-subscribe", all...)

	anonymousOnly := a.Ch("targets-anonymous")
	requireEmptyConnectionResult(t, b, "subscribe", fmt.Sprintf(`{"channel":%q}`, anonymousOnly))
	requireTargetSubscribe(t, anonymousOnly, anonymous)
	publishTargetMarker(t, a, anonymousOnly, "anonymous-only", anonymous)
	publishTargetMarker(t, a, marker, "after-anonymous-subscribe", all...)

	byClient := a.Ch("targets-by-client")
	targetClient := func(connection targetedConnection) string {
		return fmt.Sprintf(`{"all_users":true,"label_filter":%s,"client":%q,"channel":%q}`, region, connection.id, byClient)
	}
	requireEmptyConnectionResult(t, a, "subscribe", targetClient(aliceUS))
	publishTargetMarker(t, a, marker, "after-client-label-mismatch", all...)
	requireEmptyConnectionResult(t, a, "subscribe", targetClient(bobEU))
	requireTargetSubscribe(t, byClient, bobEU)
	publishTargetMarker(t, a, byClient, "client-and-label", bobEU)
	publishTargetMarker(t, a, marker, "after-client-subscribe", all...)

	fleet := a.Ch("targets-fleet")
	requireConnectionAPIError(t, a, "subscribe", fmt.Sprintf(`{"all_users":true,"label_filter":%s,"channel":%q}`, invalidFilter, fleet), 107)
	publishTargetMarker(t, a, marker, "after-invalid-filter", all...)
	requireEmptyConnectionResult(t, a, "subscribe", fmt.Sprintf(`{"all_users":true,"channel":%q}`, fleet))
	requireTargetSubscribe(t, fleet, all...)
	publishTargetMarker(t, b, fleet, "whole-fleet", all...)

	requireEmptyConnectionResult(t, a, "unsubscribe", fmt.Sprintf(`{"all_users":true,"label_filter":%s,"channel":%q}`, region, fleet))
	for _, connection := range eu {
		push := readProtocolReply(connection.ws).GetPush()
		if push.GetChannel() != fleet || push.GetUnsubscribe() == nil {
			t.Fatalf("%s expected unsubscribe from %s, got %v", connection.name, fleet, push)
		}
	}
	publishTargetMarker(t, b, fleet, "after-eu-unsubscribe", aliceUS, anonymous)
	publishTargetMarker(t, a, marker, "after-unsubscribe", all...)

	requireEmptyConnectionResult(t, a, "refresh", fmt.Sprintf(`{"all_users":true,"label_filter":%s,"expire_at":%d}`, region, h.ExpIn(time.Minute)))
	for _, connection := range eu {
		refresh := readProtocolReply(connection.ws).GetPush().GetRefresh()
		if !refresh.GetExpires() || refresh.GetTtl() == 0 || refresh.GetTtl() > 60 {
			t.Fatalf("%s expected refresh with a finite TTL, got %v", connection.name, refresh)
		}
	}
	publishTargetMarker(t, a, marker, "after-refresh", all...)

	disconnectParams := fmt.Sprintf(`{"all_users":true,"label_filter":%s,"whitelist":[%q],"disconnect":{"code":4500,"reason":"targeted"}}`, region, aliceEU.id)
	requireEmptyConnectionResult(t, a, "disconnect", disconnectParams)
	if code := bobEU.ws.ExpectClose(); code != 4500 {
		t.Fatalf("%s expected disconnect 4500, got %d", bobEU.name, code)
	}
	publishTargetMarker(t, b, marker, "after-whitelist-disconnect", aliceEU, aliceUS, anonymous)

	requireEmptyConnectionResult(t, b, "disconnect", `{"all_users":true,"label_filter":`+region+`,"disconnect":{"code":4500,"reason":"targeted"}}`)
	if code := aliceEU.ws.ExpectClose(); code != 4500 {
		t.Fatalf("%s expected disconnect 4500, got %d", aliceEU.name, code)
	}
	publishTargetMarker(t, b, marker, "after-disconnect", aliceUS, anonymous)
	checkConnections(t, a, fmt.Sprintf(`{"user":%q}`, alice), marker, meta, aliceUS)
}

func connectionTargetSessions(t *testing.T) (*h.Session, *h.Session) {
	t.Helper()
	h.Profiles(t, "r")
	if h.Mode() == "record" {
		t.Skip("sut-only scenario")
	}
	a := &h.Session{T: t, Target: alternateTarget("sut-connections", "COMPAT_SUT_CONNECTIONS_URL", "http://127.0.0.1:28005")}
	b := &h.Session{T: t, Target: alternateTarget("sut-connections-b", "COMPAT_SUT_CONNECTIONS_B_URL", "http://127.0.0.1:28105")}
	for _, s := range []*h.Session{a, b} {
		if err := h.WaitReady(s.Target, h.Deadline); err != nil {
			t.Fatal(err)
		}
		twoNodes := func(body []byte) bool {
			var reply struct {
				Result struct {
					Nodes []json.RawMessage `json:"nodes"`
				} `json:"result"`
			}
			return json.Unmarshal(body, &reply) == nil && len(reply.Result.Nodes) == 2
		}
		info := s.APIUntil(h.APIRequest{Path: "/api/info", Body: "{}"}, cleanup, twoNodes)
		if !twoNodes(info) {
			t.Fatalf("%s did not see two nodes: %s", s.Target.Name, info)
		}
	}
	return a, b
}

func connectionTargetGRPC(t *testing.T) func(string, proto.Message, proto.Message) {
	t.Helper()
	addr := os.Getenv("COMPAT_SUT_CONNECTIONS_GRPC_ADDR")
	if addr == "" {
		addr = "127.0.0.1:28015"
	}
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return func(method string, req, resp proto.Message) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), h.Deadline)
		defer cancel()
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "apikey "+h.APIKey)
		if err := conn.Invoke(ctx, "/"+brand.APIService+"/"+method, req, resp); err != nil {
			t.Fatalf("gRPC %s failed: %v", method, err)
		}
	}
}

type connectionAPIReply struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code uint32 `json:"code"`
	} `json:"error"`
}

func (r connectionAPIReply) String() string {
	return fmt.Sprintf("result=%s error=%+v", r.Result, r.Error)
}

func callConnectionAPI(t *testing.T, s *h.Session, method, params string) connectionAPIReply {
	t.Helper()
	body := s.API(h.APIRequest{Path: "/api/" + method, Body: params})
	var reply connectionAPIReply
	if err := json.Unmarshal(body, &reply); err != nil {
		t.Fatalf("%s /api/%s returned invalid JSON: %s (%v)", s.Target.Name, method, body, err)
	}
	return reply
}

func requireEmptyConnectionResult(t *testing.T, s *h.Session, method, params string) {
	t.Helper()
	reply := callConnectionAPI(t, s, method, params)
	if reply.Error != nil || string(reply.Result) != "{}" {
		t.Fatalf("%s /api/%s %s expected an empty result, got %+v", s.Target.Name, method, params, reply)
	}
}

func requireConnectionAPIError(t *testing.T, s *h.Session, method, params string, code uint32) {
	t.Helper()
	reply := callConnectionAPI(t, s, method, params)
	if reply.Error == nil || reply.Error.Code != code || reply.Result != nil {
		t.Fatalf("%s /api/%s %s expected error %d, got %+v", s.Target.Name, method, params, code, reply)
	}
}

func requireTargetSubscribe(t *testing.T, channel string, connections ...targetedConnection) {
	t.Helper()
	for _, connection := range connections {
		push := readProtocolReply(connection.ws).GetPush()
		if push.GetChannel() != channel || push.GetSubscribe() == nil {
			t.Fatalf("%s expected subscribe to %s, got %v", connection.name, channel, push)
		}
	}
}

func publishTargetMarker(t *testing.T, s *h.Session, channel, marker string, connections ...targetedConnection) {
	t.Helper()
	data := fmt.Sprintf(`{"marker":%q}`, marker)
	reply := callConnectionAPI(t, s, "publish", fmt.Sprintf(`{"channel":%q,"data":%s}`, channel, data))
	if reply.Error != nil || reply.Result == nil {
		t.Fatalf("publishing %s failed: %+v", marker, reply)
	}
	for _, connection := range connections {
		frame := readProtocolReply(connection.ws)
		push := frame.GetPush()
		if frame.GetId() != 0 || push.GetChannel() != channel || string(push.GetPub().GetData()) != data {
			t.Fatalf("%s expected %s publication on %s, got %v", connection.name, marker, channel, frame)
		}
	}
}

func checkConnections(t *testing.T, s *h.Session, query, channel, meta string, want ...targetedConnection) {
	t.Helper()
	type tokenInfo struct {
		UID      string `json:"uid"`
		IssuedAt int64  `json:"issued_at"`
	}
	type channelInfo struct {
		Source uint32 `json:"source"`
	}
	type connectionInfo struct {
		Name      string            `json:"app_name"`
		Version   string            `json:"app_version"`
		Transport string            `json:"transport"`
		Protocol  string            `json:"protocol"`
		User      string            `json:"user"`
		Connected int64             `json:"connected_at_ms"`
		Latency   *int64            `json:"ping_pong_latency_ms"`
		Labels    map[string]string `json:"labels"`
		State     struct {
			Channels           map[string]channelInfo `json:"channels"`
			ConnectionToken    *tokenInfo             `json:"connection_token"`
			SubscriptionTokens map[string]tokenInfo   `json:"subscription_tokens"`
			Meta               json.RawMessage        `json:"meta"`
		} `json:"state"`
	}
	reply := callConnectionAPI(t, s, "connections", query)
	var result struct {
		Connections map[string]connectionInfo `json:"connections"`
	}
	if reply.Error != nil || json.Unmarshal(reply.Result, &result) != nil || len(result.Connections) != len(want) {
		t.Fatalf("connections %s expected %d clients, got %+v", query, len(want), reply)
	}
	for _, connection := range want {
		got, present := result.Connections[connection.id]
		channelState, subscribed := got.State.Channels[channel]
		if !present || got.Name != connection.name || got.Version != "1.0" ||
			got.User != connection.user || got.Transport != "websocket" || got.Protocol != "json" ||
			got.Connected <= 0 || got.Latency == nil || *got.Latency != -1 ||
			!maps.Equal(got.Labels, map[string]string{"region": connection.region}) ||
			!subscribed || got.State.ConnectionToken == nil {
			t.Fatalf("connections %s unexpected result for %s (%s): %s", query, connection.name, connection.id, reply.Result)
		}
		wantConnToken := tokenInfo{}
		wantSubToken := tokenInfo{}
		if connection.name == "alice-eu" {
			wantConnToken = tokenInfo{UID: "alice-connection", IssuedAt: inspectionTokenIssuedAt}
			wantSubToken = tokenInfo{UID: "alice-subscription", IssuedAt: inspectionTokenIssuedAt}
			const subscriptionTokenSource = 3
			if channelState.Source != subscriptionTokenSource {
				t.Fatalf("expected subscription token source %d for %s, got %d", subscriptionTokenSource, channel, channelState.Source)
			}
		}
		if *got.State.ConnectionToken != wantConnToken || got.State.SubscriptionTokens[channel] != wantSubToken {
			t.Fatalf("connections %s unexpected token information for %s: %s", query, connection.name, reply.Result)
		}
		var gotMeta, wantMeta map[string]json.RawMessage
		if json.Unmarshal(got.State.Meta, &gotMeta) != nil || json.Unmarshal([]byte(meta), &wantMeta) != nil ||
			!maps.EqualFunc(gotMeta, wantMeta, func(a, b json.RawMessage) bool { return string(a) == string(b) }) {
			t.Fatalf("connections %s incorrect metadata for %s: %s", query, connection.name, got.State.Meta)
		}
	}
}
