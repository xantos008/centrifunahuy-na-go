// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package scenarios

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/centrifugal/protocol"
	h "github.com/xantos008/centrifunahuy-na-go/test/compat/harness"
)

// CS-LABEL-04 checks the map callbacks in PRO-11.04.
func TestCS_LABEL_04(t *testing.T) {
	h.Profiles(t, "r", "p")
	if h.Mode() == "record" {
		t.Skip("sut-only scenario")
	}
	s := &h.Session{T: t, Target: h.SUT()}
	ch := s.Ch("mapproxy:labels-callbacks")
	reader := connect(s, h.HS256(h.Claims{Sub: "map-reader"}))
	reader.Send(fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q,"type":1,"phase":2}}`, ch))
	reader.Recv(1)
	var reply protocol.Reply
	reader.Last(&reply)
	if reply.Id != 2 || reply.Error != nil || reply.GetSubscribe().GetType() != 1 ||
		!reply.Subscribe.Recoverable || len(reply.Subscribe.State) != 0 {
		t.Fatalf("unexpected initial map subscription: %v", &reply)
	}

	open := func(labels map[string]string) (*h.WS, string) {
		t.Helper()
		token := h.HS256(h.Claims{Sub: "map-writer", Meta: json.RawMessage(`{"name":"map-meta"}`), Labels: labels})
		return connectCallbackClient(s, fmt.Sprintf(`{"token":%q}`, token), "")
	}
	labeled, labeledID := open(map[string]string{"region": "eu", "tier": "standard"})
	unlabeled, unlabeledID := open(nil)
	if labeledID == unlabeledID {
		t.Fatalf("same-user connections share client ID %q", labeledID)
	}

	var observations h.Transcript
	var offset uint64
	for _, writer := range []struct {
		ws     *h.WS
		client string
		step   string
	}{
		{ws: labeled, client: labeledID, step: "labeled"},
		{ws: unlabeled, client: unlabeledID, step: "unlabeled"},
	} {
		for _, action := range []struct {
			id      uint32
			kind    string
			tag     string
			command string
			data    string
			removed bool
		}{
			{id: 2, kind: "map_publish_callback", tag: "put", command: `"data":"client"`, data: `"callback"`},
			{id: 3, kind: "map_remove_callback", tag: "remove", command: `"removed":true`, removed: true},
		} {
			writer.ws.Send(fmt.Sprintf(`{"id":%d,"publish":{"channel":%q,"type":1,"key":"input",%s}}`, action.id, ch, action.command))
			writer.ws.Recv(1)
			var ack protocol.Reply
			writer.ws.Last(&ack)
			// The v6.10.3 behavior exercised by CS-MAP-02 applies both writes
			// even though each writer receives a bad-request reply.
			if ack.Id != action.id || ack.GetError().GetCode() != 107 || ack.GetError().GetMessage() != "bad request" {
				t.Fatalf("%s %s: unexpected writer reply: %v", writer.step, action.kind, &ack)
			}
			reader.Recv(1)
			var delivered protocol.Reply
			reader.Last(&delivered)
			push := delivered.GetPush()
			pub := push.GetPub()
			offset++
			if push.GetChannel() != ch || pub.GetKey() != "stored" || pub.GetRemoved() != action.removed ||
				pub.GetOffset() != offset || string(pub.GetData()) != action.data || pub.GetTags()["action"] != action.tag {
				t.Fatalf("%s %s: unexpected map delivery: %v", writer.step, action.kind, &delivered)
			}
			body := json.RawMessage(pub.GetTags()["callback"])
			var callback struct {
				Client string `json:"client"`
			}
			if err := json.Unmarshal(body, &callback); err != nil {
				t.Fatalf("%s %s: malformed callback data %q: %v", writer.step, action.kind, body, err)
			}
			if callback.Client != writer.client {
				t.Fatalf("%s %s: callback saw client %q, want %q", writer.step, action.kind, callback.Client, writer.client)
			}
			observations.Events = append(observations.Events, h.Event{Kind: action.kind, Text: writer.step, Body: body})
		}
	}
	assertCallbackTranscript(t, "CS-LABEL-04", observations)
}
