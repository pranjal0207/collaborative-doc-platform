package handler

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"
	"unicode/utf8"

	docs "pranjal0207/collaborative-doc-platform/document-service/model"
	"pranjal0207/collaborative-doc-platform/document-service/rpctls"

	"pranjal0207/collaborative-doc-platform/collaboration-service/ot"
	pb "pranjal0207/collaborative-doc-platform/collaboration-service/proto"
	"pranjal0207/collaborative-doc-platform/collaboration-service/store"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const (
	sessionTTL = 24 * time.Hour
	// An edit made further behind than this must reload instead of being transformed.
	maxBehind = 1000
	forwarded = "x-forwarded"
)

type Server struct {
	pb.UnimplementedCollaborationServiceServer
	Store    *store.Store
	Node     string // gRPC address other nodes reach this one on; also its name in leases
	LeaseTTL time.Duration
	Origins  []string // browser origins allowed to open the websocket, besides the node's own

	mu       sync.Mutex
	watchers map[string]map[chan struct{}]bool // local sockets per document, to wake after a commit
	peers    map[string]pb.CollaborationServiceClient
	leases   map[string]int64 // documents to release on shutdown, by lease expiry (unix ms)
	sweepAt  int
	queues   map[string]*queue
}

// queue orders this node's commits to one document; without it they would only collide and retry.
type queue struct {
	sync.Mutex
	users int // requests holding or waiting, so an idle queue can be dropped
}

func (s *Server) enqueue(documentID string) (done func()) {
	s.mu.Lock()
	q := s.queues[documentID]
	if q == nil {
		if s.queues == nil {
			s.queues = map[string]*queue{}
		}
		q = &queue{}
		s.queues[documentID] = q
	}
	q.users++
	s.mu.Unlock()
	q.Lock()
	return func() {
		q.Unlock()
		s.mu.Lock()
		defer s.mu.Unlock()
		if q.users--; q.users == 0 {
			delete(s.queues, documentID)
		}
	}
}

func toStatus(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, docs.ErrNotFound), errors.Is(err, store.ErrNoVersion):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, docs.ErrForbidden):
		return status.Error(codes.PermissionDenied, err.Error())
	case errors.Is(err, store.ErrNoSession):
		return status.Error(codes.Unauthenticated, err.Error())
	case errors.Is(err, store.ErrStale):
		return status.Error(codes.Aborted, err.Error())
	}
	return err
}

// document loads a document the user is allowed to edit.
func (s *Server) document(ctx context.Context, documentID, userID string) (*docs.Document, error) {
	doc, err := s.Store.Docs.GetDocumentByID(ctx, documentID)
	if err == nil && !doc.CanEdit(userID) {
		err = docs.ErrForbidden
	}
	return doc, err
}

// session checks that the session exists and belongs to this user and document.
func (s *Server) session(ctx context.Context, sessionID, documentID, userID string) error {
	session, err := s.Store.Session(ctx, sessionID)
	if err != nil {
		return toStatus(err)
	}
	if session.DocumentID != documentID || session.UserID != userID {
		return status.Error(codes.PermissionDenied, "session belongs to another user or document")
	}
	return nil
}

func (s *Server) JoinDocument(ctx context.Context, req *pb.JoinDocumentRequest) (*pb.JoinDocumentResponse, error) {
	doc, err := s.document(ctx, req.DocumentId, req.UserId)
	if err != nil {
		return nil, toStatus(err)
	}
	session := store.Session{
		SessionID:  uuid.New().String(),
		DocumentID: req.DocumentId,
		UserID:     req.UserId,
		Expires:    s.Store.Now().Add(sessionTTL).Unix(),
	}
	if err := s.Store.PutSession(ctx, session); err != nil {
		return nil, err
	}
	log.Printf("User %s joined document %s", req.UserId, req.DocumentId)
	return &pb.JoinDocumentResponse{SessionId: session.SessionID, Version: doc.Version, Content: doc.Content}, nil
}

func (s *Server) LeaveDocument(ctx context.Context, req *pb.LeaveDocumentRequest) (*pb.LeaveDocumentResponse, error) {
	if err := s.session(ctx, req.SessionId, req.DocumentId, req.UserId); err != nil {
		return nil, err
	}
	if err := s.Store.DeleteSession(ctx, req.SessionId); err != nil {
		return nil, err
	}
	s.wake(req.DocumentId) // its sockets notice the session is gone and close
	return &pb.LeaveDocumentResponse{Success: true}, nil
}

