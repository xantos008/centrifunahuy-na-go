package scenarios

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/centrifugal/protocol"
	h "github.com/xantos008/centrifunahuy-na-go/test/compat/harness"
)

// CS-SERVER-TAGS-FILTER-03 checks tagged publications sent directly by both
// kinds of gRPC subscribe stream. Companion subscriptions release each batch
// only after the client observes the preceding refresh reply.
func TestCS_SERVER_TAGS_FILTER_03(t *testing.T) {
	h.Profiles(t, "r")
	if h.Mode() == "record" {
		t.Skip("sut-only scenario")
	}
	for _, tc := range []struct {
		name      string
		namespace string
	}{{"uni", "streamuni"}, {"bidi", "streambi"}} {
		t.Run(tc.name, func(t *testing.T) {
			s := &h.Session{T: t, Target: h.SUT()}
			const user = "proxy-user"
			connectionToken := h.HS256(h.Claims{Sub: user})
			ws := connect(s, connectionToken)
			channel := s.Ch(tc.namespace + ":filter-feed-probe")
			controlChannel := s.Ch("streamuni:filter-control-" + tc.name + "-probe")
			ws.Send(fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q}}`, channel))
			if reply := readProtocolReply(ws); reply.Id != 2 || reply.Error != nil || string(reply.GetSubscribe().GetData()) != `"ready"` {
				t.Fatalf("expected filtered gRPC subscription: %v", reply)
			}

			expectDelivery := func(stage, source string) {
				t.Helper()
				control := connect(s, connectionToken)
				control.Send(fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q,"data":%q}}`, controlChannel, stage))
				if reply := readProtocolReply(control); reply.Id != 2 || reply.Error != nil || string(reply.GetSubscribe().GetData()) != fmt.Sprintf("%q", stage) {
					t.Fatalf("could not release stream fixture stage %q: %v", stage, reply)
				}
				control.Close()

				pub := readTaggedPush(s, ws, channel)
				if pub.Tags["source"] != source || string(pub.Data) != fmt.Sprintf("%q", stage) || pub.Offset != 0 {
					t.Fatalf("expected only the %q publication tagged %s at offset 0: %v", stage, source, pub)
				}
			}
			refresh := func(id uint32, policy json.RawMessage) {
				t.Helper()
				token := h.HS256(h.Claims{Sub: user, Channel: channel, Exp: h.ExpIn(time.Minute), ServerTagsFilter: policy})
				ws.Send(fmt.Sprintf(`{"id":%d,"sub_refresh":{"channel":%q,"token":%q}}`, id, channel, token))
				if reply := readProtocolReply(ws); reply.Id != id || reply.Error != nil || !reply.GetSubRefresh().GetExpires() {
					t.Fatalf("expected successful sub refresh %d: %v", id, reply)
				}
			}

			expectDelivery("initial", "engineering")
			refresh(3, json.RawMessage(`{"key":"source","cmp":"eq","val":"sales"}`))
			expectDelivery("replaced", "sales")
			refresh(4, nil)
			expectDelivery("omitted", "sales")

			invalidPolicy := h.HS256(h.Claims{
				Sub: user, Channel: channel, Exp: h.ExpIn(time.Minute),
				ServerTagsFilter: json.RawMessage(`{"key":"source","cmp":"invalid","val":"engineering"}`),
			})
			ws.Send(fmt.Sprintf(`{"id":5,"sub_refresh":{"channel":%q,"token":%q}}`, channel, invalidPolicy))
			if reply := readProtocolReply(ws); reply.Id != 5 || reply.GetError().GetCode() != 107 || reply.SubRefresh != nil {
				t.Fatalf("expected invalid-policy sub refresh error: %v", reply)
			}
			expectDelivery("after-error", "sales")
			ws.Close()
		})
	}
}

