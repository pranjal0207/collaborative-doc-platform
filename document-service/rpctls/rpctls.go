// Package rpctls secures the gRPC calls between the services with mutual TLS. The services believe
// what they are told about who the user is, so only other services may be able to call them.
package rpctls

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

// load reads INTERNAL_TLS_CERT, INTERNAL_TLS_KEY and INTERNAL_TLS_CA. All unset means no TLS (nil, nil).
func load() (*tls.Config, error) {
	certFile, keyFile, caFile := os.Getenv("INTERNAL_TLS_CERT"), os.Getenv("INTERNAL_TLS_KEY"), os.Getenv("INTERNAL_TLS_CA")
	if certFile == "" && keyFile == "" && caFile == "" {
		return nil, nil
	}
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("INTERNAL_TLS_CERT and INTERNAL_TLS_KEY: %w", err)
	}
	ca, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("INTERNAL_TLS_CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("INTERNAL_TLS_CA holds no certificate")
	}
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert},
		RootCAs: pool, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert}, nil
}

// Server is the option for a service listening on addr. Without certificates it may only listen
// on loopback, so that an unauthenticated service is never reachable from another machine.
func Server(addr string) (grpc.ServerOption, error) {
	config, err := load()
	if err != nil {
		return nil, err
	}
	if config != nil {
		return grpc.Creds(credentials.NewTLS(config)), nil
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return nil, fmt.Errorf("refusing to listen on %q without INTERNAL_TLS_CERT, INTERNAL_TLS_KEY and INTERNAL_TLS_CA", addr)
	}
	return grpc.Creds(insecure.NewCredentials()), nil
}

// Client is the option for calling another service.
func Client() (grpc.DialOption, error) {
	config, err := load()
	if err != nil {
		return nil, err
	}
	if config == nil {
		return grpc.WithTransportCredentials(insecure.NewCredentials()), nil
	}
	return grpc.WithTransportCredentials(credentials.NewTLS(config)), nil
}
