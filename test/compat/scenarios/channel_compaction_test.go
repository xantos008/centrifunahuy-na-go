// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package scenarios

import (
	"fmt"
	"testing"
	"time"

	centrifuge "github.com/centrifugal/centrifuge-go"
	"github.com/centrifugal/protocol"
	h "github.com/xantos008/centrifunahuy-na-go/test/compat/harness"
	"google.golang.org/protobuf/proto"
)

// CS-CHANNEL-COMPACTION-01 asserts the source-derived PRO-23.02 contract on
// Cedrazeka. The pinned documentation and client.proto describe negotiation
// and the mutually exclusive channel identifiers in live publications.
func TestCS_CHANNEL_COMPACTION_01(t *testing.T) {
	h.Profiles(t, "m")
	if h.Mode() == "record" {
		t.Skip("sut-only scenario")
	}

	for _, encoding := range []string{"json", "protobuf"} {
		t.Run(encoding, func(t *testing.T) {
			target := bandwidthTarget()
			s := &h.Session{T: t, Target: target}
			channel := s.Ch("pub:" + encoding + "-a-long-channel-name")
			control := s.Ch("plain:" + encoding + "-compaction-disabled")
			token := h.HS256(h.Claims{Sub: "compaction-reader"})
			connect := func(s *h.Session) (*h.WS, func(*protocol.Command) *protocol.Reply) {
				ws := s.Dial
				if encoding == "protobuf" {
					ws = s.DialProtobuf
				}
				conn := ws()
				command := func(cmd *protocol.Command) *protocol.Reply {
					t.Helper()
					if encoding == "protobuf" {
						conn.SendCmd(cmd)
					} else {
						data, err := protocol.NewJSONCommandEncoder().Encode(cmd)
						if err != nil {
							t.Fatal(err)
						}
						conn.Send(string(data))
					}
					reply := readProtocolReply(conn)
					if reply.Id != cmd.Id || reply.Error != nil {
						t.Fatalf("command %d failed: %v", cmd.Id, reply)
					}
					return reply
				}
				if reply := command(&protocol.Command{Id: 1, Connect: &protocol.ConnectRequest{Token: token}}); reply.Connect == nil {
					t.Fatalf("expected connect result, got %v", reply)
				}
				return conn, command
			}
			const offerCompaction = 1 << 0
			subscribe := func(command func(*protocol.Command) *protocol.Reply, id uint32, name string, flag int64, negotiated bool) int64 {
				t.Helper()
				reply := command(&protocol.Command{
					Id: id, Subscribe: &protocol.SubscribeRequest{Channel: name, Flag: flag},
				})
				if reply.Subscribe == nil || (negotiated && reply.Subscribe.Id <= 0) || (!negotiated && reply.Subscribe.Id != 0) {
					t.Fatalf("subscribe to %s with flags %d, want compaction=%t, got %v", name, flag, negotiated, reply)
				}
				return reply.Subscribe.Id
			}
			checkPush := func(conn *h.WS, name string, id int64, sequence int) *protocol.Push {
				t.Helper()
				reply := readProtocolReply(conn)
				push := reply.GetPush()
				want := fmt.Sprintf(`{"sequence":%d}`, sequence)
				if reply.Id != 0 || reply.Error != nil || push == nil || push.Id != id ||
					push.Channel != name || string(push.GetPub().GetData()) != want {
					t.Fatalf("expected publication %s on channel %q with numeric ID %d, got %v", want, name, id, reply)
				}
				if encoding == "json" {
					var frame struct {
						Push struct {
							ID      *int64  `json:"id"`
							Channel *string `json:"channel"`
						} `json:"push"`
					}
					conn.Last(&frame)
					if (frame.Push.ID != nil) != (id > 0) || (frame.Push.Channel != nil) != (name != "") {
						t.Fatalf("unexpected JSON identifier fields in %v", push)
					}
				}
				return push
			}

			compact, compactCommand := connect(s)
			legacy, legacyCommand := connect(s)
			channelID := subscribe(compactCommand, 2, channel, offerCompaction, true)
			subscribe(legacyCommand, 2, channel, 0, false)
			subscribe(compactCommand, 3, control, offerCompaction, false)
			publishCompactionFixture(s, channel, 1)
			checkPush(compact, "", channelID, 1)
			legacyPush := checkPush(legacy, channel, 0, 1)

			if h.Mode() == "diff" {
				ref := &h.Session{T: t, Target: h.Ref()}
				refConn, refCommand := connect(ref)
				subscribe(refCommand, 2, channel, 0, false)
				publishCompactionFixture(ref, channel, 1)
				refPush := checkPush(refConn, channel, 0, 1)
				if !proto.Equal(refPush, legacyPush) {
					t.Fatalf("legacy publication differs: reference %v, Cedrazeka %v", refPush, legacyPush)
				}
			}

			if reply := compactCommand(&protocol.Command{Id: 4, Unsubscribe: &protocol.UnsubscribeRequest{Channel: channel}}); reply.Unsubscribe == nil {
				t.Fatalf("expected unsubscribe result, got %v", reply)
			}
			publishCompactionFixture(s, channel, 2)
			publishCompactionFixture(s, control, 3)
			checkPush(legacy, channel, 0, 2)
			checkPush(compact, control, 0, 3)

			subscribe(compactCommand, 5, channel, 0, false)
			publishCompactionFixture(s, channel, 4)
			checkPush(compact, channel, 0, 4)
			checkPush(legacy, channel, 0, 4)

			compact.Close()
			reconnected, reconnectCommand := connect(s)
			reconnectedID := subscribe(reconnectCommand, 2, channel, offerCompaction, true)
			publishCompactionFixture(s, channel, 5)
			checkPush(reconnected, "", reconnectedID, 5)
			checkPush(legacy, channel, 0, 5)
		})
	}
}

