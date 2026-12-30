// Package handler is the trust boundary: it verifies the login token and takes the caller's
// identity from it, never from the request body.
package handler

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"pranjal0207/collaborative-doc-platform/api-gateway/utils"

	collabpb "pranjal0207/collaborative-doc-platform/collaboration-service/proto"
	docpb "pranjal0207/collaborative-doc-platform/document-service/proto"
	"pranjal0207/collaborative-doc-platform/user-service/auth"
	userpb "pranjal0207/collaborative-doc-platform/user-service/proto"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var (
	users     userpb.UserServiceClient
	documents docpb.DocumentServiceClient
	collab    collabpb.CollaborationServiceClient
)

// Connect creates one long-lived connection per service, shared by all requests.
func Connect(userAddr, documentAddr, collabAddr string) {
	users = userpb.NewUserServiceClient(utils.GetGRPCConnection(userAddr))
	documents = docpb.NewDocumentServiceClient(utils.GetGRPCConnection(documentAddr))
	collab = collabpb.NewCollaborationServiceClient(utils.GetGRPCConnection(collabAddr))
}

type userKey struct{}

type identity struct{ id, email string }

// Authenticated rejects requests without a valid bearer token and records who the caller is.
func Authenticated(key []byte, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		userID, email, err := auth.Verify(key, token)
		if !ok || err != nil {
			http.Error(w, "a valid bearer token is required", http.StatusUnauthorized)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), userKey{}, identity{userID, email})))
	}
}

func caller(r *http.Request) string {
	who, _ := r.Context().Value(userKey{}).(identity)
	return who.id
}

func callerEmail(r *http.Request) string {
	who, _ := r.Context().Value(userKey{}).(identity)
	return who.email
}

func decode(w http.ResponseWriter, r *http.Request, into any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(into); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

var httpStatus = map[codes.Code]int{
	codes.InvalidArgument:   http.StatusBadRequest,
	codes.Unauthenticated:   http.StatusUnauthorized,
	codes.PermissionDenied:  http.StatusForbidden,
	codes.NotFound:          http.StatusNotFound,
	codes.AlreadyExists:     http.StatusConflict,
	codes.Aborted:           http.StatusConflict,
	codes.Unavailable:       http.StatusServiceUnavailable,
	codes.DeadlineExceeded:  http.StatusGatewayTimeout,
	codes.ResourceExhausted: http.StatusTooManyRequests,
}

// Deadline bounds every request; a frozen or unreachable node would otherwise hang it.
func Deadline(limit time.Duration, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), limit)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func reply(w http.ResponseWriter, resp any, err error) {
	if err != nil {
		code, known := httpStatus[status.Code(err)]
		if !known { // do not leak internals
			log.Printf("request failed: %v", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		message := status.Convert(err).Message()
		if code == http.StatusServiceUnavailable { // gRPC's text names internal addresses
			log.Printf("unavailable: %s", message)
			message = "a service is unavailable, try again"
		}
		http.Error(w, message, code)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}
