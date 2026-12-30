package main

import (
	"log"
	"net/http"
	"os"
	"time"

	handler "pranjal0207/collaborative-doc-platform/api-gateway/handler"
	"pranjal0207/collaborative-doc-platform/user-service/auth"

	"github.com/gorilla/mux"
)

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func main() {
	key, err := auth.Key()
	if err != nil {
		log.Fatal(err)
	}
	limit, err := time.ParseDuration(env("REQUEST_TIMEOUT", "10s"))
	if err != nil || limit <= 0 {
		log.Fatal("REQUEST_TIMEOUT must be a positive duration")
	}
	handler.Connect(env("USER_ADDR", "localhost:50051"), env("DOCUMENT_ADDR", "localhost:50052"), env("COLLAB_ADDR", "localhost:50053"))

	r := mux.NewRouter()
	route := func(method, path string, h http.HandlerFunc) {
		r.HandleFunc(path, handler.Authenticated(key, h)).Methods(method)
	}

	r.HandleFunc("/user/register", handler.RegisterUserHandler).Methods("POST")
	r.HandleFunc("/login", handler.LoginUserHandler).Methods("POST")
	route("GET", "/user", handler.GetUserProfileHandler)

	route("POST", "/document/create", handler.CreateDocumentHandler)
	route("GET", "/document/{document_id}", handler.GetDocumentHandler)
	route("DELETE", "/document/{document_id}", handler.DeleteDocumentHandler)
	route("PUT", "/document/{document_id}", handler.UpdateDocumentHandler)
	route("GET", "/document/{document_id}/version", handler.ListDocumentVersionHandler)
	route("GET", "/document/{document_id}/version/{version}", handler.GetDocumentVersionHandler)

	route("POST", "/document/join/{document_id}", handler.JoinDocumentHandler)
	route("POST", "/document/sync/{document_id}", handler.SyncChangesHandler)
	route("POST", "/document/leave/{document_id}", handler.LeaveDocumentHandler)

	route("POST", "/document/{document_id}/share", handler.ShareDocumentHandler)
	route("DELETE", "/document/{document_id}/share/{user_id}", handler.UnshareDocumentHandler)

	server := &http.Server{Addr: env("HTTP_ADDR", ":8080"), Handler: handler.Deadline(limit, r), ReadHeaderTimeout: 5 * time.Second}
	log.Printf("API Gateway listening on %s", server.Addr)
	log.Fatal(server.ListenAndServe())
}
