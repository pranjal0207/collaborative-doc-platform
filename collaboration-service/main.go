package main

import (
	"log"
	"net"
	"net/http"

	"google.golang.org/grpc"

	"pranjal0207/collaborative-doc-platform/collaboration-service/handler"
	"pranjal0207/collaborative-doc-platform/collaboration-service/model"
	pb "pranjal0207/collaborative-doc-platform/collaboration-service/proto"
)

func main() {
	lis, err := net.Listen("tcp", ":50053")
	if err != nil {
		log.Fatalf("failed to listen: %v", err)
	}

	s := grpc.NewServer()

	documentStore := model.NewDocumentStore()

	server := &handler.Server{
		DocumentStore: documentStore,
	}

	pb.RegisterCollaborationServiceServer(s, server)

	http.HandleFunc("/ws", server.ServeWS)
	go func() { log.Fatal(http.ListenAndServe(":8081", nil)) }()

	log.Printf("server listening at %v", lis.Addr())
	if err := s.Serve(lis); err != nil {
		log.Fatalf("failed to serve: %v", err)
	}
}
