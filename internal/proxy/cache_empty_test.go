// Modified by the Cedrazeka authors, 2026. See NOTICE.

package proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/tools"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestCacheEmptyProxyHTTP(t *testing.T) {
	for _, tt := range []struct {
		name      string
		status    int
		body      string
		populated bool
		wantError string
		fast      bool
	}{
		{name: "empty_result", status: http.StatusOK, body: `{"result":{}}`},
		{name: "fast", status: http.StatusOK, body: `{"result":{"populated":true}}`, populated: true, fast: true},
		{name: "populated", status: http.StatusOK, body: `{"result":{"populated":true}}`, populated: true},
		{name: "backend_error", status: http.StatusBadGateway, wantError: "unexpected HTTP status code: 502"},
		{name: "invalid_response", status: http.StatusOK, body: `{"result":`, wantError: "unexpected end of JSON input"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
				assert.Equal(t, "configured", r.Header.Get("X-Static"))
				assert.Empty(t, r.Header.Get("X-Client"))
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.JSONEq(t, `{"channel":"cache:item"}`, string(body))
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer server.Close()
			p, err := GetCacheEmptyProxy("default", Config{
				Endpoint: server.URL,
				Timeout:  configtypes.Duration(time.Second),
				ProxyCommon: configtypes.ProxyCommon{
					GrpcMetadata: []string{"x-client"},
					HTTP:         configtypes.ProxyCommonHTTP{UseFastClient: tt.fast, StaticHeaders: map[string]string{"X-Static": "configured"}},
				},
			})
			require.NoError(t, err)
			requireProxyClientMode(t, p.(*HTTPCacheEmptyProxy).httpCaller, tt.fast)
			defer func() { assert.NoError(t, p.(io.Closer).Close()) }()
			require.Equal(t, "http", p.Protocol())

			ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-client", "private"))
			response, err := p.ProxyCacheEmpty(ctx, &proxyproto.NotifyCacheEmptyRequest{Channel: "cache:item"})
			if tt.wantError != "" {
				require.ErrorContains(t, err, tt.wantError)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, response.GetResult())
			require.Equal(t, tt.populated, response.GetResult().GetPopulated())
		})
	}
}

func TestCacheEmptyProxyHTTPTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		// Drain the request so the server observes the client's cancellation.
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			t.Error("cache-empty request outlived its deadline")
		}
	}))
	defer server.Close()
	p, err := NewHTTPCacheEmptyProxy(Config{
		Endpoint: server.URL,
		Timeout:  configtypes.Duration(100 * time.Millisecond),
	})
	require.NoError(t, err)
	defer func() { assert.NoError(t, p.Close()) }()
	_, err = p.ProxyCacheEmpty(t.Context(), &proxyproto.NotifyCacheEmptyRequest{Channel: "cache:item"})
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

type cacheEmptyGRPCServer struct {
	proxyproto.UnimplementedCentrifugoProxyServer
	onCall func(context.Context, *proxyproto.NotifyCacheEmptyRequest) (*proxyproto.NotifyCacheEmptyResponse, error)
}

func (s cacheEmptyGRPCServer) NotifyCacheEmpty(ctx context.Context, req *proxyproto.NotifyCacheEmptyRequest) (*proxyproto.NotifyCacheEmptyResponse, error) {
	return s.onCall(ctx, req)
}

func TestCacheEmptyProxyGRPC(t *testing.T) {
	server := cacheEmptyGRPCServer{onCall: func(ctx context.Context, req *proxyproto.NotifyCacheEmptyRequest) (*proxyproto.NotifyCacheEmptyResponse, error) {
		md, _ := metadata.FromIncomingContext(ctx)
		assert.Equal(t, []string{"configured"}, md.Get("x-static"))
		assert.Empty(t, md.Get("x-client"))
		_, hasDeadline := ctx.Deadline()
		assert.True(t, hasDeadline)
		if req.GetChannel() == "cache:unavailable" {
			return nil, status.Error(codes.Unavailable, "cache is unavailable")
		}
		assert.Equal(t, "cache:item", req.GetChannel())
		return &proxyproto.NotifyCacheEmptyResponse{Result: &proxyproto.NotifyCacheEmptyResult{Populated: true}}, nil
	}}
	fixture := tools.NewCommonGRPCProxyTestCase(t.Context(), server)
	defer fixture.Teardown()
	cfg := getTestGrpcProxy(fixture)
	cfg.GRPC.StaticMetadata = map[string]string{"x-static": "configured"}
	cfg.GrpcMetadata = []string{"x-client"}
	p, err := GetCacheEmptyProxy("default", cfg)
	require.NoError(t, err)
	defer func() { assert.NoError(t, p.(io.Closer).Close()) }()
	require.Equal(t, "grpc", p.Protocol())

	ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-client", "private"))
	response, err := p.ProxyCacheEmpty(ctx, &proxyproto.NotifyCacheEmptyRequest{Channel: "cache:item"})
	require.NoError(t, err)
	require.True(t, response.GetResult().GetPopulated())

	_, err = p.ProxyCacheEmpty(ctx, &proxyproto.NotifyCacheEmptyRequest{Channel: "cache:unavailable"})
	require.Equal(t, codes.Unavailable, status.Code(err))
}
