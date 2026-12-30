package main

import (
	"log"
	"net"
	"os"

	"google.golang.org/grpc"

	"pranjal0207/collaborative-doc-platform/document-service/rpctls"

	"pranjal0207/collaborative-doc-platform/document-service/handler"
	"pranjal0207/collaborative-doc-platform/document-service/model"
	pb "pranjal0207/collaborative-doc-platform/document-service/proto"
	"pranjal0207/collaborative-doc-platform/document-service/utils"
)

func main() {
	// Internal gRPC trusts the gateway: loopback unless told otherwise, and elsewhere only with certificates.
	addr := os.Getenv("GRPC_ADDR")
	if addr == "" {
		addr = "127.0.0.1:50052"
	}
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatalf("failed to listen: %v", err)
	}

	secure, err := rpctls.Server(addr)
	if err != nil {
		log.Fatal(err)
	}
	s := grpc.NewServer(secure)
	dynamodb, err := utils.DynamoDBInstance()

	if err != nil {
		log.Fatalf("failed to establish connection to db: %v", err)
	}

	pb.RegisterDocumentServiceServer(s, &handler.Server{DocumentModel: &model.DocumentModel{
		DynamoDB:  dynamodb,
		TableName: "docs",
	}})

	log.Printf("server listening at %v", lis.Addr())
	if err := s.Serve(lis); err != nil {
		log.Fatalf("failed to serve: %v", err)
	}
}
