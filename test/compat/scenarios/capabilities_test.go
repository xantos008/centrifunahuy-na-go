// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package scenarios

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"

	h "github.com/xantos008/centrifunahuy-na-go/test/compat/harness"
)

// CS-CAPS-01 checks connection and subscription token grants in PRO-17.01–02.
func TestCS_CAPS_01(t *testing.T) {
	h.Profiles(t, "m")
	if h.Mode() == "record" {
		t.Skip("sut-only scenario")
	}
	s := &h.Session{T: t, Target: h.SUT()}
	var observations h.Transcript
	overlap := s.Ch("closed:caps-overlap")
	scoped := s.Ch("closed:caps-scoped")
	unrelated := s.Ch("closed:caps-unrelated")
	runSuffix := []byte(s.Ch(""))

	open := func(claims h.Claims) *h.WS {
		t.Helper()
		ws, _ := connectCallbackClient(s, fmt.Sprintf(`{"token":%q}`, h.HS256(claims)), "")
		return ws
	}
	read := func(ws *h.WS) json.RawMessage {
		t.Helper()
		ws.Recv(1)
		var body json.RawMessage
		ws.Last(&body)
		return body
	}
	observe := func(step string, body json.RawMessage) {
		observations.Events = append(observations.Events, h.Event{
			Kind: "ws_recv",
			Text: step,
			Body: bytes.ReplaceAll(body, runSuffix, []byte("-RUN")),
		})
	}
	send := func(ws *h.WS, id int, method, params string) {
		t.Helper()
		ws.Send(fmt.Sprintf(`{"id":%d,%q:%s}`, id, method, params))
	}
	call := func(ws *h.WS, id int, method, params, step string) {
		t.Helper()
		send(ws, id, method, params)
		observe(step, read(ws))
	}
	channel := func(name string) string { return fmt.Sprintf(`{"channel":%q}`, name) }
	publish := func(name, event string) string {
		return fmt.Sprintf(`{"channel":%q,"data":{"event":%q}}`, name, event)
	}
	tokenSubscribe := func(name string, allow ...string) string {
		token := h.HS256(h.Claims{Sub: "subscriber", Channel: name, Allow: allow})
		return fmt.Sprintf(`{"channel":%q,"token":%q}`, name, token)
	}

	connection := open(h.Claims{Sub: "connection-caps", Caps: []h.Capability{
		{Channels: []string{overlap}, Allow: []string{"sub"}},
		{Channels: []string{"closed:caps-overlap-*"}, Allow: []string{"pub"}, Match: "wildcard"},
	}})
	subscription := open(h.Claims{Sub: "subscriber"})
	call(subscription, 2, "subscribe", tokenSubscribe(overlap), "observer subscribes")
	call(connection, 2, "publish", publish(overlap, "connection"), "connection publish")
	observe("connection publication delivered", read(subscription))
	call(connection, 3, "subscribe", channel(overlap), "connection subscribe")
	call(connection, 4, "subscribe", channel(unrelated), "unrelated subscribe denied")
	call(connection, 5, "publish", publish(unrelated, "denied"), "unrelated publish denied")

	call(subscription, 3, "publish", publish(scoped, "denied"), "publish before subscription denied")
	call(subscription, 4, "subscribe", tokenSubscribe(scoped, "pub"), "subscribe with publish grant")
	call(subscription, 5, "publish", publish(overlap, "denied"), "publish on other subscription denied")
	send(subscription, 6, "publish", publish(scoped, "subscription"))
	// The publisher is also subscribed. Collect its acknowledgement and push
	// independently of their relative order.
	var ack, push json.RawMessage
	for range 2 {
		body := read(subscription)
		var frame struct {
			ID int
		}
		if err := json.Unmarshal(body, &frame); err != nil {
			t.Fatal(err)
		}
		if frame.ID == 6 {
			ack = body
		} else if frame.ID == 0 {
			push = body
		} else {
			t.Fatalf("unexpected subscription publish frame: %s", body)
		}
	}
	observe("subscription publish", ack)
	observe("subscription publication delivered", push)
	call(subscription, 7, "unsubscribe", channel(scoped), "unsubscribe")
	call(subscription, 8, "publish", publish(scoped, "denied"), "publish after unsubscribe denied")

	assertCallbackTranscript(t, "CS-CAPS-01", observations)
}
