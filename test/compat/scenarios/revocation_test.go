// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package scenarios

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/centrifugal/protocol"
	h "github.com/xantos008/centrifunahuy-na-go/test/compat/harness"
)

const (
	revocationBadRequest        = 107
	revocationTokenExpired      = 109
	revocationConnectionExpired = 3005
	revocationSubRefreshExpired = 3006
	revocationSubscriptionGone  = 2501
	revocationUserBlocked       = 3507
)

// CS-ACCESS-REVOKE-01–04 assert the access contract directly on Cedrazeka.
// The contracts are documented in docs/pro/access_revoke.md and docs/server/codes.md.
// Both are pinned at docs commit 69da71466274f741bfe924bbf4a62a9124ec5776.
func TestCS_ACCESS_REVOKE_01(t *testing.T) {
	withRevocationStores(t, func(t *testing.T, a, b *h.Session) {
		user := a.Ch("revoke-block-target")
		token := revocationToken(user, "", "", 0)
		activeA := openRevocationConnection(a, token)
		activeB := openRevocationConnection(b, token)
		witnessChannel := a.Ch("revoke-block-witness")
		witness := openRevocationConnection(b, revocationToken(a.Ch("revoke-block-unrelated"), "", "", 0))
		requireRevocationSubscribe(t, witness, 2, witnessChannel, "", 0)

		requireEmptyConnectionResult(t, a, "block_user", fmt.Sprintf(`{"user":%q,"expire_at":%d}`, user, h.ExpIn(time.Minute)))
		expectRevocationClose(t, a, activeA, revocationUserBlocked)
		expectRevocationClose(t, b, activeB, revocationUserBlocked)
		expectRevocationClose(t, a, beginRevocationConnect(a, token), revocationUserBlocked)
		expectRevocationClose(t, b, beginRevocationConnect(b, token), revocationUserBlocked)
		publishRevocationMarker(t, a, witnessChannel, "unrelated-after-block", targetedConnection{name: "unrelated", ws: witness})
		requireEmptyConnectionResult(t, b, "unblock_user", fmt.Sprintf(`{"user":%q}`, user))
		awaitUnblockedConnect(t, a, token)
		openRevocationConnection(b, token)
	})
}

func TestCS_ACCESS_REVOKE_02(t *testing.T) {
	withRevocationStores(t, func(t *testing.T, a, b *h.Session) {
		checkConnectionRevocation(t, a, b, "jti")
		checkSubscriptionRevocation(t, a, b, "jti")
	})
}

func TestCS_ACCESS_REVOKE_03(t *testing.T) {
	withRevocationStores(t, func(t *testing.T, a, b *h.Session) {
		for _, params := range []string{`{}`, `{"user":"","channel":"any"}`} {
			requireConnectionAPIError(t, a, "invalidate_user_tokens", params, revocationBadRequest)
			body := b.API(h.APIRequest{
				Path: "/api", Body: fmt.Sprintf(`{"id":7,"method":"invalidate_user_tokens","params":%s}`, params),
			})
			var reply struct {
				connectionAPIReply
				ID uint32 `json:"id"`
			}
			if err := json.Unmarshal(body, &reply); err != nil || reply.ID != 7 ||
				reply.Error == nil || reply.Error.Code != revocationBadRequest || reply.Result != nil {
				t.Fatalf("legacy invalidation expected bad request for %s, got %s (%v)", params, body, err)
			}
		}

		checkConnectionRevocation(t, a, b, "iat")
		checkSubscriptionRevocation(t, a, b, "iat")
	})
}

