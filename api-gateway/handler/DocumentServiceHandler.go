package handler

import (
	"net/http"
	"strconv"

	collabpb "pranjal0207/collaborative-doc-platform/collaboration-service/proto"
	pb "pranjal0207/collaborative-doc-platform/document-service/proto"
	userpb "pranjal0207/collaborative-doc-platform/user-service/proto"

	"github.com/gorilla/mux"
)

func CreateDocumentHandler(w http.ResponseWriter, r *http.Request) {
	var req pb.CreateDocumentRequest
	if !decode(w, r, &req) {
		return
	}
	req.Author = caller(r)
	resp, err := documents.CreateDocument(r.Context(), &req)
	reply(w, resp, err)
}

func GetDocumentHandler(w http.ResponseWriter, r *http.Request) {
	resp, err := documents.GetDocument(r.Context(), &pb.GetDocumentRequest{DocumentId: mux.Vars(r)["document_id"], RequesterId: caller(r)})
	reply(w, resp, err)
}

func DeleteDocumentHandler(w http.ResponseWriter, r *http.Request) {
	resp, err := documents.DeleteDocument(r.Context(), &pb.DeleteDocumentRequest{DocumentId: mux.Vars(r)["document_id"], RequesterId: caller(r)})
	reply(w, resp, err)
}

// UpdateDocumentHandler replaces the whole text. It goes through collaboration-service, the only
// writer of content, so base_version is checked the same way as for any other edit.
func UpdateDocumentHandler(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Content     *string `json:"content"`
		BaseVersion *uint64 `json:"base_version"`
		OpID        string  `json:"op_id"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Content == nil || body.BaseVersion == nil {
		http.Error(w, "content and base_version are required", http.StatusBadRequest)
		return
	}
	resp, err := collab.ReplaceDocument(r.Context(), &collabpb.ReplaceDocumentRequest{
		DocumentId: mux.Vars(r)["document_id"], UserId: caller(r), Content: *body.Content, BaseVersion: *body.BaseVersion, OpId: body.OpID,
	})
	reply(w, resp, err)
}

func ListDocumentVersionHandler(w http.ResponseWriter, r *http.Request) {
	resp, err := documents.ListDocumentVersions(r.Context(), &pb.ListDocumentVersionsRequest{DocumentId: mux.Vars(r)["document_id"], RequesterId: caller(r)})
	reply(w, resp, err)
}

// GetDocumentVersionHandler returns the text as it was; PUT that text back to restore it.
func GetDocumentVersionHandler(w http.ResponseWriter, r *http.Request) {
	version, err := strconv.ParseUint(mux.Vars(r)["version"], 10, 64)
	if err != nil {
		http.Error(w, "version must be a number", http.StatusBadRequest)
		return
	}
	resp, err := collab.GetVersion(r.Context(), &collabpb.GetVersionRequest{DocumentId: mux.Vars(r)["document_id"], UserId: caller(r), Version: version})
	reply(w, resp, err)
}

func ShareDocumentHandler(w http.ResponseWriter, r *http.Request) {
	var body struct {
		UserID string `json:"user_id"`
		Email  string `json:"email"` // instead of the user id
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Email != "" {
		found, err := users.GetUserProfile(r.Context(), &userpb.GetUserProfileRequest{Email: body.Email})
		if err != nil {
			reply(w, nil, err)
			return
		}
		body.UserID = found.UserId
	}
	resp, err := documents.ShareDocument(r.Context(), &pb.ShareDocumentRequest{DocumentId: mux.Vars(r)["document_id"], RequesterId: caller(r), UserId: body.UserID})
	reply(w, resp, err)
}

func UnshareDocumentHandler(w http.ResponseWriter, r *http.Request) {
	resp, err := documents.ShareDocument(r.Context(), &pb.ShareDocumentRequest{DocumentId: mux.Vars(r)["document_id"], RequesterId: caller(r), UserId: mux.Vars(r)["user_id"], Remove: true})
	reply(w, resp, err)
}
