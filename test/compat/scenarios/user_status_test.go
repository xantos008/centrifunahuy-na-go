// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package scenarios

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	api "github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	h "github.com/xantos008/centrifunahuy-na-go/test/compat/harness"
)

type observedUserStatus struct {
	User   string `json:"user"`
	Active *int64 `json:"active"`
	Online *int64 `json:"online"`
	State  string `json:"state"`
}

// CS-USER-STATUS-01 checks PRO-13.01–03 against the public contract in
// docs/pro/user_status.md at docs commit 69da71466274f741bfe924bbf4a62a9124ec5776.
func TestCS_USER_STATUS_01(t *testing.T) {
	a, b := connectionTargetSessions(t)
	user := a.Ch("status-rpc")
	disabledUser := a.Ch("status-disabled")
	updated := a.Ch("status-updated")
	deleted := a.Ch("status-deleted")
	missing := a.Ch("status-unknown")

	open := func(s *h.Session, user string) *h.WS {
		t.Helper()
		if user == "" {
			ws, _ := connectCallbackClient(s, `{}`, "")
			return ws
		}
		ws, _ := connectCallbackClient(s, fmt.Sprintf(`{"token":%q}`, h.HS256(h.Claims{Sub: user})), "")
		return ws
	}
	ws := open(b, user)
	anonymous := open(b, "")
	disabled := open(a, disabledUser)

	requireStatusRPC(t, ws, 2, "", 107)
	requireStatusRPC(t, anonymous, 2, `,"data":{}`, 0)
	requireStatusRPC(t, disabled, 2, `,"data":{}`, 108)
	onlineOnly := waitForUserStatus(t, a, user, func(s observedUserStatus) bool { return s.Online != nil })
	if onlineOnly.Active != nil || *onlineOnly.Online <= 0 {
		t.Fatalf("connecting and rejecting an empty RPC should set online only: %+v", onlineOnly)
	}
	if status := readUserStatuses(t, b, disabledUser)[0]; status.Active != nil {
		t.Fatalf("disabled client RPC recorded activity: %+v", status)
	}

	requireStatusRPC(t, ws, 3, `,"data":{}`, 0)
	status := readUserStatuses(t, a, user)[0]
	if status.Active == nil || *status.Active < *onlineOnly.Online || status.Online == nil || *status.Online < *status.Active {
		t.Fatalf("client RPC activity was not visible on the other node: %+v", status)
	}
	active, online := *status.Active, *status.Online
	status = waitForUserStatus(t, a, user, func(s observedUserStatus) bool {
		return s.Online != nil && *s.Online > online
	})
	if status.Active == nil || *status.Active != active {
		t.Fatalf("online renewal changed the active timestamp: %+v", status)
	}

	// Remain connected for the entire configured four-second expiry interval
	// to observe the online lease extend beyond its original lifetime.
	status = waitForUserStatus(t, a, user, func(s observedUserStatus) bool {
		return s.Online != nil && *s.Online >= online+4
	})
	if status.Active == nil || *status.Active != active {
		t.Fatalf("online renewal did not retain the last active timestamp beyond the original expiry: %+v", status)
	}
	ws.Close()
	waitForUserStatus(t, a, user, func(s observedUserStatus) bool {
		return s.Active == nil && s.Online == nil
	})

	requireEmptyConnectionResult(t, a, "update_user_status", usersBody(updated, deleted))
	batch := readUserStatuses(t, b, deleted, missing, updated)
	if batch[0].Active == nil || batch[0].Online == nil || *batch[0].Active != *batch[0].Online ||
		batch[2].Active == nil || batch[2].Online == nil || *batch[2].Active != *batch[2].Online ||
		batch[1].Active != nil || batch[1].Online != nil {
		t.Fatalf("bulk update did not set active and online for exactly the requested users: %+v", batch)
	}
	requireEmptyConnectionResult(t, b, "delete_user_status", usersBody(deleted))
	batch = readUserStatuses(t, a, deleted, updated)
	if batch[0].Active != nil || batch[0].Online != nil || batch[1].Active == nil || batch[1].Online == nil {
		t.Fatalf("deleting one status did not preserve the unrelated status: %+v", batch)
	}
	waitForUserStatus(t, b, updated, func(s observedUserStatus) bool {
		return s.Active == nil && s.Online == nil
	})
}

