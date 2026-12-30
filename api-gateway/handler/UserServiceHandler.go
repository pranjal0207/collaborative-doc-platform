package handler

import (
	"net"
	"net/http"
	"strings"

	pb "pranjal0207/collaborative-doc-platform/user-service/proto"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var logins = &throttle{limit: 10}

func RegisterUserHandler(w http.ResponseWriter, r *http.Request) {
	var req pb.RegisterUserRequest
	if !decode(w, r, &req) {
		return
	}
	resp, err := users.RegisterUser(r.Context(), &req)
	reply(w, resp, err)
}

func LoginUserHandler(w http.ResponseWriter, r *http.Request) {
	var req pb.LoginUserRequest
	if !decode(w, r, &req) {
		return
	}
	// By address and account: a stranger elsewhere cannot lock someone out. Behind a proxy that
	// hides addresses, such as the editor's, it is per account.
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	key := host + " " + strings.ToLower(req.Email)
	if !logins.take(key) {
		w.Header().Set("Retry-After", "60")
		http.Error(w, "too many wrong passwords, try again in a minute", http.StatusTooManyRequests)
		return
	}
	resp, err := users.LoginUser(r.Context(), &req)
	if status.Code(err) != codes.Unauthenticated {
		logins.refund(key)
	}
	reply(w, resp, err)
}

func GetUserProfileHandler(w http.ResponseWriter, r *http.Request) {
	resp, err := users.GetUserProfile(r.Context(), &pb.GetUserProfileRequest{Email: callerEmail(r)})
	reply(w, resp, err)
}
