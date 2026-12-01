// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package scenarios

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/centrifugal/protocol"
	h "github.com/xantos008/centrifunahuy-na-go/test/compat/harness"
)

// CS-META-01 observes global connection JWT metadata mapping (PRO-10.01).
func TestCS_META_01(t *testing.T) {
	h.Profiles(t, "m", "r")
	if h.Mode() == "record" {
		t.Skip("sut-only scenario")
	}
	target := h.SUTDefault()
	if err := h.WaitReady(target, h.Deadline); err != nil {
		t.Fatal(err)
	}

	s := &h.Session{T: t, Target: target}
	var observations h.Transcript
	open := func(claims h.Claims) (*h.WS, string) {
		t.Helper()
		return connectCallbackClient(s, fmt.Sprintf(`{"token":%q}`, h.HS256(claims)), "")
	}
	observeSubscribe := func(ws *h.WS, client string, id uint32, step string) {
		t.Helper()
		ch := s.Ch("proxied:allowed-meta-" + step)
		ws.Send(fmt.Sprintf(`{"id":%d,"subscribe":{"channel":%q}}`, id, ch))
		ws.Recv(1)
		var reply protocol.Reply
		ws.Last(&reply)
		if reply.Id != id || reply.Error != nil || reply.Subscribe == nil {
			t.Fatalf("%s: unexpected subscribe result: %v", step, &reply)
		}
		recordCallback(t, &observations, "subscribe_callback", step, client, reply.Subscribe.Data)
	}

	const user = "proxy-user"
	ws, client := open(h.Claims{
		Sub: user, Exp: h.ExpIn(time.Minute),
		Meta:       json.RawMessage(`{"region":"direct","nullable":"direct","missing":"keep","origin":{"type":"token"}}`),
		Labels:     map[string]string{"region": "direct", "role": "reader"},
		Deployment: json.RawMessage(`{"region":"eu","active":false,"count":9007199254740993,"settings":{"priority":1},"features":["beta","ga"],"nullable":null}`),
	})
	observeSubscribe(ws, client, 2, "mapped")
	observeMetaOptOut(s, &observations, ws, client)

	replacement := h.Claims{
		Sub: user, Exp: h.ExpIn(2 * time.Minute),
		Deployment: json.RawMessage(`{"region":"apac"}`),
	}
	if h.Profile() == "m" {
		refreshJWTClient(t, ws, 4, h.HS256(replacement))
		observeSubscribe(ws, client, 5, "after-refresh")
	}

	fresh, freshID := open(replacement)
	observeSubscribe(fresh, freshID, 2, "replacement-connection")
	unmapped, unmappedID := open(h.Claims{Sub: user})
	observeSubscribe(unmapped, unmappedID, 2, "no-matching-paths")
	assertCallbackTranscript(t, "CS-META-01", observations)
}

func observeMetaOptOut(s *h.Session, observations *h.Transcript, writer *h.WS, client string) {
	s.T.Helper()
	channel := s.Ch("proxywrite:meta-opt-out")
	reader := connect(s, h.HS256(h.Claims{Sub: "reader"}))
	reader.Send(fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q}}`, channel))
	reader.Recv(1)
	var sub protocol.Reply
	reader.Last(&sub)
	if sub.Id != 2 || sub.Error != nil || sub.Subscribe == nil {
		s.T.Fatalf("reader subscribe failed: %v", &sub)
	}
	writer.Send(fmt.Sprintf(`{"id":3,"publish":{"channel":%q,"data":"probe"}}`, channel))
	writer.Recv(1)
	var ack protocol.Reply
	writer.Last(&ack)
	if ack.Id != 3 || ack.Error != nil || ack.Publish == nil {
		s.T.Fatalf("publish failed: %v", &ack)
	}
	reader.Recv(1)
	var delivered protocol.Reply
	reader.Last(&delivered)
	push := delivered.GetPush()
	if push.GetChannel() != channel || push.GetPub() == nil {
		s.T.Fatalf("unexpected publication: %v", &delivered)
	}
	recordCallback(s.T, observations, "publish_callback", "opt-out", client, push.GetPub().Data)
}