func TestCS_PROXY_07(t *testing.T) {
	h.Profiles(t, "r")
	h.Run(t, "CS-PROXY-07", func(s *h.Session) {
		token := h.HS256(h.Claims{Sub: "proxy-user"})
		bidi, uni := connect(s, token), connect(s, token)
		bidiChannel, uniChannel := s.Ch("streambi:feed"), s.Ch("streamuni:feed")

		next := func(ws *h.WS) *protocol.Reply {
			s.T.Helper()
			ws.Recv(1)
			var reply protocol.Reply
			ws.Last(&reply)
			return &reply
		}
		subscribe := func(ws *h.WS, channel, data string) {
			s.T.Helper()
			ws.Send(fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q,"data":%s,"positioned":true,"recoverable":true}}`, channel, data))
			reply := next(ws)
			sub := reply.GetSubscribe()
			if reply.Id != 2 || reply.Error != nil || sub == nil || string(sub.Data) != data ||
				sub.Positioned || sub.Recoverable || sub.Epoch != "" || sub.Offset != 0 {
				s.T.Fatalf("unexpected stream subscribe reply on %s: %v", channel, reply)
			}
		}
		publication := func(ws *h.WS, channel, source, data string) {
			s.T.Helper()
			reply := next(ws)
			push := reply.GetPush()
			pub := push.GetPub()
			if reply.Id != 0 || push.GetChannel() != channel || pub.GetTags()["source"] != source ||
				string(pub.GetData()) != data || pub.GetOffset() != 0 {
				s.T.Fatalf("unexpected stream publication on %s: %v", channel, reply)
			}
		}
		subscribe(bidi, bidiChannel, `{"mode":"bidirectional"}`)
		const echo = `{"event":"from-client"}`
		bidi.Send(fmt.Sprintf(`{"id":3,"publish":{"channel":%q,"data":%s}}`, bidiChannel, echo))
		if reply := next(bidi); reply.Id != 3 || reply.Publish == nil || reply.Error != nil {
			s.T.Fatalf("bidirectional stream publish failed: %v", reply)
		}

		// Opening the companion stream releases the echo on the first socket.
		subscribe(uni, uniChannel, `{"mode":"unidirectional"}`)
		publication(uni, uniChannel, "backend", `{"event":"welcome"}`)
		publication(bidi, bidiChannel, "client", echo)
		reply := next(bidi)
		push := reply.GetPush()
		if reply.Id != 0 || push.GetChannel() != bidiChannel || push.GetUnsubscribe().GetCode() != 2500 ||
			push.GetUnsubscribe().GetReason() != "insufficient state" {
			s.T.Fatalf("expected insufficient state after interrupted stream: %v", reply)
		}

		uni.Send(fmt.Sprintf(`{"id":3,"publish":{"channel":%q,"data":%s}}`, uniChannel, echo))
		if reply := next(uni); reply.Id != 3 || reply.Error.GetCode() != 108 || reply.Error.GetMessage() != "not available" || reply.Publish != nil {
			s.T.Fatalf("expected publish to be unavailable on unidirectional stream: %v", reply)
		}
		for _, tc := range []struct {
			ws      *h.WS
			channel string
		}{{bidi, s.Ch("streambi:denied")}, {uni, s.Ch("streamuni:denied")}} {
			tc.ws.Send(fmt.Sprintf(`{"id":4,"subscribe":{"channel":%q}}`, tc.channel))
			if reply := next(tc.ws); reply.Id != 4 || reply.Error.GetCode() != 470 || reply.Error.GetMessage() != "fixture denied" || reply.Subscribe != nil {
				s.T.Fatalf("expected application rejection on %s: %v", tc.channel, reply)
			}
		}
	})
}

func TestCS_PROXY_11(t *testing.T) {
	h.Profiles(t, "r")
	h.Run(t, "CS-PROXY-11", func(s *h.Session) {
		ws, client := leaseClient(s, h.Claims{Sub: "proxy-user", Info: &h.Info{Name: "initial"}})
		channel := s.Ch("namedstream:feed")
		start := time.Now()
		ws.Send(fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q,"data":"slow"}}`, channel))
		ws.Recv(1)
		var timeout protocol.Reply
		ws.Last(&timeout)
		e := timeout.GetError()
		if timeout.Id != 2 || timeout.Subscribe != nil || e.GetCode() != 100 ||
			e.GetMessage() != "internal server error" || !e.GetTemporary() || time.Since(start) < time.Second {
			s.T.Fatalf("expected temporary error 100 after the first-response deadline: %v", &timeout)
		}

		// Retry the same channel and keep reading beyond the first-response deadline.
		ws.Send(fmt.Sprintf(`{"id":3,"subscribe":{"channel":%q,"data":"ready"}}`, channel))
		ws.Recv(1)
		var ack protocol.Reply
		ws.Last(&ack)
		if ack.Id != 3 || ack.Error != nil || string(ack.GetSubscribe().GetData()) != `"alternate_lease"` {
			s.T.Fatalf("expected named stream acknowledgement after retry: %v", &ack)
		}
		ws.Recv(1)
		var delivery protocol.Reply
		ws.Last(&delivery)
		push := delivery.GetPush()
		pub := push.GetPub()
		if delivery.Id != 0 || push.GetChannel() != channel || string(pub.GetData()) != `"still-active"` ||
			pub.GetTags()["source"] != "alternate_lease" {
			s.T.Fatalf("expected a publication on the retried stream: %v", &delivery)
		}

		lease := s.Ch("namedlease:renew")
		subscribeLease(s, ws, 4, lease)
		awaitLeaseInfo(s, ws, lease, client, "proxy-user", `{"name":"initial"}`, `{"source":"alternate_lease"}`, 15*time.Second)
	})
}
