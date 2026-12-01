// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/centrifugal/protocol"
	"github.com/cristalhq/jwt/v5"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/websocket"
)

// TestAppJWKSProviders exercises the configuration loader, both verifier entry
// points and the mapped identity received by an application subscribe callback.
func TestAppJWKSProviders(t *testing.T) {
	provider := func(issuer string) (string, *jwt.Builder) {
		t.Helper()
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		keys := fmt.Sprintf(`{"keys":[{"use":"sig","kty":"OKP","crv":"Ed25519","alg":"EdDSA","kid":"shared","x":%q}]}`, base64.RawURLEncoding.EncodeToString(pub))
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(keys))
		}))
		t.Cleanup(server.Close)
		cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
		options := fmt.Sprintf(`"name":%q,"enabled":true,"issuer":%q,"audience":"client","endpoint":%q,"tls":{"enabled":true,"server_ca_pem":%q}`, issuer, issuer, server.URL, cert)
		signer, err := jwt.NewSignerEdDSA(priv)
		require.NoError(t, err)
		return options, jwt.NewBuilder(signer, jwt.WithKeyID("shared"))
	}
	connOpts, connSigner := provider("connection")
	subOpts, subSigner := provider("subscription")
	observed := make(chan *proxyproto.SubscribeRequest, 1)
	callback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req proxyproto.SubscribeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		observed <- &req
		_, _ = w.Write([]byte(`{"result":{}}`))
	}))
	t.Cleanup(callback.Close)
	cfg := fmt.Sprintf(`{
	  "client": {
	    "token": {"jwks":{"enabled":true,"providers":[{%s,
	      "labels_from_claim":[{"key":"tier","value":"account.tier"}],
	      "meta_from_claim":[{"key":"quota","value":"account.quota"}]
	    }]}},
	    "subscription_token":{"enabled":true,"jwks":{"enabled":true,"providers":[{%s}]}}
	  },
	  "channel":{"proxy":{"subscribe":{"endpoint":%q,"include_connection_meta":true}},
	      "namespaces":[{"name":"observe","subscribe_proxy_enabled":true}]},
	  "usage_stats":{"disabled":true}
	}`, connOpts, subOpts, callback.URL)
	a, err := newTestApp(t, cfg)
	require.NoError(t, err)
	require.NoError(t, a.Start())
	var dialer websocket.Dialer
	ws, _, _, err := dialer.Dial("ws://"+httpAddr(t, a)+"/connection/websocket", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	request := func(command string) *protocol.Reply {
		t.Helper()
		require.NoError(t, ws.SetReadDeadline(time.Now().Add(5*time.Second)))
		require.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(command)))
		_, data, err := ws.ReadMessage()
		require.NoError(t, err)
		var reply protocol.Reply
		require.NoError(t, json.Unmarshal(data, &reply))
		require.Nil(t, reply.Error)
		return &reply
	}
	connect, err := connSigner.Build(`{"iss":"connection","aud":"client","sub":"user","account":{"tier":"pro","quota":10}}`)
	require.NoError(t, err)
	clientID := request(fmt.Sprintf(`{"id":1,"connect":{"token":%q}}`, connect.String())).GetConnect().GetClient()
	require.NotEmpty(t, clientID)
	sub, err := subSigner.Build(`{"iss":"subscription","aud":"client","sub":"user","channel":"signed"}`)
	require.NoError(t, err)
	require.NotNil(t, request(fmt.Sprintf(`{"id":2,"subscribe":{"channel":"signed","token":%q}}`, sub.String())).Subscribe)
	require.NotNil(t, request(`{"id":3,"subscribe":{"channel":"observe:identity"}}`).Subscribe)
	select {
	case req := <-observed:
		require.Equal(t, clientID, req.Client)
		require.Equal(t, "user", req.User)
		require.Equal(t, map[string]string{"tier": "pro"}, req.Labels)
		require.JSONEq(t, `{"quota":10}`, string(req.Meta))
	default:
		t.Fatal("subscribe proxy did not receive the verified identity")
	}
}
