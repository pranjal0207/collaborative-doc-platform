package utils

import (
	"log"
	"net"
	"strings"
	"time"

	"pranjal0207/collaborative-doc-platform/document-service/rpctls"

	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/resolver"
	"google.golang.org/grpc/resolver/manual"
)

// GetGRPCConnection connects to a service. A comma-separated address lists several instances of it:
// one is used until it is lost, then the next.
func GetGRPCConnection(address string) *grpc.ClientConn {
	secure, err := rpctls.Client()
	if err != nil {
		log.Fatal(err)
	}
	// gRPC's reconnect backoff grows to two minutes, which outlasts the outage by that much.
	retry := backoff.DefaultConfig
	retry.MaxDelay = 2 * time.Second
	options := []grpc.DialOption{secure, grpc.WithConnectParams(grpc.ConnectParams{Backoff: retry, MinConnectTimeout: 5 * time.Second})}

	if strings.Contains(address, ",") {
		var instances []resolver.Address
		for _, a := range strings.Split(address, ",") {
			host, _, err := net.SplitHostPort(a)
			if err != nil {
				log.Fatalf("bad address %q: %v", a, err)
			}
			instances = append(instances, resolver.Address{Addr: a, ServerName: host}) // the name its certificate must carry
		}
		list := manual.NewBuilderWithScheme("list")
		list.InitialState(resolver.State{Addresses: instances})
		options = append(options, grpc.WithResolvers(list))
		address = "list:///instances"
	}

	conn, err := grpc.NewClient(address, options...)
	if err != nil {
		log.Fatalf("did not connect: %v", err)
	}
	return conn
}
