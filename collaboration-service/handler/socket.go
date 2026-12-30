package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	docs "pranjal0207/collaborative-doc-platform/document-service/model"

	"pranjal0207/collaborative-doc-platform/collaboration-service/store"

	"github.com/gorilla/websocket"
)

const (
	// How long an edit committed on another node, or a leave or unshare, can take to reach a socket.
	// shortcut: every socket polls, move to DynamoDB Streams or pub/sub when the read cost matters.
	pollEvery    = 500 * time.Millisecond
	writeTimeout = 5 * time.Second

	// A tab repeats its cursor every few seconds; one that stops is forgotten after this long.
	presenceTTL = 15 * time.Second
	maxName     = 40
)

func (s *Server) wake(documentID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.watchers[documentID] {
		select {
		case ch <- struct{}{}:
		default: // already pending
		}
	}
}

func (s *Server) watch(documentID string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.watchers == nil {
		s.watchers = map[string]map[chan struct{}]bool{}
	}
	if s.watchers[documentID] == nil {
		s.watchers[documentID] = map[chan struct{}]bool{}
	}
	s.watchers[documentID][ch] = true
	return ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.watchers[documentID], ch)
		if len(s.watchers[documentID]) == 0 {
			delete(s.watchers, documentID)
		}
	}
}

func (s *Server) originAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" { // not a browser; the session id is still required
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && (u.Host == r.Host || slices.Contains(s.Origins, origin))
}

// ServeWS streams committed edits: /ws?session_id=...&since=N sends every edit after version N,
// then each new one, in version order. since is the version the client already has.
func (s *Server) ServeWS(w http.ResponseWriter, r *http.Request) {
	sessionID := r.URL.Query().Get("session_id")
	session, err := s.Store.Session(r.Context(), sessionID)
	if errors.Is(err, store.ErrNoSession) {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	if err != nil {
		http.Error(w, "try again", http.StatusServiceUnavailable)
		return
	}
	doc, err := s.document(r.Context(), session.DocumentID, session.UserID)
	if errors.Is(err, docs.ErrNotFound) || errors.Is(err, docs.ErrForbidden) {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if err != nil {
		http.Error(w, "try again", http.StatusServiceUnavailable)
		return
	}
	cursor := doc.Version
	if since := r.URL.Query().Get("since"); since != "" {
		if cursor, err = strconv.ParseUint(since, 10, 64); err != nil || cursor > doc.Version {
			http.Error(w, "since must be a version this document has reached", http.StatusBadRequest)
			return
		}
	}
	upgrader := websocket.Upgrader{CheckOrigin: s.originAllowed}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return // Upgrade already replied with an HTTP error
	}
	go s.stream(conn, sessionID, session, cursor)
}

// readCursor takes the only thing a client sends on its socket, where its cursor is, until the
// socket closes. Other sockets pick it up on their next poll.
func (s *Server) readCursor(conn *websocket.Conn, sessionID string, session store.Session) {
	ctx := context.Background()
	conn.SetReadLimit(512)
	seen := false
	defer func() {
		if seen {
			if err := s.Store.DeletePresence(ctx, session.DocumentID, sessionID); err != nil {
				log.Printf("forget cursor %s: %v", session.DocumentID, err) // it expires anyway
			}
		}
	}()
	for {
		var m struct {
			Cursor  *int   `json:"cursor"`
			Version uint64 `json:"version"`
			Name    string `json:"name"`
		}
		if err := conn.ReadJSON(&m); err != nil {
			return
		}
		if m.Cursor == nil || *m.Cursor < 0 || *m.Cursor > docs.MaxContent {
			continue
		}
		if name := []rune(m.Name); len(name) > maxName {
			m.Name = string(name[:maxName])
		}
		seen = true
		err := s.Store.PutPresence(ctx, store.Presence{DocumentID: session.DocumentID, SessionID: sessionID, UserID: session.UserID,
			Name: m.Name, Pos: *m.Cursor, Version: m.Version, Expires: time.Now().Add(presenceTTL).Unix()})
		if err != nil {
			log.Printf("cursor %s: %v", session.DocumentID, err)
		}
		time.Sleep(100 * time.Millisecond) // a client that floods only delays its own socket
	}
}

// stream owns one socket. All writes happen here, so a slow reader only delays itself.
func (s *Server) stream(conn *websocket.Conn, sessionID string, session store.Session, cursor uint64) {
	defer conn.Close()
	wake, unwatch := s.watch(session.DocumentID) // before the first read, so no commit is missed
	defer unwatch()

	gone := make(chan struct{})
	go func() {
		defer close(gone)
		s.readCursor(conn, sessionID, session)
	}()

	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	ctx := context.Background()
	shown := "[]" // the cursors this socket was last told about
	for {
		// Permission is re-checked before every send, so leave and unshare take effect.
		_, err := s.Store.Session(ctx, sessionID)
		if err == nil {
			var doc *docs.Document
			if doc, err = s.document(ctx, session.DocumentID, session.UserID); err == nil && doc.Version > cursor {
				var entries []store.Entry
				entries, err = s.Store.Log(ctx, session.DocumentID, cursor)
				for _, e := range entries {
					if !e.Replace {
						e.Content = nil // snapshots are storage detail
					}
					conn.SetWriteDeadline(time.Now().Add(writeTimeout))
					if conn.WriteJSON(e) != nil {
						return
					}
					cursor = e.Version
				}
			}
			if err == nil {
				var others []store.Presence
				if others, err = s.Store.Others(ctx, session.DocumentID, sessionID); err == nil {
					if now, _ := json.Marshal(others); string(now) != shown {
						conn.SetWriteDeadline(time.Now().Add(writeTimeout))
						if conn.WriteJSON(map[string]any{"cursors": others}) != nil {
							return
						}
						shown = string(now)
					}
				}
			}
		}
		if errors.Is(err, store.ErrNoSession) || errors.Is(err, docs.ErrNotFound) || errors.Is(err, docs.ErrForbidden) {
			conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, err.Error()), time.Now().Add(writeTimeout))
			return
		}
		if err != nil {
			log.Printf("stream %s: %v", session.DocumentID, err)
		}
		select {
		case <-wake:
		case <-ticker.C:
		case <-gone:
			return
		}
	}
}