func TestCS_ACCESS_REVOKE_04(t *testing.T) {
	withRevocationStores(t, func(t *testing.T, a, b *h.Session) {
		user := a.Ch("revoke-restart-block")
		blocked := revocationToken(user, "", "", 0)
		active := openRevocationConnection(a, blocked)
		requireEmptyConnectionResult(t, b, "block_user", fmt.Sprintf(`{"user":%q,"expire_at":%d}`, user, h.ExpIn(time.Minute)))
		expectRevocationClose(t, a, active, revocationUserBlocked)

		jti := newRevocationCase(a, "jti", "restart-jti")
		iat := newRevocationCase(a, "iat", "restart-iat")
		sub := newRevocationCase(a, "iat", "restart-sub")
		channel := a.Ch("revoke-restart-channel")
		subscriber := openRevocationConnection(a, sub.replacementToken(""))
		jti.mutate(t, b, "")
		iat.mutate(t, b, "")
		sub.mutate(t, b, channel)
		requireRevokedConnect(t, a, jti.targetToken(""))
		requireRevokedConnect(t, a, iat.targetToken(""))
		requireRevocationSubscribe(t, subscriber, 2, channel, sub.targetToken(channel), revocationTokenExpired)

		memory := strings.HasSuffix(a.Target.Name, "-memory")
		if memory {
			a.RestartNodes()
			awaitRevocationCluster(t, a)
			awaitRevocationReconciliation(t, a, "user block", func(probe *h.Session) bool {
				ws := beginRevocationConnect(probe, blocked)
				defer ws.Close()
				ws.Next()
				events := probe.Transcript().Events
				event := events[len(events)-1]
				return event.Kind == "ws_close" && event.Code == revocationUserBlocked
			})
			for _, rule := range []revocationCase{jti, iat} {
				token := rule.targetToken("")
				awaitRevocationReconciliation(t, a, rule.mode+" connection token", func(probe *h.Session) bool {
					ws := beginRevocationConnect(probe, token)
					defer ws.Close()
					reply := readProtocolReply(ws)
					return reply.GetId() == 1 && reply.GetConnect() == nil && reply.GetError().GetCode() == revocationTokenExpired
				})
			}
			awaitRevocationReconciliation(t, a, "iat subscription token", func(probe *h.Session) bool {
				ws := openRevocationConnection(probe, sub.replacementToken(""))
				defer ws.Close()
				ws.Send(fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q,"token":%q}}`, channel, sub.targetToken(channel)))
				reply := readProtocolReply(ws)
				return reply.GetId() == 2 && reply.GetSubscribe() == nil && reply.GetError().GetCode() == revocationTokenExpired
			})
		}

		a.RestartNodes(b)
		expectedSubscriptionError := uint32(revocationTokenExpired)
		if memory {
			openRevocationConnection(a, blocked)
			openRevocationConnection(a, jti.targetToken(""))
			openRevocationConnection(a, iat.targetToken(""))
			expectedSubscriptionError = 0
		} else {
			expectRevocationClose(t, a, beginRevocationConnect(a, blocked), revocationUserBlocked)
			requireRevokedConnect(t, a, jti.targetToken(""))
			requireRevokedConnect(t, a, iat.targetToken(""))
			openRevocationConnection(a, iat.replacementToken(""))
		}
		subscriber = openRevocationConnection(b, sub.replacementToken(""))
		requireRevocationSubscribe(t, subscriber, 2, channel, sub.targetToken(channel), expectedSubscriptionError)
	})
}

func awaitRevocationReconciliation(t *testing.T, s *h.Session, rule string, enforced func(*h.Session) bool) {
	t.Helper()
	deadline := time.Now().Add(2 * h.Deadline)
	for {
		if enforced(&h.Session{T: t, Target: s.Target}) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not reach %s after reconciliation", s.Target.Name, rule)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func withRevocationStores(t *testing.T, check func(*testing.T, *h.Session, *h.Session)) {
	t.Helper()
	h.Profiles(t, "r", "p")
	if h.Mode() == "record" {
		t.Skip("sut-only scenario")
	}
	stores := []struct {
		name string
		port string
	}{
		{"memory", "06"},
		{"redis", "07"},
	}
	if h.Profile() == "p" {
		stores = []struct {
			name string
			port string
		}{{"postgres", "08"}}
	}
	for _, store := range stores {
		t.Run(store.name, func(t *testing.T) {
			env := "COMPAT_SUT_REVOCATION_" + strings.ToUpper(store.name)
			service := "sut-revocation-" + store.name
			a := &h.Session{T: t, Target: alternateTarget(service, env+"_URL", "http://127.0.0.1:280"+store.port)}
			b := &h.Session{T: t, Target: alternateTarget(service+"-b", env+"_B_URL", "http://127.0.0.1:281"+store.port)}
			for _, s := range []*h.Session{a, b} {
				if err := h.WaitReady(s.Target, h.Deadline); err != nil {
					t.Fatal(err)
				}
				awaitRevocationCluster(t, s)
				if store.name != "memory" {
					// After a database restart cluster membership can recover
					// before this node reloads its revocation state.
					token := revocationToken(s.Ch("revoke-ready"), "", "", 0)
					awaitRevocationReconciliation(t, s, "persistent store readiness", func(probe *h.Session) bool {
						ws := beginRevocationConnect(probe, token)
						defer ws.Close()
						ws.Next()
						events := probe.Transcript().Events
						event := events[len(events)-1]
						if event.Kind == "ws_close" && event.Code == 3004 {
							return false
						}
						var reply protocol.Reply
						if event.Kind != "ws_recv" || json.Unmarshal(event.Body, &reply) != nil || reply.GetConnect().GetClient() == "" {
							t.Fatalf("%s: unexpected response to readiness connect (event %s, code %d)", s.Target.Name, event.Kind, event.Code)
						}
						return true
					})
				}
			}
			check(t, a, b)
		})
	}
}

func awaitRevocationCluster(t *testing.T, s *h.Session) {
	t.Helper()
	twoNodes := func(body []byte) bool {
		var reply struct {
			Result struct {
				Nodes []json.RawMessage `json:"nodes"`
			} `json:"result"`
		}
		return json.Unmarshal(body, &reply) == nil && len(reply.Result.Nodes) == 2
	}
	body := s.APIUntil(h.APIRequest{Path: "/api/info", Body: "{}"}, cleanup, twoNodes)
	if !twoNodes(body) {
		t.Fatalf("%s expected two cluster members: %s", s.Target.Name, body)
	}
}

type revocationCase struct {
	mode   string
	user   string
	jti    string
	cutoff int64
}

func newRevocationCase(s *h.Session, mode, name string) revocationCase {
	return revocationCase{
		mode: mode, user: s.Ch("revoke-user-" + name), jti: s.Ch("revoke-jti-" + name),
		cutoff: time.Now().Add(-time.Second).Unix(),
	}
}

func (c revocationCase) targetToken(channel string) string {
	return revocationToken(c.user, channel, c.jti, c.cutoff-1)
}

func (c revocationCase) replacementToken(channel string) string {
	// An issue time equal to the cutoff remains valid.
	return revocationToken(c.user, channel, c.jti+"-replacement", c.cutoff)
}

func (c revocationCase) mutate(t *testing.T, writer *h.Session, channel string) {
	t.Helper()
	expires := h.ExpIn(time.Minute)
	switch c.mode {
	case "jti":
		requireEmptyConnectionResult(t, writer, "revoke_token", fmt.Sprintf(`{"uid":%q,"expire_at":%d}`, c.jti, expires))
	case "iat":
		requireEmptyConnectionResult(t, writer, "invalidate_user_tokens",
			fmt.Sprintf(`{"user":%q,"channel":%q,"issued_before":%d,"expire_at":%d}`, c.user, channel, c.cutoff, expires))
	default:
		t.Fatalf("unknown revocation mode %q", c.mode)
	}
}

func checkConnectionRevocation(t *testing.T, a, b *h.Session, mode string) {
	t.Helper()
	test := newRevocationCase(a, mode, mode+"-connection")
	revoked := test.targetToken("")
	established := openRevocationConnection(b, revoked)
	replacement := test.replacementToken("")
	refresh := openRevocationConnection(b, replacement)
	healthy := openRevocationConnection(b, replacement)
	unrelatedUser := a.Ch("revoke-unrelated-conn-" + mode)
	unrelated := openRevocationConnection(b, revocationToken(unrelatedUser, "", test.jti+"-unrelated", test.cutoff-1))
	witnessChannel := a.Ch("revoke-witness-conn-" + mode)
	// Connection invalidation must preserve subscription tokens with the older issue time.
	requireRevocationSubscribe(t, healthy, 2, witnessChannel,
		revocationToken(test.user, witnessChannel, test.jti+"-subscription", test.cutoff-1), 0)
	requireRevocationSubscribe(t, unrelated, 2, witnessChannel, "", 0)

	test.mutate(t, a, "")
	expectRevocationClose(t, b, established, revocationConnectionExpired)
	requireRevokedConnect(t, a, revoked)
	requireRevokedConnect(t, b, revoked)
	refresh.Send(fmt.Sprintf(`{"id":2,"refresh":{"token":%q}}`, revoked))
	expectRevocationClose(t, b, refresh, revocationConnectionExpired)
	publishRevocationMarker(t, a, witnessChannel, "after-connection-revocation",
		targetedConnection{name: "replacement", ws: healthy}, targetedConnection{name: "unrelated", ws: unrelated})
}

func checkSubscriptionRevocation(t *testing.T, a, b *h.Session, mode string) {
	t.Helper()
	test := newRevocationCase(a, mode, mode+"-subscription")
	channel := a.Ch("revoke-channel-" + mode)
	sibling := a.Ch("revoke-sibling-" + mode)
	revoked := test.targetToken(channel)
	replacement := test.replacementToken(channel)
	// Use a connection token with the old issue time to assert channel scoping.
	connectionToken := revocationToken(test.user, "", test.jti+"-connect", test.cutoff-1)
	established := openRevocationConnection(b, connectionToken)
	refresh := openRevocationConnection(b, connectionToken)
	unrelatedUser := a.Ch("revoke-unrelated-sub-" + mode)
	unrelated := openRevocationConnection(b, revocationToken(unrelatedUser, "", "", 0))
	requireRevocationSubscribe(t, established, 2, channel, revoked, 0)
	requireRevocationSubscribe(t, established, 3, sibling,
		revocationToken(test.user, sibling, test.jti+"-sibling", test.cutoff-1), 0)
	requireRevocationSubscribe(t, refresh, 2, channel, replacement, 0)
	requireRevocationSubscribe(t, unrelated, 2, channel,
		revocationToken(unrelatedUser, channel, test.jti+"-unrelated", test.cutoff-1), 0)

	test.mutate(t, a, channel)
	frame := readProtocolReply(established)
	push := frame.GetPush()
	if frame.GetId() != 0 || push.GetChannel() != channel ||
		push.GetUnsubscribe().GetCode() != revocationSubscriptionGone {
		t.Fatalf("expected expired unsubscribe for %s, got %v", channel, frame)
	}
	requireRevocationSubscribe(t, established, 4, channel, revoked, revocationTokenExpired)
	fresh := openRevocationConnection(b, connectionToken)
	requireRevocationSubscribe(t, fresh, 2, channel, revoked, revocationTokenExpired)
	refresh.Send(fmt.Sprintf(`{"id":3,"sub_refresh":{"channel":%q,"token":%q}}`, channel, revoked))
	expectRevocationClose(t, b, refresh, revocationSubRefreshExpired)
	requireRevocationSubscribe(t, established, 5, channel, replacement, 0)

	publishRevocationMarker(t, a, sibling, "after-sibling-revocation", targetedConnection{name: "sibling", ws: established})
	publishRevocationMarker(t, a, channel, "after-subscription-revocation",
		targetedConnection{name: "replacement", ws: established}, targetedConnection{name: "unrelated", ws: unrelated})
}

func publishRevocationMarker(t *testing.T, s *h.Session, channel, marker string, recipients ...targetedConnection) {
	t.Helper()
	data, err := json.Marshal(marker)
	if err != nil {
		t.Fatal(err)
	}
	reply := callConnectionAPI(t, s, "publish", fmt.Sprintf(`{"channel":%q,"data":%s}`, channel, data))
	var position struct {
		Offset uint64 `json:"offset"`
		Epoch  string `json:"epoch"`
	}
	if reply.Error != nil || json.Unmarshal(reply.Result, &position) != nil || position.Offset != 1 || position.Epoch == "" {
		t.Fatalf("publishing %s failed: %+v", marker, reply)
	}
	for _, recipient := range recipients {
		frame := readProtocolReply(recipient.ws)
		push := frame.GetPush()
		pub := push.GetPub()
		if frame.GetId() != 0 || push.GetChannel() != channel || string(pub.GetData()) != string(data) ||
			pub.GetOffset() != position.Offset || pub.GetEpoch() != position.Epoch {
			t.Fatalf("%s expected %s publication on %s at offset %d in epoch %q, got %v",
				recipient.name, marker, channel, position.Offset, position.Epoch, frame)
		}
	}
}

func revocationToken(user, channel, jti string, iat int64) string {
	return h.HS256(h.Claims{Sub: user, Channel: channel, JTI: jti, IAT: iat, Exp: h.ExpIn(5 * time.Minute)})
}

func beginRevocationConnect(s *h.Session, token string) *h.WS {
	ws := s.Dial()
	ws.Send(fmt.Sprintf(`{"id":1,"connect":{"token":%q}}`, token))
	return ws
}

func openRevocationConnection(s *h.Session, token string) *h.WS {
	s.T.Helper()
	ws, _ := connectCallbackClient(s, fmt.Sprintf(`{"token":%q}`, token), "")
	return ws
}

func requireRevokedConnect(t *testing.T, s *h.Session, token string) {
	t.Helper()
	ws := beginRevocationConnect(s, token)
	reply := readProtocolReply(ws)
	if reply.GetId() != 1 || reply.GetConnect() != nil || reply.GetError().GetCode() != revocationTokenExpired {
		t.Fatalf("%s expected token expired on connect, got %v", s.Target.Name, reply)
	}
	ws.Close()
}

func requireRevocationSubscribe(t *testing.T, ws *h.WS, id uint32, channel, token string, code uint32) {
	t.Helper()
	ws.Send(fmt.Sprintf(`{"id":%d,"subscribe":{"channel":%q,"token":%q}}`, id, channel, token))
	reply := readProtocolReply(ws)
	if reply.GetId() != id || (code == 0 && (reply.GetSubscribe() == nil || reply.GetError() != nil)) ||
		(code != 0 && (reply.GetSubscribe() != nil || reply.GetError().GetCode() != code)) {
		t.Fatalf("subscribe %d to %q expected error %d, got %v", id, channel, code, reply)
	}
}

func expectRevocationClose(t *testing.T, s *h.Session, ws *h.WS, code int) {
	t.Helper()
	ws.Next()
	events := s.Transcript().Events
	event := events[len(events)-1]
	if event.Kind != "ws_close" || event.Code != code {
		t.Fatalf("%s expected close %d, got %s %d %s", s.Target.Name, code, event.Kind, event.Code, event.Body)
	}
}

func awaitUnblockedConnect(t *testing.T, s *h.Session, token string) {
	t.Helper()
	deadline := time.Now().Add(h.Deadline)
	for {
		probe := &h.Session{T: t, Target: s.Target}
		ws := beginRevocationConnect(probe, token)
		ws.Next()
		ws.Close()
		events := probe.Transcript().Events
		event := events[len(events)-1]
		if event.Kind == "ws_recv" {
			openRevocationConnection(s, token)
			return
		}
		if event.Code != revocationUserBlocked || time.Now().After(deadline) {
			t.Fatalf("%s did not allow connecting after unblock: %s %d %s", s.Target.Name, event.Kind, event.Code, event.Body)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
