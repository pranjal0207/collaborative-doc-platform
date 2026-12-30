package handler

import (
	"net/http"

	pb "pranjal0207/collaborative-doc-platform/collaboration-service/proto"

	"github.com/gorilla/mux"
)

// The path and the token override whatever the body says about document and user.

func JoinDocumentHandler(w http.ResponseWriter, r *http.Request) {
	resp, err := collab.JoinDocument(r.Context(), &pb.JoinDocumentRequest{DocumentId: mux.Vars(r)["document_id"], UserId: caller(r)})
	reply(w, resp, err)
}

func SyncChangesHandler(w http.ResponseWriter, r *http.Request) {
	var req pb.SyncChangesRequest
	if !decode(w, r, &req) {
		return
	}
	req.DocumentId, req.UserId = mux.Vars(r)["document_id"], caller(r)
	resp, err := collab.SyncChanges(r.Context(), &req)
	reply(w, resp, err)
}

func LeaveDocumentHandler(w http.ResponseWriter, r *http.Request) {
	var req pb.LeaveDocumentRequest
	if !decode(w, r, &req) {
		return
	}
	req.DocumentId, req.UserId = mux.Vars(r)["document_id"], caller(r)
	resp, err := collab.LeaveDocument(r.Context(), &req)
	reply(w, resp, err)
}
