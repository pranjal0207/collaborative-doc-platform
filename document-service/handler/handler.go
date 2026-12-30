package handler

import (
	"context"
	"errors"
	"time"

	"pranjal0207/collaborative-doc-platform/document-service/model"
	pb "pranjal0207/collaborative-doc-platform/document-service/proto"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type Server struct {
	pb.UnimplementedDocumentServiceServer
	DocumentModel *model.DocumentModel
}

func toStatus(err error) error {
	switch {
	case errors.Is(err, model.ErrNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, model.ErrForbidden):
		return status.Error(codes.PermissionDenied, err.Error())
	}
	return err
}

// readable returns the document if the requester may read it.
func (s *Server) readable(ctx context.Context, documentID, requesterID string) (*model.Document, error) {
	document, err := s.DocumentModel.GetDocumentByID(ctx, documentID)
	if err == nil && !document.CanEdit(requesterID) {
		err = model.ErrForbidden
	}
	return document, toStatus(err)
}

func (s *Server) CreateDocument(ctx context.Context, req *pb.CreateDocumentRequest) (*pb.CreateDocumentResponse, error) {
	if req.Author == "" {
		return nil, status.Error(codes.InvalidArgument, "author is required")
	}
	if len(req.Content) > model.MaxContent || len(req.Title) > 1000 {
		return nil, status.Errorf(codes.InvalidArgument, "content is limited to %d bytes and title to 1000", model.MaxContent)
	}
	document := model.Document{
		DocumentID: uuid.New().String(),
		Title:      req.Title,
		Author:     req.Author,
		Content:    req.Content,
		Timestamp:  time.Now().Format(time.RFC3339),
	}

	if err := s.DocumentModel.CreateDocument(ctx, &document); err != nil {
		return nil, err
	}

	return &pb.CreateDocumentResponse{DocumentId: document.DocumentID}, nil
}

func (s *Server) GetDocument(ctx context.Context, req *pb.GetDocumentRequest) (*pb.GetDocumentResponse, error) {
	document, err := s.readable(ctx, req.DocumentId, req.RequesterId)
	if err != nil {
		return nil, err
	}

	return &pb.GetDocumentResponse{
		DocumentId:    document.DocumentID,
		Title:         document.Title,
		Content:       document.Content,
		Author:        document.Author,
		Version:       document.Version,
		Collaborators: document.Collaborators,
	}, nil
}

func (s *Server) DeleteDocument(ctx context.Context, req *pb.DeleteDocumentRequest) (*pb.DeleteDocumentResponse, error) {
	if err := s.DocumentModel.Delete(ctx, req.DocumentId, req.RequesterId); err != nil {
		return nil, toStatus(err)
	}

	return &pb.DeleteDocumentResponse{DocumentId: req.DocumentId}, nil
}

func (s *Server) ShareDocument(ctx context.Context, req *pb.ShareDocumentRequest) (*pb.ShareDocumentResponse, error) {
	if req.UserId == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id is required")
	}
	collaborators, err := s.DocumentModel.Share(ctx, req.DocumentId, req.RequesterId, req.UserId, req.Remove)
	if err != nil {
		return nil, toStatus(err)
	}

	return &pb.ShareDocumentResponse{Collaborators: collaborators}, nil
}

func (s *Server) ListDocumentVersions(ctx context.Context, req *pb.ListDocumentVersionsRequest) (*pb.ListDocumentVersionsResponse, error) {
	document, err := s.readable(ctx, req.DocumentId, req.RequesterId)
	if err != nil {
		return nil, err
	}

	return &pb.ListDocumentVersionsResponse{Versions: document.Versions()}, nil
}
