// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/jwks"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection"
	reflectionv1 "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

func TestGRPCBearerAuth(t *testing.T) {
	const key = "fixture-key"
	verify := func(_ context.Context, token string) error {
		switch token {
		case "valid-fixture":
			return nil
		case "unavailable-fixture":
			return fmt.Errorf("fixture detail: %w", jwks.ErrUnavailable)
		default:
			return errors.New("fixture detail")
		}
	}
	conn := grpcAuthClient(t, GRPCBearerAuth(key, verify)...)
	withoutKey := grpcAuthClient(t, GRPCBearerAuth("", verify)...)
	for _, tc := range []struct {
		name          string
		conn          *grpc.ClientConn
		authorization []string
		code          codes.Code
	}{
		{name: "bearer", conn: conn, authorization: []string{"bEaReR valid-fixture"}},
		{name: "API key", conn: conn, authorization: []string{"apikey " + key}},
		{name: "bearer with invalid API key", conn: conn, authorization: []string{"apikey bad", "Bearer valid-fixture"}},
		{name: "invalid bearer with API key", conn: conn, authorization: []string{"apikey " + key, "Bearer invalid-fixture"}, code: codes.Unauthenticated},
		{name: "empty bearer with API key", conn: conn, authorization: []string{"apikey " + key, "Bearer "}, code: codes.Unauthenticated},
		{name: "duplicate bearer", conn: conn, authorization: []string{"Bearer valid-fixture", "Bearer valid-fixture"}, code: codes.Unauthenticated},
		{name: "unavailable with API key", conn: conn, authorization: []string{"apikey " + key, "Bearer unavailable-fixture"}, code: codes.Unavailable},
		{name: "no credentials", conn: conn, code: codes.Unauthenticated},
		{name: "no configured key", conn: withoutKey, authorization: []string{"apikey "}, code: codes.Unauthenticated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			ctx = metadata.NewOutgoingContext(ctx, metadata.MD{"authorization": tc.authorization})
			_, err := grpc_health_v1.NewHealthClient(tc.conn).Check(ctx, &grpc_health_v1.HealthCheckRequest{})
			require.Equal(t, tc.code, status.Code(err))
			require.NotContains(t, status.Convert(err).Message(), "fixture detail")
			err = listGRPCServices(ctx, tc.conn)
			require.Equal(t, tc.code, status.Code(err))
			require.NotContains(t, status.Convert(err).Message(), "fixture detail")
		})
	}
}

func TestGRPCKeyAuthLegacyReflection(t *testing.T) {
	conn := grpcAuthClient(t, GRPCKeyAuth("fixture-key"))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := grpc_health_v1.NewHealthClient(conn).Check(ctx, &grpc_health_v1.HealthCheckRequest{})
	require.Equal(t, codes.Unauthenticated, status.Code(err))
	require.NoError(t, listGRPCServices(ctx, conn))
}

func grpcAuthClient(t *testing.T, opts ...grpc.ServerOption) *grpc.ClientConn {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer(opts...)
	grpc_health_v1.RegisterHealthServer(server, health.NewServer())
	reflection.Register(server)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///test",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func listGRPCServices(ctx context.Context, conn *grpc.ClientConn) error {
	stream, err := reflectionv1.NewServerReflectionClient(conn).ServerReflectionInfo(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = stream.CloseSend() }()
	err = stream.Send(&reflectionv1.ServerReflectionRequest{MessageRequest: &reflectionv1.ServerReflectionRequest_ListServices{}})
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	_, err = stream.Recv()
	return err
}