// CS-CHANNEL-COMPACTION-02 exercises automatic channel ID routing with the
// baseline-pinned SDK, including resubscription on the same connection and on
// a new connection after a server-initiated reconnect.
func TestCS_CHANNEL_COMPACTION_02(t *testing.T) {
	h.Profiles(t, "m")
	if h.Mode() == "record" {
		t.Skip("sut-only scenario")
	}

	for _, test := range []struct {
		encoding  string
		newClient func(string, centrifuge.Config) *centrifuge.Client
	}{
		{"json", centrifuge.NewJsonClient},
		{"protobuf", centrifuge.NewProtobufClient},
	} {
		t.Run(test.encoding, func(t *testing.T) {
			s := &h.Session{T: t, Target: bandwidthTarget()}
			channel := s.Ch("pub:sdk-compaction-" + test.encoding)
			user := s.Ch("sdk-compaction-reader-" + test.encoding)
			client := test.newClient(s.Target.WSURL(), centrifuge.Config{
				Token: h.HS256(h.Claims{Sub: user}),
			})
			t.Cleanup(client.Close)
			sub, err := client.NewSubscription(channel)
			if err != nil {
				t.Fatal(err)
			}
			subscribed := make(chan struct{}, 4)
			publications := make(chan string, 4)
			connected := make(chan string, 4)
			sub.OnSubscribed(func(centrifuge.SubscribedEvent) { subscribed <- struct{}{} })
			sub.OnPublication(func(event centrifuge.PublicationEvent) { publications <- string(event.Data) })
			client.OnConnected(func(event centrifuge.ConnectedEvent) { connected <- event.ClientID })

			publishAndReceive := func(sequence int) {
				t.Helper()
				awaitCompactionEvent(t, subscribed, "subscription")
				publishCompactionFixture(s, channel, sequence)
				want := fmt.Sprintf(`{"sequence":%d}`, sequence)
				if got := awaitCompactionEvent(t, publications, "publication"); got != want {
					t.Fatalf("expected SDK publication %s, got %s", want, got)
				}
			}

			if err := sub.Subscribe(); err != nil {
				t.Fatal(err)
			}
			if err := client.Connect(); err != nil {
				t.Fatal(err)
			}
			initial := awaitCompactionEvent(t, connected, "initial connection")
			publishAndReceive(1)

			if err := sub.Unsubscribe(); err != nil {
				t.Fatal(err)
			}
			if err := sub.Subscribe(); err != nil {
				t.Fatal(err)
			}
			publishAndReceive(2)

			body := s.API(h.APIRequest{
				Path: "/api/disconnect",
				Body: fmt.Sprintf(`{"user":%q,"disconnect":{"code":3011,"reason":"force reconnect"}}`, user),
			})
			if string(body) != `{"result":{}}` {
				t.Fatalf("request for client reconnect failed: %s", body)
			}
			if reconnect := awaitCompactionEvent(t, connected, "reconnection"); reconnect == "" || reconnect == initial {
				t.Fatalf("expected a fresh SDK connection, got %q after %q", reconnect, initial)
			}
			publishAndReceive(3)
		})
	}
}

func bandwidthTarget() h.Target {
	return alternateTarget("sut-bandwidth", "COMPAT_SUT_BANDWIDTH_URL", "http://127.0.0.1:28012")
}

func publishCompactionFixture(s *h.Session, channel string, sequence int) {
	s.T.Helper()
	body := s.API(h.APIRequest{
		Path: "/api/publish",
		Body: fmt.Sprintf(`{"channel":%q,"data":{"sequence":%d}}`, channel, sequence),
	})
	if string(body) != `{"result":{}}` {
		s.T.Fatalf("publish to %s failed: %s", channel, body)
	}
}

func awaitCompactionEvent[T any](t *testing.T, events <-chan T, name string) T {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-time.After(h.Deadline):
		t.Fatalf("timed out waiting for SDK %s", name)
		return *new(T)
	}
}
