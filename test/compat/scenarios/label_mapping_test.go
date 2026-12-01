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

// CS-LABEL-02 checks global connection JWT label mapping (PRO-11.02).
func TestCS_LABEL_02(t *testing.T) {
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
	const user = "proxy-user"
	open := func(claims h.Claims) (*h.WS, string) {
		t.Helper()
		return connectCallbackClient(s, fmt.Sprintf(`{"token":%q}`, h.HS256(claims)), "")
	}

	ws, client := open(h.Claims{
		Sub: user, Exp: h.ExpIn(time.Minute),
		Labels:     map[string]string{"region": "direct", "role": "reader"},
		Deployment: json.RawMessage(`{"region":"eu","active":false,"count":9007199254740993,"settings":{"priority":1},"features":["beta","ga"]}`),
	})
	observeLabelSubscribe(s, &observations, ws, client, 2, "mapped")

	ch := s.Ch("closed:mapping-sub-token")
	subToken := h.HS256(h.Claims{
		Sub: user, Channel: ch,
		Labels:     map[string]string{"region": "sub-token"},
		Deployment: json.RawMessage(`{"region":"sub-claim"}`),
	})
	ws.Send(fmt.Sprintf(`{"id":3,"subscribe":{"channel":%q,"token":%q}}`, ch, subToken))
	ws.Recv(1)
	var subReply protocol.Reply
	ws.Last(&subReply)
	if subReply.Id != 3 || subReply.Error != nil || subReply.Subscribe == nil {
		t.Fatalf("unexpected token subscription result: %v", &subReply)
	}
	observeLabelSubscribe(s, &observations, ws, client, 4, "after-subscription-token")

	replacement := h.Claims{
		Sub: user, Exp: h.ExpIn(2 * time.Minute),
		Labels:     map[string]string{"region": "new-direct"},
		Deployment: json.RawMessage(`{"region":"apac"}`),
	}
	if h.Profile() == "m" {
		refreshJWTClient(t, ws, 5, h.HS256(replacement))
		observeLabelSubscribe(s, &observations, ws, client, 6, "after-refresh")
	}

	fresh, freshID := open(replacement)
	observeLabelSubscribe(s, &observations, fresh, freshID, 2, "replacement-connection")
	fallback, fallbackID := open(h.Claims{Sub: user, Labels: map[string]string{"region": "direct"}})
	observeLabelSubscribe(s, &observations, fallback, fallbackID, 2, "missing-path-uses-direct")
	unlabeled, unlabeledID := open(h.Claims{Sub: user})
	observeLabelSubscribe(s, &observations, unlabeled, unlabeledID, 2, "no-labels")
	assertCallbackTranscript(t, "CS-LABEL-02", observations)
}
