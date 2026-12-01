// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package scenarios

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/centrifugal/protocol"
	h "github.com/xantos008/centrifunahuy-na-go/test/compat/harness"
)

const (
	tagsFilterReader = "tags-reader"
	serverTagsFilter = `{"key":"team","cmp":"eq","val":"engineering"}`
)

// CS-SERVER-TAGS-FILTER-01 checks stream subscriptions with a signed
// server-owned filter. These assertions run only on Cedrazeka because the
// pinned OSS reference does not implement PRO-25.01.
func TestCS_SERVER_TAGS_FILTER_01(t *testing.T) {
	target := serverTagsFilterTarget(t)
	connectionToken := h.HS256(h.Claims{Sub: tagsFilterReader})

	t.Run("live intersection", func(t *testing.T) {
		s := &h.Session{T: t, Target: target}
		channel := s.Ch("tags:server-filter")
		ws := connect(s, connectionToken)
		subscribeWithServerTagsFilter(s, ws, channel, `,"tf":{"key":"role","cmp":"eq","val":"admin"}`)

		publishTaggedStream(s, channel, "sales", "admin", 1)
		publishTaggedStream(s, channel, "engineering", "reader", 2)
		publishTaggedStream(s, channel, "engineering", "admin", 3)
		publication := readTaggedPush(s, ws, channel)
		if string(publication.Data) != `{"n":3}` {
			t.Fatalf("expected the first push to match both filters, got %v", publication)
		}
	})

	t.Run("history and recovery", func(t *testing.T) {
		s := &h.Session{T: t, Target: target}
		channel := s.Ch("hist:server-filter")
		publishTaggedStream(s, channel, "engineering", "admin", 1)

		unfiltered := connect(s, connectionToken)
		unfiltered.Send(fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q}}`, channel))
		if reply := readProtocolReply(unfiltered); reply.Id != 2 || reply.Error != nil || reply.Subscribe == nil {
			t.Fatalf("unfiltered subscription failed: %v", reply)
		}
		history := fmt.Sprintf(`{"id":3,"history":{"channel":%q,"limit":10}}`, channel)
		unfiltered.Send(history)
		control := readProtocolReply(unfiltered)
		if publications := control.GetHistory().GetPublications(); control.Id != 3 || control.Error != nil ||
			len(publications) != 1 || string(publications[0].Data) != `{"n":1}` {
			t.Fatalf("unfiltered subscriber should be able to read history: %v", control)
		}
		unfiltered.Close()

		ws := connect(s, connectionToken)
		initial := subscribeWithServerTagsFilter(s, ws, channel, `,"recoverable":true`)
		if !initial.Recoverable || initial.Offset != 1 || initial.Epoch == "" {
			t.Fatalf("expected initial stream position at offset 1, got %v", initial)
		}
		ws.Send(history)
		denial := readProtocolReply(ws)
		if denial.Id != 3 || denial.GetError().GetCode() != 103 || denial.History != nil {
			t.Fatalf("expected a permission error without any history, got %v", denial)
		}
		ws.Close()

		publishTaggedStream(s, channel, "sales", "admin", 2)
		publishTaggedStream(s, channel, "engineering", "admin", 3)
		publishTaggedStream(s, channel, "sales", "admin", 4)
		ws = connect(s, connectionToken)
		recovered := subscribeWithServerTagsFilter(s, ws, channel, fmt.Sprintf(
			`,"recoverable":true,"recover":true,"offset":%d,"epoch":%q`, initial.Offset, initial.Epoch))
		if !recovered.WasRecovering || !recovered.Recovered || recovered.Epoch != initial.Epoch ||
			recovered.Offset != initial.Offset || len(recovered.Publications) != 1 {
			t.Fatalf("expected successful recovery from offset 1 with one matching publication, got %v", recovered)
		}
		if publication := recovered.Publications[0]; publication.Offset != 3 || string(publication.Data) != `{"n":3}` {
			t.Fatalf("expected matching recovered publication at offset 3, got %v", publication)
		}

		publishTaggedStream(s, channel, "sales", "admin", 5)
		publishTaggedStream(s, channel, "engineering", "admin", 6)
		if publication := readTaggedPush(s, ws, channel); publication.Offset != 6 || string(publication.Data) != `{"n":6}` {
			t.Fatalf("expected matching live publication at offset 6, got %v", publication)
		}
	})

	t.Run("cache recovery", func(t *testing.T) {
		s := &h.Session{T: t, Target: target}
		channel := s.Ch("cache:server-filter")
		publishTaggedStream(s, channel, "sales", "admin", 1)
		ws := connect(s, connectionToken)
		sub := subscribeWithServerTagsFilter(s, ws, channel, `,"recoverable":true,"recover":true`)
		if !sub.WasRecovering || sub.Recovered || sub.Offset != 1 || len(sub.Publications) != 0 {
			t.Fatalf("expected no cached publication with disallowed tags, got %v", sub)
		}
		ws.Close()

		publishTaggedStream(s, channel, "engineering", "admin", 2)
		ws = connect(s, connectionToken)
		sub = subscribeWithServerTagsFilter(s, ws, channel, `,"recoverable":true,"recover":true`)
		if !sub.WasRecovering || !sub.Recovered || sub.Offset != 0 ||
			len(sub.Publications) != 1 || sub.Publications[0].Offset != 2 ||
			string(sub.Publications[0].Data) != `{"n":2}` {
			t.Fatalf("expected the matching cached publication at offset 2, got %v", sub)
		}
	})

	t.Run("delta negotiation", func(t *testing.T) {
		s := &h.Session{T: t, Target: target}
		channel := s.Ch("delta:server-filter")
		unfiltered := connect(s, connectionToken)
		unfiltered.Send(fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q,"delta":"fossil"}}`, channel))
		control := readProtocolReply(unfiltered)
		if control.Id != 2 || control.Error != nil || !control.GetSubscribe().GetDelta() {
			t.Fatalf("expected delta negotiation without the server filter, got %v", control)
		}

		filtered := connect(s, connectionToken)
		if sub := subscribeWithServerTagsFilter(s, filtered, channel, `,"delta":"fossil"`); sub.Delta {
			t.Fatalf("server tags filter allowed delta negotiation: %v", sub)
		}
	})
}