func (s *Server) GetVersion(ctx context.Context, req *pb.GetVersionRequest) (*pb.GetVersionResponse, error) {
	doc, err := s.document(ctx, req.DocumentId, req.UserId)
	if err != nil {
		return nil, toStatus(err)
	}
	content, at, err := s.Store.ContentAt(ctx, doc, req.Version)
	if err != nil {
		return nil, toStatus(err)
	}
	return &pb.GetVersionResponse{Content: content, Version: req.Version, Timestamp: at}, nil
}

func (s *Server) SyncChanges(ctx context.Context, req *pb.SyncChangesRequest) (*pb.SyncChangesResponse, error) {
	if err := s.session(ctx, req.SessionId, req.DocumentId, req.UserId); err != nil {
		return nil, err
	}
	e := edit{documentID: req.DocumentId, userID: req.UserId, opID: req.OpId, base: req.BaseVersion, content: req.Changes}
	switch {
	case (req.Op == nil) == (req.Changes == ""):
		return nil, status.Error(codes.InvalidArgument, "send exactly one of op or changes")
	case req.Op != nil && req.OpId == "":
		return nil, status.Error(codes.InvalidArgument, "op_id is required with op, so a resend is not applied twice")
	case req.Op != nil:
		e.op = &ot.Op{Pos: int(req.Op.Pos), Insert: req.Op.Insert, Delete: int(req.Op.Delete)}
	}
	version, owner, err := s.submit(ctx, e)
	if owner != "" {
		peer, ctx, err := s.forward(ctx, owner)
		if err != nil {
			return nil, err
		}
		return peer.SyncChanges(ctx, req)
	}
	if err != nil {
		return nil, toStatus(err)
	}
	return &pb.SyncChangesResponse{Success: true, Version: version}, nil
}

// ReplaceDocument overwrites the whole text. It is never merged: base_version must be current.
func (s *Server) ReplaceDocument(ctx context.Context, req *pb.ReplaceDocumentRequest) (*pb.SyncChangesResponse, error) {
	version, owner, err := s.submit(ctx, edit{documentID: req.DocumentId, userID: req.UserId, opID: req.OpId, base: req.BaseVersion, content: req.Content})
	if owner != "" {
		peer, ctx, err := s.forward(ctx, owner)
		if err != nil {
			return nil, err
		}
		return peer.ReplaceDocument(ctx, req)
	}
	if err != nil {
		return nil, toStatus(err)
	}
	return &pb.SyncChangesResponse{Success: true, Version: version}, nil
}

type edit struct {
	documentID, userID, opID string
	base                     uint64
	op                       *ot.Op // nil means replace the text with content
	content                  string
}

// submit commits an edit if this node owns the document, otherwise it returns the owner's address.
func (s *Server) submit(ctx context.Context, e edit) (uint64, string, error) {
	// Authorise before queueing or touching the lease, so strangers cannot hold up or take over a document.
	if _, err := s.document(ctx, e.documentID, e.userID); err != nil {
		return 0, "", err
	}
	defer s.enqueue(e.documentID)()
	for attempt := 0; attempt < 5; attempt++ {
		lease, err := s.Store.Acquire(ctx, e.documentID, s.Node, s.LeaseTTL)
		if err != nil {
			return 0, "", err
		}
		if lease.Owner != s.Node {
			return 0, lease.Owner, nil
		}
		s.remember(lease)

		doc, err := s.document(ctx, e.documentID, e.userID)
		if err != nil {
			return 0, "", err
		}
		if e.base > doc.Version {
			return 0, "", status.Errorf(codes.InvalidArgument, "base_version %d is ahead of the document (%d)", e.base, doc.Version)
		}
		var since []store.Entry
		if e.base < doc.Version {
			if doc.Version-e.base > maxBehind {
				return 0, "", status.Error(codes.Aborted, "conflict: too far behind, reload the document")
			}
			if since, err = s.Store.Log(ctx, e.documentID, e.base); err != nil {
				return 0, "", err
			}
			for _, past := range since {
				if e.opID != "" && past.UserID == e.userID && past.OpID == e.opID {
					return past.Version, "", nil // already applied; the client missed the reply
				}
			}
		}

		entry := store.Entry{UserID: e.userID, OpID: e.opID}
		content := e.content
		if e.op == nil {
			if e.base != doc.Version {
				return 0, "", status.Errorf(codes.Aborted, "conflict: based on version %d but document is at version %d", e.base, doc.Version)
			}
			entry.Replace = true
		} else if entry.Ops, content, err = merge(*e.op, writer(e.userID, e.opID), doc.Content, since); err != nil {
			return 0, "", err
		}

		if len(content) > docs.MaxContent && len(content) >= len(doc.Content) {
			return 0, "", status.Errorf(codes.InvalidArgument, "a document is limited to %d bytes", docs.MaxContent)
		}

		err = s.Store.Commit(ctx, doc, entry, content, lease.Token)
		if errors.Is(err, store.ErrStale) {
			continue
		}
		if err != nil {
			return 0, "", err
		}
		s.wake(e.documentID)
		return doc.Version + 1, "", nil
	}
	return 0, "", store.ErrStale
}

