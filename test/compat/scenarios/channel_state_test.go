// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package scenarios

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"testing"

	h "github.com/xantos008/centrifunahuy-na-go/test/compat/harness"
)

type observedChannelState struct {
	NowMS    int64 `json:"now_ms"`
	Attempts []struct {
		Type   string `json:"type"`
		TimeMS int64  `json:"time_ms"`
		Failed bool   `json:"failed"`
	} `json:"attempts"`
}

// CS-CHANNEL-STATE-01 observes the preview gRPC hook while two Cedrazeka
// nodes share Redis presence for a single channel.
func TestCS_CHANNEL_STATE_01(t *testing.T) {
	h.Profiles(t, "r")
	if h.Mode() == "record" {
		t.Skip("sut-only scenario")
	}
	nodeA := &h.Session{T: t, Target: channelStateTarget("sut-state", "COMPAT_SUT_STATE_URL", "http://127.0.0.1:28004")}
	nodeB := &h.Session{T: t, Target: channelStateTarget("sut-state-b", "COMPAT_SUT_STATE_B_URL", "http://127.0.0.1:28104")}
	for _, s := range []*h.Session{nodeA, nodeB} {
		if err := h.WaitReady(s.Target, h.Deadline); err != nil {
			t.Fatal(err)
		}
	}

	channel := nodeA.Ch("stateprobe:two-nodes")
	first := connect(nodeA, h.HS256(h.Claims{Sub: "state-a"}))
	second := connect(nodeB, h.HS256(h.Claims{Sub: "state-b"}))
	subscribe := func(ws *h.WS, id uint32) {
		t.Helper()
		ws.Send(fmt.Sprintf(`{"id":%d,"subscribe":{"channel":%q}}`, id, channel))
		if reply := readProtocolReply(ws); reply.Id != id || reply.Error != nil || reply.Subscribe == nil {
			t.Fatalf("subscribe failed: %v", reply)
		}
	}
	unsubscribe := func(ws *h.WS, id uint32) {
		t.Helper()
		ws.Send(fmt.Sprintf(`{"id":%d,"unsubscribe":{"channel":%q}}`, id, channel))
		if reply := readProtocolReply(ws); reply.Id != id || reply.Error != nil || reply.Unsubscribe == nil {
			t.Fatalf("unsubscribe failed: %v", reply)
		}
	}

	subscribe(first, 2)
	occupied := observeChannelState(nodeA, channel, 0, 8000)
	if len(occupied.Attempts) != 1 || occupied.Attempts[0].Type != "occupied" ||
		occupied.Attempts[0].TimeMS <= 0 || occupied.Attempts[0].Failed {
		t.Fatalf("expected one successful occupied callback, got %+v", occupied.Attempts)
	}

	subscribe(second, 2)
	requireChannelStatePresence(nodeA, channel, 2)
	requireChannelStatePresence(nodeB, channel, 2)
	unsubscribe(first, 3)
	requireChannelStatePresence(nodeA, channel, 1)

	unsubscribe(second, 3)
	requireChannelStatePresence(nodeA, channel, 0)
	subscribe(first, 4)
	requireChannelStatePresence(nodeB, channel, 1)
	// Wait past the configured two-second vacancy delay, with allowance for
	// the Redis worker sweep. Earlier callbacks wake the observer immediately.
	if quiet := observeChannelState(nodeA, channel, 1, 2600); len(quiet.Attempts) != 1 {
		t.Fatalf("second subscription or canceled vacancy emitted unexpected callbacks: %+v", quiet.Attempts)
	}

	// Compare clocks inside the same Compose network. The fixture takes the
	// timestamp before the final unsubscribe, and Redis timestamps the event.
	finalLeave := observeChannelState(nodeA, channel, 1, 0)
	unsubscribe(first, 5)
	requireChannelStatePresence(nodeB, channel, 0)
	retried := observeChannelState(nodeA, channel, 2, 8000)
	if len(retried.Attempts) != 3 {
		t.Fatalf("expected occupied followed by two vacated delivery attempts, got %+v", retried.Attempts)
	}
	failed, accepted := retried.Attempts[1], retried.Attempts[2]
	if failed.Type != "vacated" || !failed.Failed || accepted.Type != "vacated" || accepted.Failed ||
		failed.TimeMS != accepted.TimeMS || failed.TimeMS < finalLeave.NowMS+2000 {
		t.Fatalf("expected the delayed vacancy to retry the same event after an application error, got %+v", retried.Attempts)
	}
	if quiet := observeChannelState(nodeA, channel, 3, 1000); len(quiet.Attempts) != 3 {
		t.Fatalf("successful retry emitted further callbacks: %+v", quiet.Attempts)
	}
}

func channelStateTarget(name, env, fallback string) h.Target {
	if value := os.Getenv(env); value != "" {
		return h.Target{Name: name, BaseURL: value}
	}
	return h.Target{Name: name, BaseURL: fallback}
}

func observeChannelState(s *h.Session, channel string, after, waitMS int) observedChannelState {
	s.T.Helper()
	endpoint := fmt.Sprintf("http://127.0.0.1:8080/channel-state?channel=%s&after=%d&wait_ms=%d", url.QueryEscape(channel), after, waitMS)
	raw := s.Exec("proxyfixture", "wget", "-qO-", "-T", "10", endpoint)
	var observed observedChannelState
	if err := json.Unmarshal([]byte(raw), &observed); err != nil || observed.NowMS <= 0 {
		s.T.Fatalf("unexpected channel state observation: %q", raw)
	}
	return observed
}

func requireChannelStatePresence(s *h.Session, channel string, clients int) {
	s.T.Helper()
	body := s.API(h.APIRequest{Path: "/api/presence_stats", Body: fmt.Sprintf(`{"channel":%q}`, channel)})
	var reply struct {
		Result *struct {
			NumClients int `json:"num_clients"`
			NumUsers   int `json:"num_users"`
		}
	}
	if err := json.Unmarshal(body, &reply); err != nil || reply.Result == nil ||
		reply.Result.NumClients != clients || reply.Result.NumUsers != clients {
		s.T.Fatalf("expected %d clients and users via %s presence_stats, got %s", clients, s.Target.Name, body)
	}
}