// CS-USER-STATUS-02 checks the optional state in the public UserStatus API
// schema and its persistence across nodes and updates.
func TestCS_USER_STATUS_02(t *testing.T) {
	a, b := connectionTargetSessions(t)
	grpcCall := connectionTargetGRPC(t)
	user := a.Ch("status-with-state")
	const state = "busy"
	users := []string{user}
	var update api.UpdateUserStatusResponse
	grpcCall("UpdateUserStatus", &api.UpdateUserStatusRequest{Users: users, State: state}, &update)
	if update.GetError() != nil || update.GetResult() == nil {
		t.Fatalf("gRPC status update failed: %v", &update)
	}
	if got := readUserStatuses(t, b, user)[0]; got.State != state {
		t.Fatalf("status state was not visible on the other node: %+v", got)
	}
	legacy := b.API(h.APIRequest{
		Path: "/api",
		Body: fmt.Sprintf(`{"id":7,"method":"update_user_status","params":%s}`, usersBody(user)),
	})
	var legacyReply struct {
		connectionAPIReply
		ID uint32 `json:"id"`
	}
	if err := json.Unmarshal(legacy, &legacyReply); err != nil || legacyReply.ID != 7 ||
		legacyReply.Error != nil || string(legacyReply.Result) != "{}" {
		t.Fatalf("legacy status update failed: %s (%v)", legacy, err)
	}
	var listing api.GetUserStatusResponse
	grpcCall("GetUserStatus", &api.GetUserStatusRequest{Users: users}, &listing)
	statuses := listing.GetResult().GetStatuses()
	if listing.GetError() != nil || len(statuses) != 1 || statuses[0].GetUser() != user ||
		statuses[0].GetState() != state || statuses[0].GetActive() <= 0 || statuses[0].GetOnline() <= 0 {
		t.Fatalf("activity update did not retain the stored state: %v", &listing)
	}
	var deleted api.DeleteUserStatusResponse
	grpcCall("DeleteUserStatus", &api.DeleteUserStatusRequest{Users: users}, &deleted)
	if deleted.GetError() != nil || deleted.GetResult() == nil {
		t.Fatalf("gRPC deleting user status failed: %v", &deleted)
	}
	if got := readUserStatuses(t, b, user)[0]; got.State != "" || got.Active != nil || got.Online != nil {
		t.Fatalf("deleting status did not remove the stored state: %+v", got)
	}
}

func requireStatusRPC(t *testing.T, ws *h.WS, id uint32, data string, code uint32) {
	t.Helper()
	ws.Send(fmt.Sprintf(`{"id":%d,"rpc":{"method":"update_user_status"%s}}`, id, data))
	reply := readProtocolReply(ws)
	if reply.GetId() != id || (code == 0 && (reply.GetRpc() == nil || reply.GetError() != nil)) ||
		(code != 0 && (reply.GetError().GetCode() != code || reply.GetRpc() != nil)) {
		t.Fatalf("unexpected user status RPC reply for %d, expected error code %d: %v", id, code, reply)
	}
}

func usersBody(users ...string) string {
	data, _ := json.Marshal(users)
	return fmt.Sprintf(`{"users":%s}`, data)
}

func parseUserStatuses(reply connectionAPIReply) []observedUserStatus {
	var result struct {
		Statuses []observedUserStatus `json:"statuses"`
	}
	if reply.Error != nil || json.Unmarshal(reply.Result, &result) != nil {
		return nil
	}
	return result.Statuses
}

func readUserStatuses(t *testing.T, s *h.Session, users ...string) []observedUserStatus {
	t.Helper()
	reply := callConnectionAPI(t, s, "get_user_status", usersBody(users...))
	statuses := parseUserStatuses(reply)
	if len(statuses) != len(users) {
		t.Fatalf("status API for %v expected %d statuses, got %s", users, len(users), reply.Result)
	}
	for i, user := range users {
		got := statuses[i]
		if got.User != user || got.Active != nil && *got.Active <= 0 || got.Online != nil && *got.Online <= 0 {
			t.Fatalf("status %d for %q has wrong user or invalid timestamp: %s", i, user, reply.Result)
		}
	}
	return statuses
}

func waitForUserStatus(t *testing.T, s *h.Session, user string, ready func(observedUserStatus) bool) observedUserStatus {
	t.Helper()
	check := func(body []byte) (observedUserStatus, bool) {
		var reply connectionAPIReply
		if json.Unmarshal(body, &reply) != nil {
			return observedUserStatus{}, false
		}
		statuses := parseUserStatuses(reply)
		if len(statuses) != 1 || statuses[0].User != user {
			return observedUserStatus{}, false
		}
		return statuses[0], ready(statuses[0])
	}
	request := h.APIRequest{Path: "/api/get_user_status", Body: usersBody(user)}
	body := s.APIUntil(request, 8*time.Second, func(body []byte) bool {
		_, ok := check(body)
		return ok
	})
	got, ok := check(body)
	if !ok {
		t.Fatalf("%s user status for %s did not reach expected state: %s", s.Target.Name, user, body)
	}
	return got
}
