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

// CS-LABEL-05 checks the refresh and sub_refresh callbacks in PRO-11.04.
func TestCS_LABEL_05(t *testing.T) {
	h.Profiles(t, "r", "p")
	if h.Mode() == "record" {
		t.Skip("sut-only scenario")
	}
	s := &h.Session{T: t, Target: h.SUT()}
	const user = "lease-labels"
	ws, client := leaseClient(s, h.Claims{
		Sub: user, Exp: h.ExpIn(5 * time.Second), Info: &h.Info{Name: "initial"},
		Labels: map[string]string{"region": "eu", "role": "reader"},
	})
	channel := s.Ch("lease:renew-labels")
	subscribeLease(s, ws, 2, channel)

	const timeout = 15 * time.Second
	const marker = "labels-lease-refreshed"
	finish := ws.CaptureUntil(marker, timeout+h.Deadline)
	var observations h.Transcript
	body := s.APIUntil(h.APIRequest{Path: "/api/presence", Body: fmt.Sprintf(`{"channel":%q}`, channel)}, timeout, func(body []byte) bool {
		var reply struct {
			Result struct {
				Presence map[string]*protocol.ClientInfo `json:"presence"`
			} `json:"result"`
		}
		if json.Unmarshal(body, &reply) != nil {
			return false
		}
		member := reply.Result.Presence[client]
		if len(reply.Result.Presence) != 1 || member.GetUser() != user || member.GetClient() != client {
			return false
		}
		connInfo, chanInfo := member.GetConnInfo(), member.GetChanInfo()
		if !isLeaseLabelInfo(connInfo, "refresh", client) || !isLeaseLabelInfo(chanInfo, "sub_refresh", client) {
			return false
		}
		observations.Events = []h.Event{
			{Kind: "refresh_callback", Body: connInfo},
			{Kind: "sub_refresh_callback", Body: chanInfo},
		}
		return true
	})
	if len(observations.Events) == 0 {
		t.Fatalf("timed out waiting for both refreshed presence fields on %s: %s", channel, body)
	}
	s.API(h.APIRequest{Path: "/api/publish", Body: fmt.Sprintf(`{"channel":%q,"data":%q}`, channel, marker)})
	finish()
	var publication protocol.Reply
	ws.Last(&publication)
	push := publication.GetPush()
	if push.GetChannel() != channel || string(push.GetPub().GetData()) != fmt.Sprintf("%q", marker) {
		t.Fatalf("expected a publication after renewal: %v", &publication)
	}
	assertCallbackTranscript(t, "CS-LABEL-05", observations)
}

func isLeaseLabelInfo(info []byte, source, client string) bool {
	var callback struct {
		Source string `json:"source"`
		Client string `json:"client"`
	}
	return json.Unmarshal(info, &callback) == nil && callback.Source == source && callback.Client == client
}
