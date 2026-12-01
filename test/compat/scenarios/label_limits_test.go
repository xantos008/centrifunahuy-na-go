// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package scenarios

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/centrifugal/protocol"
	h "github.com/xantos008/centrifunahuy-na-go/test/compat/harness"
)

// CS-LABEL-06 observes configured connection label limits (EXT-10).
func TestCS_LABEL_06(t *testing.T) {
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

	key := strings.Repeat("é", 8)
	value := strings.Repeat("é", 24)
	nearCount := make(map[string]string, 7)
	for i := 1; i <= 7; i++ {
		nearCount[fmt.Sprintf("k%d", i)] = "ok"
	}
	boundary := maps.Clone(nearCount)
	boundary[key] = value
	overflowCount := maps.Clone(boundary)
	overflowCount["extra"] = "ok"

	type probe struct {
		step   string
		labels map[string]string
	}
	rejections := []probe{
		{"count", overflowCount},
		{"key-bytes", map[string]string{key + "x": "ok"}},
		{"value-bytes", map[string]string{"region": value + "x"}},
	}
	jwt := func(labels map[string]string, deployment json.RawMessage) string {
		token := h.HS256(h.Claims{Sub: "proxy-user", Labels: labels, Deployment: deployment})
		return fmt.Sprintf(`{"token":%q}`, token)
	}
	proxy := func(labels map[string]string) string {
		t.Helper()
		data, err := json.Marshal(labels)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf(`{"name":"proxy-label-limits","data":%s}`, data)
	}
	mapped := func(region string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"region":%q}`, region))
	}
	accept := func(session *h.Session, step, request, wantData string) {
		t.Helper()
		ws, client := connectCallbackClient(session, request, wantData)
		defer ws.Close()
		observeLabelSubscribe(session, &observations, ws, client, 2, step)
	}

	for _, rejection := range rejections {
		observeLimitedConnect(s, &observations, "jwt-"+rejection.step, jwt(rejection.labels, nil), false)
	}
	accept(s, "jwt-boundary", jwt(boundary, nil), "")
	observeLimitedConnect(s, &observations, "mapped-count", jwt(boundary, mapped("eu")), false)
	observeLimitedConnect(s, &observations, "mapped-value-bytes", jwt(nil, mapped(value+"x")), false)
	nearCount["region"] = value + "x"
	accept(s, "mapped-boundary", jwt(nearCount, mapped(value)), "")

	for _, rejection := range rejections {
		observeLimitedConnect(s, &observations, "proxy-"+rejection.step, proxy(rejection.labels), true)
	}
	backend := `"http"`
	if h.Profile() == "r" {
		backend = `"grpc"`
	}
	accept(s, "proxy-boundary", proxy(boundary), backend)

	unlimited := maps.Clone(overflowCount)
	delete(unlimited, key)
	unlimited[key+"x"] = value + "x"
	accept(&h.Session{T: t, Target: h.SUT()}, "default-unlimited", jwt(unlimited, nil), "")
	assertCallbackTranscript(t, "CS-LABEL-06", observations)
}

func observeLimitedConnect(s *h.Session, observations *h.Transcript, step, request string, viaProxy bool) {
	s.T.Helper()
	ws := s.Dial()
	defer ws.Close()
	ws.Send(fmt.Sprintf(`{"id":1,"connect":%s}`, request))
	ws.Next()
	events := s.Transcript().Events
	event := events[len(events)-1]
	if viaProxy {
		if event.Kind != "ws_recv" {
			s.T.Fatalf("%s: expected temporary connect error, got %v", step, event)
		}
		var reply protocol.Reply
		ws.Last(&reply)
		e := reply.GetError()
		if reply.Id != 1 || reply.Connect != nil || e.GetCode() != 100 || e.GetMessage() != "internal server error" || !e.GetTemporary() {
			s.T.Fatalf("%s: unexpected connect result: %v", step, &reply)
		}
		event.Text = step
	} else {
		if event.Kind != "ws_close" || event.Code != 3500 || event.Text != "invalid token" {
			s.T.Fatalf("%s: expected invalid-token disconnect, got %v", step, event)
		}
		event.Text = step + ": " + event.Text
	}
	observations.Events = append(observations.Events, event)
}
