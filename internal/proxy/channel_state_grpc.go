// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package proxy

import (
	"context"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

type grpcChannelStateProxy struct {
	config Config
	client proxyproto.CentrifugoProxyClient
	conn   *grpc.ClientConn
}

func newGRPCChannelStateProxy(p Config) (*grpcChannelStateProxy, error) {
	host, err := getGrpcHost(p.Endpoint)
	if err != nil {
		return nil, err
	}
	opts, err := getDialOpts("channel_state_proxy", p)
	if err != nil {
		return nil, err
	}
	conn, err := grpc.NewClient(host, opts...)
	if err != nil {
		return nil, err
	}
	return &grpcChannelStateProxy{config: p, client: proxyproto.NewCentrifugoProxyClient(brand.GRPCClientConn(conn)), conn: conn}, nil
}

func (p *grpcChannelStateProxy) Notify(ctx context.Context, events []*proxyproto.ChannelEvent) error {
	ctx, cancel := context.WithTimeout(ctx, p.config.Timeout.ToDuration())
	defer cancel()
	ctx = metadata.NewOutgoingContext(ctx, metadata.New(p.config.GRPC.StaticMetadata))
	response, err := p.client.NotifyChannelState(ctx, &proxyproto.NotifyChannelStateRequest{Events: events})
	if err != nil {
		return err
	}
	return checkChannelStateAcknowledgement(response)
}

func (p *grpcChannelStateProxy) Close() error {
	return p.conn.Close()
}

func (*grpcChannelStateProxy) Protocol() string { return "grpc" }