// merge moves an op made against an older version past everything committed since.
// writer is what orders two inserts at one position. Clients start every op id with an id of their
// own, so two tabs of one user are two writers.
func writer(userID, opID string) string { return userID + "/" + opID }

func merge(op ot.Op, author, current string, since []store.Entry) ([]ot.Op, string, error) {
	var committed []ot.Edit
	baseLength := utf8.RuneCountInString(current)
	for _, past := range since {
		if past.Replace {
			return nil, "", status.Error(codes.Aborted, "conflict: the document was replaced, reload it")
		}
		committed = append(committed, ot.Edit{Author: writer(past.UserID, past.OpID), Ops: past.Ops})
		for _, o := range past.Ops {
			baseLength += o.Delete - utf8.RuneCountInString(o.Insert)
		}
	}
	if err := ot.Validate(op, baseLength); err != nil {
		return nil, "", status.Error(codes.InvalidArgument, err.Error())
	}
	ops := ot.Rebase(op, author, committed)
	content, err := ot.Apply(current, ops)
	return ops, content, err
}

// forward returns a client for the node that owns a document. A forwarded request is never
// forwarded again: if ownership moved in flight the caller retries.
func (s *Server) forward(ctx context.Context, owner string) (pb.CollaborationServiceClient, context.Context, error) {
	if md, _ := metadata.FromIncomingContext(ctx); len(md.Get(forwarded)) > 0 {
		return nil, nil, status.Error(codes.Unavailable, "document ownership is moving, retry")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	peer, ok := s.peers[owner]
	if !ok {
		retry := backoff.DefaultConfig
		retry.MaxDelay = 2 * time.Second // the default grows to two minutes, long after the node is back
		secure, err := rpctls.Client()
		if err != nil {
			return nil, nil, err
		}
		conn, err := grpc.NewClient(owner, secure,
			grpc.WithConnectParams(grpc.ConnectParams{Backoff: retry, MinConnectTimeout: 5 * time.Second}))
		if err != nil {
			return nil, nil, status.Errorf(codes.Unavailable, "cannot reach document owner: %v", err)
		}
		if s.peers == nil {
			s.peers = map[string]pb.CollaborationServiceClient{}
		}
		peer = pb.NewCollaborationServiceClient(conn)
		s.peers[owner] = peer
	}
	return peer, metadata.AppendToOutgoingContext(ctx, forwarded, "1"), nil
}

// remember records a lease for Release, dropping expired ones as the map grows.
func (s *Server) remember(lease store.Lease) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.leases == nil {
		s.leases = map[string]int64{}
	}
	if len(s.leases) >= s.sweepAt {
		now := s.Store.Now().UnixMilli()
		for documentID, expires := range s.leases {
			if expires <= now {
				delete(s.leases, documentID)
			}
		}
		s.sweepAt = 2*len(s.leases) + 64
	}
	s.leases[lease.DocumentID] = lease.Expires
}

// Release hands this node's documents back on shutdown.
func (s *Server) Release(ctx context.Context) {
	s.mu.Lock()
	held := s.leases
	s.leases = nil
	s.mu.Unlock()
	for documentID := range held {
		if err := s.Store.Release(ctx, documentID, s.Node); err != nil {
			log.Printf("release %s: %v", documentID, err)
		}
	}
}
