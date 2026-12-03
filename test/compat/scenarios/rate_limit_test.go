// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package scenarios

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/centrifugal/protocol"
	h "github.com/xantos008/centrifunahuy-na-go/test/compat/harness"
)

func TestCS_RATE_01(t *testing.T) {
	h.Profiles(t, "m")
	if h.Mode() == "record" {
		t.Skip("operation limits use the public PRO contract")
	}
	s := &h.Session{T: t, Target: h.SUTDefault()}
	channel := s.Ch("pub:rate")
	token := h.HS256(h.Claims{Sub: "rate-user"})
	reader := connect(s, token)
	defer reader.Close()
	reader.Send(fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q}}`, channel))
	reader.Recv(1)
	var subscription protocol.Reply
	reader.Last(&subscription)
	if subscription.Id != 2 || subscription.Subscribe == nil {
		t.Fatalf("subscribe: %v", &subscription)
	}

	var observations h.Transcript
	publish := func(ws *h.WS, id, seq int, allowed bool) {
		t.Helper()
		ws.Send(fmt.Sprintf(`{"id":%d,"publish":{"channel":%q,"data":%d}}`, id, channel, seq))
		ws.Recv(1)
		var reply protocol.Reply
		ws.Last(&reply)
		if int(reply.Id) != id || (allowed && (reply.Publish == nil || reply.Error != nil)) ||
			(!allowed && (reply.GetError().GetCode() != 111 || !reply.GetError().GetTemporary())) {
			t.Fatalf("publication %d: %v", seq, &reply)
		}
		var body json.RawMessage
		ws.Last(&body)
		observations.Events = append(observations.Events, h.Event{Kind: "ws_recv", Body: body})
	}
	writer := connect(s, token)
	defer writer.Close()
	publish(writer, 2, 1, true)
	publish(writer, 3, 2, false)
	peer := connect(s, token)
	defer peer.Close()
	publish(peer, 2, 3, true)
	for _, want := range []string{"1", "3"} {
		reader.Recv(1)
		var reply protocol.Reply
		reader.Last(&reply)
		if push := reply.GetPush(); push.GetChannel() != channel || string(push.GetPub().GetData()) != want {
			t.Fatalf("expected publication %s on %s, got %v", want, channel, &reply)
		}
	}
	assertCallbackTranscript(t, "CS-RATE-01", observations)
}
