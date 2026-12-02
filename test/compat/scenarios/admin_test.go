// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package scenarios

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	h "github.com/xantos008/centrifunahuy-na-go/test/compat/harness"
)

const adminPrefix = "/ops/admin"

// CS-ADMIN-01 exercises the inherited admin HTTP routes at a custom prefix.
func TestCS_ADMIN_01(t *testing.T) {
	h.Profiles(t, "m")
	h.Run(t, "CS-ADMIN-01", func(s *h.Session) {
		requireAdminInit(s, nil, false, false)

		const password = "compat-test-admin-password" //nolint:gosec // loopback fixture in configs/m
		login := s.RequireHTTPStatus(h.APIRequest{
			Path:    adminPrefix + "/auth",
			NoKey:   true,
			Body:    url.Values{"password": {password}}.Encode(),
			Headers: map[string]string{"Content-Type": "application/x-www-form-urlencoded"},
		}, http.StatusOK)
		var credentials struct {
			Token string `json:"token"`
		}
		if err := json.Unmarshal(login, &credentials); err != nil || credentials.Token == "" {
			s.T.Fatal("admin login did not return a non-empty token")
		}
		headers := map[string]string{"Authorization": "token " + credentials.Token}
		requireAdminInit(s, headers, false, true)
		requireAdminPublication(s, headers)

		s.Note("explicit insecure mode")
		insecure := alternateTarget("admin-insecure-ref", "COMPAT_REF_ADMIN_INSECURE_URL", "http://127.0.0.1:18009")
		if s.Target.Name == "sut" {
			insecure = alternateTarget("admin-insecure-sut", "COMPAT_SUT_ADMIN_INSECURE_URL", "http://127.0.0.1:28009")
		}
		if err := h.WaitReady(insecure, h.Deadline); err != nil {
			s.T.Fatal(err)
		}
		s.Target = insecure
		requireAdminInit(s, nil, true, true)
		requireAdminPublication(s, nil)
	})
}

func requireAdminInit(s *h.Session, headers map[string]string, insecure, authenticated bool) {
	s.T.Helper()
	body := s.RequireHTTPStatus(h.APIRequest{
		Method:  http.MethodGet,
		Path:    adminPrefix + "/init",
		NoKey:   true,
		Headers: headers,
	}, http.StatusOK)
	var init struct {
		Edition       string `json:"edition"`
		Insecure      *bool  `json:"insecure"`
		Authenticated *bool  `json:"authenticated"`
	}
	if err := json.Unmarshal(body, &init); err != nil {
		s.T.Fatal(err)
	}
	if init.Edition != "oss" || init.Insecure == nil || *init.Insecure != insecure ||
		init.Authenticated == nil || *init.Authenticated != authenticated {
		s.T.Fatalf("unexpected admin init: %s", body)
	}
}

func requireAdminPublication(s *h.Session, headers map[string]string) {
	s.T.Helper()
	channel := s.Ch("hist:admin")
	ws := connect(s, h.HS256(h.Claims{Sub: "admin-subscriber"}))
	defer ws.Close()
	ws.Send(fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q}}`, channel))
	if reply := readProtocolReply(ws); reply.GetId() != 2 || reply.GetSubscribe() == nil {
		s.T.Fatalf("expected subscription reply: %v", reply)
	}

	const data = `{"from":"admin"}`
	body := s.RequireHTTPStatus(h.APIRequest{
		Path:    adminPrefix + "/api",
		NoKey:   true,
		Headers: headers,
		Body:    fmt.Sprintf(`{"method":"publish","params":{"channel":%q,"data":%s}}`, channel, data),
	}, http.StatusOK)
	var response struct {
		Result position `json:"result"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		s.T.Fatal(err)
	}
	if response.Result.Offset != 1 || response.Result.Epoch == "" {
		s.T.Fatalf("expected a publication at offset 1: %s", body)
	}

	push := readProtocolReply(ws).GetPush()
	pub := push.GetPub()
	if push.GetChannel() != channel || pub.GetOffset() != 1 || string(pub.GetData()) != data {
		s.T.Fatalf("unexpected admin publication: %v", push)
	}
}
