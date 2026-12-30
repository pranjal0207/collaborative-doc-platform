package utils

import (
	"context"
	"net"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

// What the gateway used to do (dial, call, close) against one shared connection.
func BenchmarkGRPC(b *testing.B) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	server := grpc.NewServer()
	healthpb.RegisterHealthServer(server, health.NewServer())
	go server.Serve(lis)
	defer server.Stop()

	call := func(b *testing.B, conn *grpc.ClientConn) {
		if _, err := healthpb.NewHealthClient(conn).Check(context.Background(), &healthpb.HealthCheckRequest{}); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("dial-per-request", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			conn := GetGRPCConnection(lis.Addr().String())
			call(b, conn)
			conn.Close()
		}
	})
	b.Run("shared-connection", func(b *testing.B) {
		conn := GetGRPCConnection(lis.Addr().String())
		defer conn.Close()
		for i := 0; i < b.N; i++ {
			call(b, conn)
		}
	})
}
