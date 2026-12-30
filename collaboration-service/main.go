package main

import (
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"google.golang.org/grpc"

	"pranjal0207/collaborative-doc-platform/collaboration-service/handler"
	pb "pranjal0207/collaborative-doc-platform/collaboration-service/proto"
	"pranjal0207/collaborative-doc-platform/collaboration-service/store"
	"pranjal0207/collaborative-doc-platform/collaboration-service/utils"
	"pranjal0207/collaborative-doc-platform/document-service/rpctls"
)

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func main() {
	// Internal gRPC trusts the gateway and other nodes. It binds to loopback unless told otherwise, and
	// elsewhere only with certificates. With several hosts set GRPC_ADDR, NODE_ADDR and INTERNAL_TLS_*.
	grpcAddr := env("GRPC_ADDR", "127.0.0.1:50053")
	leaseTTL, err := time.ParseDuration(env("LEASE_TTL", "5s"))
	if err != nil || leaseTTL <= 0 {
		log.Fatalf("LEASE_TTL must be a positive duration")
	}

	lis, err := net.Listen("tcp", grpcAddr)
	if err != nil {
		log.Fatalf("failed to listen: %v", err)
	}

	db, err := utils.DynamoDBInstance()
	if err != nil {
		log.Fatalf("failed to establish connection to db: %v", err)
	}

	server := &handler.Server{Store: store.New(db), Node: env("NODE_ADDR", grpcAddr), LeaseTTL: leaseTTL}
	if origins := os.Getenv("ALLOWED_ORIGINS"); origins != "" {
		server.Origins = strings.Split(origins, ",")
	}

	secure, err := rpctls.Server(grpcAddr)
	if err != nil {
		log.Fatal(err)
	}
	s := grpc.NewServer(secure)
	pb.RegisterCollaborationServiceServer(s, server)

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", server.ServeWS)
	ws := &http.Server{Addr: env("WS_ADDR", ":8081"), Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { log.Fatal(ws.ListenAndServe()) }()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		<-stop
		s.GracefulStop()
		server.Release(context.Background()) // hand documents over instead of making peers wait out the lease
		close(done)
	}()

	log.Printf("server listening at %v", lis.Addr())
	if err := s.Serve(lis); err != nil {
		log.Fatalf("failed to serve: %v", err)
	}
	<-done
}
