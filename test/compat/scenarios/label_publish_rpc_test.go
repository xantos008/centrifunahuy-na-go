// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package scenarios

import (
	"fmt"
	"testing"

	"github.com/centrifugal/protocol"
	h "github.com/xantos008/centrifunahuy-na-go/test/compat/harness"
)

// CS-LABEL-03 observes the sender's connection labels at two application callbacks.
func TestCS_LABEL_03(t *testing.T) {
	h.Profiles(t, "r", "p")
	if h.Mode() == "record" {
		t.Skip("sut-only scenario")
	}
	s := &h.Session{T: t, Target: h.SUT()}
	channel := s.Ch("proxywrite:labels")
	reader := connect(s, h.HS256(h.Claims{Sub: "reader"}))
	reader.Send(fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q}}`, channel))
	reader.Recv(1)
	var sub protocol.Reply
	reader.Last(&sub)
	if sub.Id != 2 || sub.Subscribe == nil || sub.Error != nil {
		t.Fatalf("reader subscribe failed: %v", &sub)
	}

	var observations h.Transcript
	for _, tc := range []struct {
		name   string
		labels map[string]string
	}{
		{"labeled", map[string]string{"region": "eu", "tier": "standard"}},
		{"unlabeled", nil},
	} {
		token := h.HS256(h.Claims{Sub: "proxy-user", Labels: tc.labels})
		writer, client := connectLabelClient(s, fmt.Sprintf(`{"token":%q}`, token), "")
		writer.Send(fmt.Sprintf(`{"id":2,"publish":{"channel":%q,"data":"probe"}}`, channel))
		writer.Recv(1)
		var ack protocol.Reply
		writer.Last(&ack)
		if ack.Id != 2 || ack.Publish == nil || ack.Error != nil {
			t.Fatalf("%s: publish failed: %v", tc.name, &ack)
		}
		reader.Recv(1)
		var delivered protocol.Reply
		reader.Last(&delivered)
		push := delivered.GetPush()
		if push.GetChannel() != channel || push.GetPub() == nil {
			t.Fatalf("%s: unexpected publication: %v", tc.name, &delivered)
		}
		recordLabelCallback(t, &observations, "publish_callback", tc.name, client, push.GetPub().Data)

		writer.Send(`{"id":3,"rpc":{"method":"probe:labels","data":"probe"}}`)
		writer.Recv(1)
		var rpc protocol.Reply
		writer.Last(&rpc)
		if rpc.Id != 3 || rpc.Rpc == nil || rpc.Error != nil {
			t.Fatalf("%s: RPC failed: %v", tc.name, &rpc)
		}
		recordLabelCallback(t, &observations, "rpc_callback", tc.name, client, rpc.Rpc.Data)
	}
	assertLabelTranscript(t, "CS-LABEL-03", observations)
}