// CS-SERVER-TAGS-FILTER-02 checks map state, catch-up, live events, and the
// original entry's tags on live removals.
func TestCS_SERVER_TAGS_FILTER_02(t *testing.T) {
	s := &h.Session{T: t, Target: serverTagsFilterTarget(t)}
	channel := s.Ch("board:server-filter")
	token := h.HS256(h.Claims{Sub: tagsFilterReader})
	defer func() {
		if body := s.API(h.APIRequest{Path: "/api/map_clear", Body: fmt.Sprintf(`{"channel":%q}`, channel)}); string(body) != `{"result":{}}` {
			t.Errorf("map_clear returned %s", body)
		}
	}()

	write := func(key, team string, offset uint64) {
		t.Helper()
		if team == "" {
			requireTaggedPublish(t, s.API(h.APIRequest{
				Path: "/api/map_remove", Body: fmt.Sprintf(`{"channel":%q,"key":%q}`, channel, key),
			}), offset)
			return
		}
		requireTaggedPublish(t, s.API(h.APIRequest{
			Path: "/api/map_publish", Body: fmt.Sprintf(`{"channel":%q,"key":%q,"data":{"n":%d},"tags":{"team":%q}}`, channel, key, offset, team),
		}), offset)
	}

	write("hidden", "sales", 1)
	write("visible", "engineering", 2)
	ws := connect(s, token)
	state := subscribeWithServerTagsFilter(s, ws, channel, `,"type":1,"phase":2`)
	if state.Type != 1 || state.Phase != 0 || !state.Recoverable || state.Epoch == "" || state.Offset != 2 ||
		len(state.State) != 1 || len(state.Publications) != 0 {
		t.Fatalf("expected completed map state at offset 2 with one matching entry, got %v", state)
	}
	checkTaggedMapPublication(t, state.State[0], 2, false)

	write("hidden", "", 3)
	write("visible", "", 4)
	checkTaggedMapPublication(t, readTaggedPush(s, ws, channel), 4, true)
	ws.Close()

	write("hidden", "sales", 5)
	write("visible", "engineering", 6)
	ws = connect(s, token)
	recovered := subscribeWithServerTagsFilter(s, ws, channel, fmt.Sprintf(
		`,"type":1,"phase":1,"recover":true,"offset":4,"epoch":%q`, state.Epoch))
	if recovered.Type != 1 || recovered.Phase != 0 || !recovered.WasRecovering || !recovered.Recovered ||
		recovered.Offset != 6 || recovered.Epoch != state.Epoch || len(recovered.Publications) != 1 || len(recovered.State) != 0 {
		t.Fatalf("expected completed map catch-up at offset 6 with one matching entry, got %v", recovered)
	}
	checkTaggedMapPublication(t, recovered.Publications[0], 6, false)

	write("hidden", "sales", 7)
	write("visible", "engineering", 8)
	checkTaggedMapPublication(t, readTaggedPush(s, ws, channel), 8, false)
	ws.Close()
}

