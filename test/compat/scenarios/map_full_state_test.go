// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package scenarios

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/centrifugal/fdelta"
	"github.com/centrifugal/protocol"
	h "github.com/xantos008/centrifunahuy-na-go/test/compat/harness"
)

// CS-MAP-FULL-STATE-01 asserts the PRO-26.02 snapshot and live Fossil wire
// contract. The OSS reference has no derived map stream.
func TestCS_MAP_FULL_STATE_01(t *testing.T) {
	h.Profiles(t, "m")
	if h.Mode() == "record" {
		t.Skip("sut-only scenario")
	}
	s := &h.Session{T: t, Target: bandwidthTarget()}
	channel := s.Ch("positions:full-state")
	derived := "frames:" + channel
	defer func() {
		response := s.API(h.APIRequest{Path: "/api/map_clear", Body: fmt.Sprintf(`{"channel":%q}`, channel)})
		if string(response) != `{"result":{}}` {
			t.Errorf("map_clear returned %s", response)
		}
	}()
	const key = "café\"\n"
	keyJSON, err := json.Marshal(key)
	if err != nil {
		t.Fatal(err)
	}
	value := func(step int) string {
		return fmt.Sprintf(`{"coordinates":%q,"step":%d}`, strings.Repeat("метео&", 80), step)
	}
	mapWrite := func(method, name, data string, offset uint64) {
		t.Helper()
		extra := ""
		if data != "" {
			extra = `,"data":` + data
		}
		body := s.API(h.APIRequest{
			Path: "/api/" + method,
			Body: fmt.Sprintf(`{"channel":%q,"key":%q%s}`, channel, name, extra),
		})
		var reply struct {
			Result position
		}
		if err := json.Unmarshal(body, &reply); err != nil || reply.Result.Epoch == "" || reply.Result.Offset != offset {
			t.Fatalf("%s at offset %d: %s", method, offset, body)
		}
	}
	full := func(step int) []byte {
		return fmt.Appendf(nil, `[[%s,%s],["z",true]]`, keyJSON, value(step))
	}
	checkPublication := func(pub *protocol.Publication, previous, want []byte, delta bool) {
		t.Helper()
		if pub == nil || pub.Delta != delta || pub.Offset != 0 || pub.Key != "" || pub.Removed {
			t.Fatalf("unexpected full-state publication: %v", pub)
		}
		var jsonData string
		if err := json.Unmarshal(pub.Data, &jsonData); err != nil {
			t.Fatalf("Fossil over JSON must carry a string: %v", err)
		}
		data := []byte(jsonData)
		if delta {
			if len(data) >= len(want) {
				t.Fatalf("Fossil patch has %d bytes for %d-byte snapshot", len(data), len(want))
			}
			var err error
			data, err = fdelta.Apply(previous, data)
			if err != nil {
				t.Fatalf("applying Fossil patch: %v", err)
			}
		}
		if string(data) != string(want) {
			t.Fatalf("full-state frame = %q, want %q", data, want)
		}
	}
	subscribe := func(ws *h.WS, want []byte) {
		t.Helper()
		ws.Send(fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q,"delta":"fossil","recover":true,"epoch":"old","offset":999}}`, derived))
		reply := readProtocolReply(ws)
		res := reply.GetSubscribe()
		if reply.Id != 2 || reply.Error != nil || res == nil || !res.Delta || res.Positioned || res.Recoverable ||
			res.WasRecovering || res.Recovered || res.Offset != 0 || res.Epoch != "" || len(res.State) != 0 || len(res.Publications) != 1 {
			t.Fatalf("expected immediate unpositioned snapshot, got %v", reply)
		}
		checkPublication(res.Publications[0], nil, want, false)
	}
	next := func(ws *h.WS, previous, want []byte, delta bool) {
		t.Helper()
		reply := readProtocolReply(ws)
		push := reply.GetPush()
		if reply.Id != 0 || reply.Error != nil || push.GetChannel() != derived {
			t.Fatalf("expected publication push on %q, got %v", derived, reply)
		}
		checkPublication(push.GetPub(), previous, want, delta)
	}

	mapWrite("map_publish", "z", "true", 1)
	mapWrite("map_publish", key, value(1), 2)
	token := h.HS256(h.Claims{Sub: "full-state-reader"})
	ws := connect(s, token)
	subscribe(ws, full(1))

	mapWrite("map_publish", key, value(2), 3)
	next(ws, full(1), full(2), true)
	mapWrite("map_remove", key, "", 4)
	next(ws, nil, []byte(`[["z",true]]`), false)
	ws.Close()
	reconnected := connect(s, token)
	subscribe(reconnected, []byte(`[["z",true]]`))
	reconnected.Close()
}
