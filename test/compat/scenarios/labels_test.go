// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package scenarios

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/centrifugal/protocol"
	h "github.com/xantos008/centrifunahuy-na-go/test/compat/harness"
)

// CS-LABEL-01 checks PRO-11.01, PRO-11.03, and the subscribe callback in PRO-11.04.
func TestCS_LABEL_01(t *testing.T) {
	h.Profiles(t, "m", "r")
	if h.Mode() == "record" {
		t.Skip("sut-only scenario")
	}
	s := &h.Session{T: t, Target: h.SUT()}
	var observations h.Transcript
	clients := make(map[string]bool)
	const user = "proxy-user"
	firstLabels := map[string]string{"region": "eu", "role": "reader"}
	secondLabels := map[string]string{"region": "us"}
	proxyTransport := `"http"`
	if h.Profile() == "r" {
		proxyTransport = `"grpc"`
	}
	open := func(request, wantData string) (*h.WS, string) {
		t.Helper()
		ws, client := connectLabelClient(s, request, wantData)
		if clients[client] {
			t.Fatalf("same-user connections must have distinct client IDs, got %q twice", client)
		}
		clients[client] = true
		return ws, client
	}
	openJWT := func(labels map[string]string) (*h.WS, string) {
		t.Helper()
		token := h.HS256(h.Claims{Sub: user, Exp: h.ExpIn(time.Minute), Labels: labels})
		return open(fmt.Sprintf(`{"token":%q,"name":"proxy-labels","data":"labeled"}`, token), "")
	}
	first, firstID := openJWT(firstLabels)
	second, secondID := openJWT(secondLabels)
	proxied, proxiedID := open(`{"name":"proxy-labels","data":"labeled"}`, proxyTransport)
	proxiedUnlabeled, proxiedUnlabeledID := open(`{"name":"proxy-labels","data":"unlabeled"}`, proxyTransport)
	observeLabelSubscribe(s, &observations, first, firstID, 2, "first")
	observeLabelSubscribe(s, &observations, second, secondID, 2, "second")

	// The r profile enables backend refresh. The m profile lets the client
	// send a replacement connection JWT with different labels.
	if h.Profile() == "m" {
		token := h.HS256(h.Claims{
			Sub: user, Exp: h.ExpIn(2 * time.Minute),
			Labels: map[string]string{"region": "apac", "new": "ignored"},
		})
		refreshLabelClient(t, first, 3, token)
		observeLabelSubscribe(s, &observations, first, firstID, 4, "refreshed")
		observeLabelSubscribe(s, &observations, second, secondID, 3, "other-after-refresh")
	}

	unlabeled, unlabeledID := openJWT(nil)
	observeLabelSubscribe(s, &observations, unlabeled, unlabeledID, 2, "unlabeled")
	observeLabelSubscribe(s, &observations, proxied, proxiedID, 2, "proxied")
	observeLabelSubscribe(s, &observations, proxiedUnlabeled, proxiedUnlabeledID, 2, "proxied-unlabeled")

	assertLabelTranscript(t, "CS-LABEL-01", observations)
}

func connectLabelClient(s *h.Session, request, wantData string) (*h.WS, string) {
	s.T.Helper()
	ws := s.Dial()
	ws.Send(fmt.Sprintf(`{"id":1,"connect":%s}`, request))
	ws.Recv(1)
	var reply protocol.Reply
	ws.Last(&reply)
	result := reply.GetConnect()
	client := result.GetClient()
	if reply.Id != 1 || reply.Error != nil || client == "" || string(result.GetData()) != wantData {
		s.T.Fatalf("unexpected connect result: %v", &reply)
	}
	return ws, client
}

func refreshLabelClient(t *testing.T, ws *h.WS, id uint32, token string) {
	t.Helper()
	ws.Send(fmt.Sprintf(`{"id":%d,"refresh":{"token":%q}}`, id, token))
	ws.Recv(1)
	var reply protocol.Reply
	ws.Last(&reply)
	if reply.Id != id || reply.Error != nil || !reply.GetRefresh().GetExpires() || reply.GetRefresh().GetTtl() <= 60 {
		t.Fatalf("unexpected refresh result: %v", &reply)
	}
}

func observeLabelSubscribe(s *h.Session, observations *h.Transcript, ws *h.WS, client string, id uint32, step string) {
	s.T.Helper()
	ch := s.Ch("proxied:allowed-labels-" + step)
	ws.Send(fmt.Sprintf(`{"id":%d,"subscribe":{"channel":%q}}`, id, ch))
	ws.Recv(1)
	var reply protocol.Reply
	ws.Last(&reply)
	if reply.Id != id || reply.Error != nil || reply.Subscribe == nil {
		s.T.Fatalf("%s: unexpected subscribe result: %v", step, &reply)
	}
	recordLabelCallback(s.T, observations, "subscribe_callback", step, client, reply.GetSubscribe().GetData())
}

func recordLabelCallback(t *testing.T, observations *h.Transcript, kind, step, client string, data []byte) {
	t.Helper()
	var callback struct {
		Client string `json:"client"`
	}
	if err := json.Unmarshal(data, &callback); err != nil {
		t.Fatalf("%s: invalid callback data %s: %v", step, data, err)
	}
	if callback.Client != client {
		t.Fatalf("%s: callback saw client %q, want %q", step, callback.Client, client)
	}
	observations.Events = append(observations.Events, h.Event{Kind: kind, Text: step, Body: data})
}

func assertLabelTranscript(t *testing.T, scenario string, observations h.Transcript) {
	t.Helper()
	expectedJSON, err := os.ReadFile("../testdata/expected/" + scenario + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var expected struct {
		Profiles map[string]h.Transcript `json:"profiles"`
	}
	if err := json.Unmarshal(expectedJSON, &expected); err != nil {
		t.Fatal(err)
	}
	want, ok := expected.Profiles[h.Profile()]
	if !ok {
		t.Fatalf("no expected callback transcript for profile %q", h.Profile())
	}
	got, err := h.Normalize(observations)
	if err != nil {
		t.Fatal(err)
	}
	if diff := h.Diff("expected", want, "sut", got); diff != "" {
		t.Fatalf("callback transcript differs:\n%s", diff)
	}
}