func serverTagsFilterTarget(t *testing.T) h.Target {
	t.Helper()
	h.Profiles(t, "m")
	if h.Mode() == "record" {
		t.Skip("sut-only scenario")
	}
	return h.SUT()
}

func subscribeWithServerTagsFilter(s *h.Session, ws *h.WS, channel, options string) *protocol.SubscribeResult {
	s.T.Helper()
	token := h.HS256(h.Claims{
		Sub: tagsFilterReader, Channel: channel, ServerTagsFilter: json.RawMessage(serverTagsFilter),
	})
	ws.Send(fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q,"token":%q%s}}`, channel, token, options))
	reply := readProtocolReply(ws)
	if reply.Id != 2 || reply.Error != nil || reply.Subscribe == nil {
		s.T.Fatalf("expected successful signed subscription to %s, got %v", channel, reply)
	}
	return reply.Subscribe
}

func readTaggedPush(s *h.Session, ws *h.WS, channel string) *protocol.Publication {
	s.T.Helper()
	reply := readProtocolReply(ws)
	push := reply.GetPush()
	if reply.Id != 0 || reply.Error != nil || push.GetChannel() != channel || push.GetPub() == nil {
		s.T.Fatalf("expected a publication push on %s, got %v", channel, reply)
	}
	return push.Pub
}

func publishTaggedStream(s *h.Session, channel, team, role string, n uint64) {
	s.T.Helper()
	body := s.API(h.APIRequest{
		Path: "/api/publish",
		Body: fmt.Sprintf(`{"channel":%q,"data":{"n":%d},"tags":{"team":%q,"role":%q}}`, channel, n, team, role),
	})
	var reply struct {
		Result *position
	}
	if err := json.Unmarshal(body, &reply); err != nil || reply.Result == nil {
		s.T.Fatalf("publish %d returned %s", n, body)
	}
}

func requireTaggedPublish(t *testing.T, body []byte, offset uint64) {
	t.Helper()
	var reply struct{ Result position }
	if err := json.Unmarshal(body, &reply); err != nil || reply.Result.Offset != offset || reply.Result.Epoch == "" {
		t.Fatalf("expected map write at offset %d, got %s", offset, body)
	}
}

func checkTaggedMapPublication(t *testing.T, publication *protocol.Publication, offset uint64, removed bool) {
	t.Helper()
	if publication.GetKey() != "visible" || publication.Offset != offset || publication.Removed != removed {
		t.Fatalf("expected visible key at offset %d (removed=%t), got %v", offset, removed, publication)
	}
	if !removed && string(publication.Data) != fmt.Sprintf(`{"n":%d}`, offset) {
		t.Fatalf("expected matching payload at offset %d, got %s", offset, publication.Data)
	}
}
