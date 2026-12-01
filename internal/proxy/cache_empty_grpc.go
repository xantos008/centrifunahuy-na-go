// Modified by the Cedrazeka authors, 2026. See NOTICE.

package proxy

import (
	"context"
	"fmt"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

type GRPCCacheEmptyProxy struct {
	config Config
	client proxyproto.CentrifugoProxyClient
	conn   *grpc.ClientConn
}

var _ CacheEmptyProxy = (*GRPCCacheEmptyProxy)(nil)

func NewGRPCCacheEmptyProxy(name string, p Config) (*GRPCCacheEmptyProxy, error) {
	host, err := getGrpcHost(p.Endpoint)
	if err != nil {
		return nil, fmt.Errorf("error getting grpc host: %w", err)
	}
	dialOpts, err := getDialOpts(name, p)
	if err != nil {
		return nil, fmt.Errorf("error creating GRPC dial options: %w", err)
	}
	conn, err := grpc.NewClient(host, dialOpts...)
	if err != nil {
		return nil, fmt.Errorf("error connecting to GRPC proxy server: %w", err)
	}
	return &GRPCCacheEmptyProxy{
		config: p,
		client: proxyproto.NewCentrifugoProxyClient(brand.GRPCClientConn(conn)),
		conn:   conn,
	}, nil
}

func (p *GRPCCacheEmptyProxy) ProxyCacheEmpty(ctx context.Context, req *proxyproto.NotifyCacheEmptyRequest) (*proxyproto.NotifyCacheEmptyResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, p.config.Timeout.ToDuration())
	defer cancel()
	return p.client.NotifyCacheEmpty(metadata.NewOutgoingContext(ctx, metadata.New(p.config.GRPC.StaticMetadata)), req)
}

func (p *GRPCCacheEmptyProxy) Protocol() string {
	return "grpc"
}

func (p *GRPCCacheEmptyProxy) Close() error {
	return p.conn.Close()
}
