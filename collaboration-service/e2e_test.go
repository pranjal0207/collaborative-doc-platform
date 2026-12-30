package main_test

// Runs all four services as real processes (two collaboration nodes, two gateways) against a
// local DynamoDB:  E2E=1 AWS_ENDPOINT_URL=http://127.0.0.1:8000 go test -v -run EndToEnd .
// Add E2E_RACE=1 to build the services with the race detector.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"pranjal0207/collaborative-doc-platform/collaboration-service/ot"
	"pranjal0207/collaborative-doc-platform/collaboration-service/store"
	"pranjal0207/collaborative-doc-platform/collaboration-service/utils"
	docpb "pranjal0207/collaborative-doc-platform/document-service/proto"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

const (
	gwA, gwB = "http://127.0.0.1:18081", "http://127.0.0.1:18082"
	gwC      = "http://127.0.0.1:18083" // knows both collaboration nodes
	wsA, wsB = "127.0.0.1:18181", "127.0.0.1:18182"
	nodeA    = "127.0.0.1:50153"
	nodeB    = "127.0.0.1:50163"
	leaseTTL = 3 * time.Second
)

type service struct {
	bin, log string
	env      []string
	ports    []string
	cmd      *exec.Cmd
}

func (s *service) start(t *testing.T) {
	t.Helper()
	out, err := os.OpenFile(s.log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	s.cmd = exec.Command(s.bin)
	s.cmd.Env = append(os.Environ(), s.env...)
	s.cmd.Stdout, s.cmd.Stderr = out, out
	if err := s.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for _, addr := range s.ports {
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			conn, err := net.Dial("tcp", addr)
			if err == nil {
				conn.Close()
				break
			}
			if time.Now().After(deadline) {
				b, _ := os.ReadFile(s.log)
				t.Fatalf("%s did not listen on %s:\n%s", s.bin, addr, b)
			}
		}
	}
}

func (s *service) stop(sig syscall.Signal) {
	if s.cmd != nil {
		s.cmd.Process.Signal(sig)
		s.cmd.Wait()
		s.cmd = nil
	}
}

type response struct {
	code int
	text string
	body struct {
		UserID    string   `json:"user_id"`
		Email     string   `json:"email"`
		Token     string   `json:"token"`
		DocID     string   `json:"document_id"`
		Content   string   `json:"content"`
		Version   uint64   `json:"version"`
		Timestamp string   `json:"timestamp"`
		Versions  []string `json:"versions"`
		SessionID string   `json:"session_id"`
	}
}

func call(t *testing.T, method, url, token string, body any) (r response) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		reader = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, url, reader)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := http.Client{Timeout: 30 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		t.Errorf("%s %s: %v", method, url, err)
		return
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	r.code, r.text = res.StatusCode, strings.TrimSpace(string(b))
	json.Unmarshal(b, &r.body)
	return
}

func want(t *testing.T, r response, code int) response {
	t.Helper()
	if r.code != code {
		t.Fatalf("got %d %q, want %d", r.code, r.text, code)
	}
	return r
}

type user struct{ id, email, token string }

func signUp(t *testing.T) user {
	t.Helper()
	u := user{email: uuid.NewString() + "@example.test"}
	u.id = want(t, call(t, "POST", gwA+"/user/register", "", map[string]string{"email": u.email, "password": "pw-123456", "name": "n"}), 200).body.UserID
	u.token = want(t, call(t, "POST", gwA+"/login", "", map[string]string{"email": u.email, "password": "pw-123456"}), 200).body.Token
	return u
}

// client is an editor: it knows the text only from join and from the socket.
type client struct {
	gw, ws, doc string
	user        user
	session     string
	version     uint64
	text        string
	conn        *websocket.Conn
}

func join(t *testing.T, gw, ws, doc string, u user) *client {
	t.Helper()
	r := want(t, call(t, "POST", gw+"/document/join/"+doc, u.token, nil), 200)
	c := &client{gw: gw, ws: ws, doc: doc, user: u, session: r.body.SessionID, version: r.body.Version, text: r.body.Content}
	c.connect(t)
	return c
}

func dial(ws, session, since, origin string) (*websocket.Conn, int) {
	header := http.Header{}
	if origin != "" {
		header.Set("Origin", origin)
	}
	url := "ws://" + ws + "/ws?session_id=" + session
	if since != "" {
		url += "&since=" + since
	}
	conn, res, err := websocket.DefaultDialer.Dial(url, header)
	if err != nil {
		if res == nil {
			return nil, 0
		}
		return nil, res.StatusCode
	}
	return conn, res.StatusCode
}

func (c *client) connect(t *testing.T) {
	t.Helper()
	var code int
	if c.conn, code = dial(c.ws, c.session, fmt.Sprint(c.version), ""); c.conn == nil {
		t.Fatalf("websocket refused: %d", code)
	}
}

type cursor struct {
	UserID  string `json:"user_id"`
	Name    string `json:"name"`
	Pos     int    `json:"pos"`
	Version uint64 `json:"version"`
}

type pushed struct {
	Version uint64  `json:"version"`
	UserID  string  `json:"user_id"`
	OpID    string  `json:"op_id"`
	Ops     []ot.Op `json:"ops"`
	Replace bool    `json:"replace"`
	Content *string `json:"content"`
}

// until applies pushed edits up to version, failing on any gap or repeat.
func (c *client) until(t *testing.T, version uint64) {
	t.Helper()
	c.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	for c.version < version {
		var e pushed
		if err := c.conn.ReadJSON(&e); err != nil {
			t.Errorf("waiting for version %d at %d: %v", version, c.version, err)
			return
		}
		if e.Version != c.version+1 {
			t.Errorf("version %d arrived after %d", e.Version, c.version)
			return
		}
		c.version = e.Version
		if e.Replace {
			c.text = *e.Content
		} else if next, err := ot.Apply(c.text, e.Ops); err != nil {
			t.Errorf("apply %+v to %q: %v", e.Ops, c.text, err)
		} else {
			c.text = next
		}
	}
}

func closedByServer(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			if !websocket.IsCloseError(err, websocket.ClosePolicyViolation) {
				t.Fatalf("socket not closed by server: %v", err)
			}
			return
		}
	}
}

func (c *client) send(t *testing.T, opID string, base uint64, op ot.Op) response {
	t.Helper()
	return call(t, "POST", c.gw+"/document/sync/"+c.doc, c.user.token, map[string]any{
		"session_id": c.session, "op": op, "op_id": opID, "base_version": base,
	})
}

func content(t *testing.T, u user, doc string) response {
	t.Helper()
	return want(t, call(t, "GET", gwA+"/document/"+doc, u.token, nil), 200)
}

func newDocument(t *testing.T, u user, text string) string {
	t.Helper()
	return want(t, call(t, "POST", gwA+"/document/create", u.token, map[string]string{"title": "t", "content": text}), 200).body.DocID
}

func TestEndToEnd(t *testing.T) {
	endpoint := os.Getenv("AWS_ENDPOINT_URL")
	if os.Getenv("E2E") == "" || !strings.Contains(endpoint, "127.0.0.1") && !strings.Contains(endpoint, "localhost") {
		t.Skip("set E2E=1 and AWS_ENDPOINT_URL to a local DynamoDB")
	}
	db, err := utils.DynamoDBInstance()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateTables(context.Background(), db); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	for _, module := range []string{"api-gateway", "user-service", "document-service", "collaboration-service"} {
		args := []string{"build", "-o", filepath.Join(dir, module)}
		if os.Getenv("E2E_RACE") != "" {
			args = append(args, "-race")
		}
		cmd := exec.Command("go", append(args, ".")...)
		cmd.Dir = filepath.Join("..", module)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", module, err, out)
		}
	}
	secret := "JWT_SECRET=" + uuid.NewString()
	tlsEnv := certificates(t, dir)
	svc := func(name, module string, ports []string, env ...string) *service {
		s := &service{bin: filepath.Join(dir, module), log: filepath.Join(dir, name+".log"), env: append(env, tlsEnv...), ports: ports}
		s.start(t)
		t.Cleanup(func() {
			s.stop(syscall.SIGKILL)
			b, _ := os.ReadFile(s.log)
			if bytes.Contains(b, []byte("WARNING: DATA RACE")) || bytes.Contains(b, []byte("panic: ")) {
				t.Errorf("%s reported a data race or panic", name)
			}
			if t.Failed() {
				t.Logf("--- %s ---\n%s", name, b[max(0, len(b)-3000):])
			}
		})
		return s
	}
	collab := func(name, grpc, ws string) *service {
		return svc(name, "collaboration-service", []string{grpc, ws},
			"GRPC_ADDR="+grpc, "WS_ADDR="+ws, "LEASE_TTL="+leaseTTL.String(), "ALLOWED_ORIGINS=http://app.test")
	}
	svc("users", "user-service", []string{"127.0.0.1:50151"}, "GRPC_ADDR=127.0.0.1:50151", secret)
	svc("documents", "document-service", []string{"127.0.0.1:50152"}, "GRPC_ADDR=127.0.0.1:50152")
	a := collab("node-a", nodeA, wsA)
	b := collab("node-b", nodeB, wsB)
	for gw, node := range map[string]string{gwA: nodeA, gwB: nodeB, gwC: nodeA + "," + nodeB} {
		addr := strings.TrimPrefix(gw, "http://")
		svc("gateway-"+addr, "api-gateway", []string{addr}, "HTTP_ADDR="+addr, secret, "REQUEST_TIMEOUT=2s",
			"USER_ADDR=127.0.0.1:50151", "DOCUMENT_ADDR=127.0.0.1:50152", "COLLAB_ADDR="+node)
	}

	lease := func(t *testing.T, doc string) (l store.Lease) {
		t.Helper()
		s := store.New(db)
		l, err := s.Acquire(context.Background(), doc, "observer", time.Millisecond) // returns the live lease if any
		if err != nil {
			t.Fatal(err)
		}
		return l
	}

	alice, bob, eve := signUp(t), signUp(t), signUp(t)

	t.Run("identity", func(t *testing.T) {
		doc := newDocument(t, alice, "x")
		want(t, call(t, "GET", gwA+"/document/"+doc, "", nil), 401)
		want(t, call(t, "GET", gwA+"/document/"+doc, "not.a.token", nil), 401)
		want(t, call(t, "POST", gwA+"/user/register", "", map[string]string{"email": alice.email, "password": "evil-password", "name": "e"}), 409)
		want(t, call(t, "POST", gwA+"/login", "", map[string]string{"email": alice.email, "password": "wrong"}), 401)
		want(t, call(t, "POST", gwA+"/login", "", map[string]string{"email": "nobody@example.test", "password": "wrong"}), 401)
		guess := map[string]string{"email": "guessed@example.test", "password": "wrong"}
		for i := 0; i < 10; i++ {
			want(t, call(t, "POST", gwA+"/login", "", guess), 401)
		}
		want(t, call(t, "POST", gwA+"/login", "", guess), 429)
		// the body cannot choose whose profile is returned
		if got := want(t, call(t, "GET", gwA+"/user", bob.token, map[string]string{"user_id": alice.id}), 200); got.body.UserID != bob.id {
			t.Fatalf("read someone else's profile: %s", got.text)
		}
	})

	t.Run("access", func(t *testing.T) {
		doc := newDocument(t, alice, "secret")
		url := gwA + "/document/" + doc
		content(t, alice, doc) // GET without a body
		for _, r := range []response{
			call(t, "GET", url, eve.token, nil),
			call(t, "DELETE", url, eve.token, nil),
			call(t, "GET", url+"/version", eve.token, nil),
			call(t, "GET", url+"/version/0", eve.token, nil),
			call(t, "PUT", url, eve.token, map[string]any{"content": "gone", "base_version": 0}),
			call(t, "POST", gwA+"/document/join/"+doc, eve.token, nil),
			call(t, "POST", url+"/share", eve.token, map[string]string{"user_id": eve.id}),
		} {
			want(t, r, 403)
		}
		want(t, call(t, "POST", gwA+"/document/join/"+uuid.NewString(), alice.token, nil), 404)
		want(t, call(t, "POST", url+"/share", alice.token, map[string]string{"user_id": bob.id}), 200)
		content(t, bob, doc)
		want(t, call(t, "DELETE", url, bob.token, nil), 403) // collaborators cannot delete

		want(t, call(t, "DELETE", url+"/share/"+bob.id, alice.token, nil), 200)
		want(t, call(t, "POST", url+"/share", alice.token, map[string]string{"email": "nobody@example.test"}), 404)
		want(t, call(t, "POST", url+"/share", alice.token, map[string]string{"email": bob.email}), 200)
		content(t, bob, doc)
	})

	t.Run("internal calls need a certificate", func(t *testing.T) {
		conn, err := grpc.NewClient("127.0.0.1:50152", grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// claiming to be the author must not work for a caller that is not one of the services
		_, err = docpb.NewDocumentServiceClient(conn).GetDocument(ctx, &docpb.GetDocumentRequest{DocumentId: newDocument(t, alice, "x"), RequesterId: alice.id})
		if status.Code(err) != codes.Unavailable {
			t.Fatalf("plaintext caller got %v", err)
		}
	})

	shared := func(t *testing.T, text string) string {
		doc := newDocument(t, alice, text)
		want(t, call(t, "POST", gwA+"/document/"+doc+"/share", alice.token, map[string]string{"user_id": bob.id}), 200)
		return doc
	}

	t.Run("concurrent edits merge across two nodes", func(t *testing.T) {
		doc := shared(t, "hello world")
		x, y := join(t, gwA, wsA, doc, alice), join(t, gwB, wsB, doc, bob)
		defer x.conn.Close()
		defer y.conn.Close()

		want(t, x.send(t, "a1", 0, ot.Op{Pos: 0, Insert: "A: "}), 200)
		want(t, y.send(t, "b1", 0, ot.Op{Pos: 11, Insert: " 🙂"}), 200) // same base, forwarded to the owner
		x.until(t, 2)
		y.until(t, 2)
		if x.text != "A: hello world 🙂" || y.text != x.text {
			t.Fatalf("%q / %q", x.text, y.text)
		}

		// a delete made before an insert landed inside its range keeps that insert
		want(t, x.send(t, "a2", 2, ot.Op{Pos: 9, Insert: "big "}), 200)
		want(t, y.send(t, "b2", 2, ot.Op{Pos: 3, Delete: 11}), 200)
		x.until(t, 4)
		y.until(t, 4)
		if x.text != "A: big  🙂" || y.text != x.text || content(t, alice, doc).body.Content != x.text {
			t.Fatalf("%q / %q", x.text, y.text)
		}

		// a resend after a lost reply is applied once, on either node
		first := want(t, x.send(t, "a3", 4, ot.Op{Pos: 0, Insert: ">"}), 200).body.Version
		x.gw = gwB
		if again := want(t, x.send(t, "a3", 4, ot.Op{Pos: 0, Insert: ">"}), 200).body.Version; again != first || content(t, alice, doc).body.Version != 5 {
			t.Fatalf("resend applied twice: %d then %d", first, again)
		}

		put := func(base uint64) response {
			return call(t, "PUT", gwB+"/document/"+doc, bob.token, map[string]any{"content": "replaced", "base_version": base})
		}
		want(t, put(4), 409)
		want(t, put(5), 200)
		want(t, x.send(t, "a4", 5, ot.Op{Pos: 0, Insert: "?"}), 409) // made before the replace
		want(t, x.send(t, "a5", 99, ot.Op{Pos: 0, Insert: "?"}), 400)
		want(t, x.send(t, "a6", 6, ot.Op{Pos: 999, Insert: "?"}), 400)
		x.until(t, 6)
		if x.text != "replaced" {
			t.Fatal(x.text)
		}
	})

	t.Run("sessions and sockets", func(t *testing.T) {
		doc := shared(t, "")
		one, two := join(t, gwA, wsA, doc, alice), join(t, gwA, wsA, doc, alice)
		guest := join(t, gwB, wsB, doc, bob)
		defer two.conn.Close()

		// someone else's session is useless, and the body cannot redirect a request
		stolen := *guest
		stolen.user = alice
		want(t, stolen.send(t, "s1", 0, ot.Op{Insert: "x"}), 403)
		other := newDocument(t, alice, "")
		wrong := *one
		wrong.doc = other
		want(t, wrong.send(t, "s2", 0, ot.Op{Insert: "x"}), 403)
		want(t, call(t, "POST", gwA+"/document/sync/"+doc, alice.token, map[string]any{
			"session_id": one.session, "document_id": other, "user_id": bob.id, "op": ot.Op{Insert: "1"}, "op_id": "s3"}), 200)
		if content(t, alice, doc).body.Content != "1" || content(t, alice, other).body.Content != "" {
			t.Fatal("body overrode the path")
		}

		one.conn.Close() // one of alice's two tabs goes away
		want(t, two.send(t, "s4", 1, ot.Op{Pos: 1, Insert: "2"}), 200)
		two.until(t, 2)
		guest.until(t, 2)

		one.connect(t) // resume: edits made while away arrive in order
		defer one.conn.Close()
		one.until(t, 2)
		if one.text != "12" {
			t.Fatal(one.text)
		}

		for _, bad := range []struct {
			session, origin string
			code            int
		}{{"", "", 401}, {uuid.NewString(), "", 401}, {two.session, "http://evil.test", 403}} {
			if conn, code := dial(wsA, bad.session, "", bad.origin); conn != nil || code != bad.code {
				t.Fatalf("%+v got %d", bad, code)
			}
		}
		conn, _ := dial(wsA, two.session, "", "http://app.test")
		if conn == nil {
			t.Fatal("allowed origin refused")
		}
		conn.Close()

		// leaving through node B closes the socket held by node A
		want(t, call(t, "POST", gwB+"/document/leave/"+doc, alice.token, map[string]string{"session_id": two.session}), 200)
		closedByServer(t, two.conn)
		want(t, two.send(t, "s5", 2, ot.Op{Insert: "x"}), 401)

		want(t, call(t, "DELETE", gwA+"/document/"+doc+"/share/"+bob.id, alice.token, nil), 200)
		closedByServer(t, guest.conn)
		want(t, guest.send(t, "s6", 2, ot.Op{Insert: "x"}), 403)
	})

	t.Run("cursors reach people on the other node", func(t *testing.T) {
		doc := shared(t, "hello")
		mine, theirs := join(t, gwA, wsA, doc, alice), join(t, gwB, wsB, doc, bob)
		defer theirs.conn.Close()
		next := func() (string, []cursor) {
			theirs.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			_, raw, err := theirs.conn.ReadMessage()
			if err != nil {
				t.Fatal(err)
			}
			var m struct {
				Cursors []cursor `json:"cursors"`
			}
			if err := json.Unmarshal(raw, &m); err != nil || m.Cursors == nil {
				t.Fatalf("not a cursor message: %s", raw)
			}
			return string(raw), m.Cursors
		}
		for _, m := range []map[string]any{
			{"cursor": -1, "version": 0, "name": "nowhere"}, // ignored
			{"cursor": 3, "version": 0, "name": strings.Repeat("a", 100)},
		} {
			if err := mine.conn.WriteJSON(m); err != nil {
				t.Fatal(err)
			}
		}
		raw, got := next()
		if len(got) != 1 || got[0] != (cursor{UserID: alice.id, Name: strings.Repeat("a", 40), Pos: 3}) {
			t.Fatalf("%+v", got)
		}
		// the session id opens that person's socket, so it must not be handed to anyone else
		if strings.Contains(raw, mine.session) {
			t.Fatalf("session id sent to another user: %s", raw)
		}
		mine.conn.Close()
		if _, got := next(); len(got) != 0 {
			t.Fatalf("cursor stayed after its owner left: %+v", got)
		}
	})

	t.Run("empty text and the size limit", func(t *testing.T) {
		doc := newDocument(t, alice, "")
		url := gwA + "/document/" + doc
		c := join(t, gwA, wsA, doc, alice)
		defer c.conn.Close()
		version := func(v int) response {
			return want(t, call(t, "GET", fmt.Sprintf("%s/version/%d", url, v), alice.token, nil), 200)
		}
		want(t, c.send(t, "e1", 0, ot.Op{Insert: "x"}), 200)
		want(t, call(t, "PUT", url, alice.token, map[string]any{"content": "", "base_version": 1}), 200)
		want(t, c.send(t, "e2", 2, ot.Op{Insert: "y"}), 200)
		c.until(t, 3)
		if c.text != "y" {
			t.Fatal(c.text)
		}
		for v, text := range []string{"", "x", "", "y"} {
			if got := version(v); got.body.Content != text || got.body.Timestamp == "" {
				t.Fatalf("version %d: %s", v, got.text)
			}
		}
		big := strings.Repeat("a", 180_001)
		want(t, call(t, "POST", gwA+"/document/create", alice.token, map[string]string{"content": big}), 400)
		want(t, call(t, "PUT", url, alice.token, map[string]any{"content": big, "base_version": 3}), 400)
		want(t, c.send(t, "e3", 3, ot.Op{Insert: big}), 400)
		want(t, c.send(t, "e4", 3, ot.Op{Insert: big[:179_000]}), 200)
	})

	t.Run("every version can be restored", func(t *testing.T) {
		doc := newDocument(t, alice, "0")
		c := join(t, gwA, wsA, doc, alice)
		defer c.conn.Close()
		history := []string{"0"}
		r := rand.New(rand.NewSource(3))
		for i := 0; i < 2*store.SnapshotEvery+15; i++ {
			op := ot.Op{Pos: r.Intn(len(c.text) + 1), Insert: fmt.Sprint(i % 10)}
			if i%4 == 3 && len(c.text) > 2 {
				op = ot.Op{Pos: r.Intn(len(c.text) - 2), Delete: 2}
			}
			want(t, c.send(t, fmt.Sprint("v", i), c.version, op), 200)
			c.until(t, c.version+1)
			history = append(history, c.text)
		}
		url := gwA + "/document/" + doc
		if got := want(t, call(t, "GET", url+"/version", alice.token, nil), 200); len(got.body.Versions) != len(history) {
			t.Fatalf("%d versions listed, want %d", len(got.body.Versions), len(history))
		}
		for v, text := range history {
			if got := want(t, call(t, "GET", fmt.Sprintf("%s/version/%d", url, v), alice.token, nil), 200); got.body.Content != text {
				t.Fatalf("version %d: %q, want %q", v, got.body.Content, text)
			}
		}
		want(t, call(t, "GET", url+"/version/9999", alice.token, nil), 404)
		want(t, call(t, "PUT", url, alice.token, map[string]any{"content": history[50], "base_version": c.version}), 200)
		if content(t, alice, doc).body.Content != history[50] {
			t.Fatal("restore failed")
		}
	})

	// Several people typing at once through both nodes, typing from stale text, resending and
	// reconnecting. Every insert must land exactly once and everyone must end with the same text.
	t.Run("concurrent typing converges", func(t *testing.T) {
		const writers, edits = 6, 40
		doc := shared(t, strings.Repeat(".", 60))
		var clients []*client
		for i := 0; i < writers; i++ {
			gw, ws, u := gwA, wsA, alice
			if i%2 == 1 {
				gw, ws, u = gwB, wsB, bob
			}
			clients = append(clients, join(t, gw, ws, doc, u))
		}
		var wg sync.WaitGroup
		for i, c := range clients {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r := rand.New(rand.NewSource(int64(i)))
				for n := 0; n < edits; n++ {
					text := []rune(c.text)
					var dots, gaps []int // gaps: between tokens, so inserts never split one
					for p, ch := range text {
						if ch == '.' {
							dots, gaps = append(dots, p), append(gaps, p)
						}
						if ch == ']' {
							gaps = append(gaps, p+1)
						}
					}
					gaps = append(gaps, 0)
					op := ot.Op{Pos: gaps[r.Intn(len(gaps))], Insert: fmt.Sprintf("[%d-%d]", i, n)}
					if n%8 == 7 && len(dots) > 0 { // deletes only remove filler
						want(t, c.send(t, fmt.Sprintf("d%d-%d", i, n), c.version, ot.Op{Pos: dots[r.Intn(len(dots))], Delete: 1}), 200)
					}
					id := fmt.Sprintf("%d-%d", i, n)
					got := want(t, c.send(t, id, c.version, op), 200)
					if n%5 == 0 { // as if the reply was lost
						if again := c.send(t, id, c.version, op); again.code != 200 || again.body.Version != got.body.Version {
							t.Errorf("resend: %d %s", again.code, again.text)
						}
					}
					switch {
					case n%13 == 12: // drop the socket and resume
						c.conn.Close()
						c.connect(t)
					case n%3 == 0: // otherwise keep typing from stale text
						c.until(t, got.body.Version)
					}
				}
			}()
		}
		wg.Wait()
		if t.Failed() {
			return
		}
		final := content(t, alice, doc).body
		for i, c := range clients {
			c.until(t, final.Version)
			c.conn.Close()
			if c.text != final.Content {
				t.Fatalf("client %d diverged:\n%q\n%q", i, c.text, final.Content)
			}
			for n := 0; n < edits; n++ {
				if got := strings.Count(final.Content, fmt.Sprintf("[%d-%d]", i, n)); got != 1 {
					t.Fatalf("insert %d-%d appears %d times", i, n, got)
				}
			}
		}
		t.Logf("%d writers, %d versions, %d characters", writers, final.Version, len(final.Content))
	})

	t.Run("state survives restarting both nodes", func(t *testing.T) {
		doc := newDocument(t, alice, "kept")
		c := join(t, gwA, wsA, doc, alice)
		want(t, c.send(t, "r1", 0, ot.Op{Insert: "1 "}), 200)
		c.until(t, 1)
		a.stop(syscall.SIGTERM)
		b.stop(syscall.SIGTERM)
		c.conn.Close()
		a.start(t)
		b.start(t)
		if got := content(t, alice, doc).body; got.Version != 1 || got.Content != "1 kept" {
			t.Fatalf("%+v", got)
		}
		want(t, c.send(t, "r2", 1, ot.Op{Insert: "2 "}), 200) // the session survived too
		c.connect(t)
		defer c.conn.Close()
		c.until(t, 2)
	})

	// gRPC backs off for up to two minutes by default; a gateway must notice a returning node quickly.
	t.Run("a node that was away is used again promptly", func(t *testing.T) {
		doc := newDocument(t, alice, "")
		join(t, gwA, wsA, doc, alice).conn.Close()
		a.stop(syscall.SIGTERM)
		for down := time.Now(); time.Since(down) < 30*time.Second; time.Sleep(time.Second) {
			r := want(t, call(t, "POST", gwA+"/document/join/"+doc, alice.token, nil), 503)
			if strings.Contains(r.text, "127.0.0.1") {
				t.Fatalf("internal address shown to the caller: %s", r.text)
			}
		}
		a.start(t)
		back := time.Now()
		for call(t, "POST", gwA+"/document/join/"+doc, alice.token, nil).code != 200 {
			if time.Since(back) > 6*time.Second {
				t.Fatal("gateway still cannot reach a node that has been back for 6 s")
			}
			time.Sleep(200 * time.Millisecond)
		}
	})

	t.Run("a gateway moves to another node when one is lost", func(t *testing.T) {
		doc := newDocument(t, alice, "")
		want(t, call(t, "POST", gwC+"/document/join/"+doc, alice.token, nil), 200)
		a.stop(syscall.SIGTERM)
		defer a.start(t)
		for lost := time.Now(); call(t, "POST", gwC+"/document/join/"+doc, alice.token, nil).code != 200; time.Sleep(200 * time.Millisecond) {
			if time.Since(lost) > 6*time.Second {
				t.Fatal("gateway did not move to the second node")
			}
		}
	})

	t.Run("ownership fails over", func(t *testing.T) {
		doc := newDocument(t, alice, "")
		onA, onB := join(t, gwA, wsA, doc, alice), join(t, gwB, wsB, doc, alice)
		onA.conn.Close()
		defer onB.conn.Close()
		want(t, onA.send(t, "f1", 0, ot.Op{Insert: "a"}), 200)
		first := lease(t, doc)
		if first.Owner != nodeA {
			t.Fatalf("owner %+v", first)
		}

		// crash: writes are refused until the lease runs out, then another node takes over
		a.stop(syscall.SIGKILL)
		want(t, onB.send(t, "f2", 1, ot.Op{Insert: "b"}), 503)
		start := time.Now()
		for r := onB.send(t, "f2", 1, ot.Op{Insert: "b"}); r.code != 200; r = onB.send(t, "f2", 1, ot.Op{Insert: "b"}) {
			want(t, r, 503)
			if time.Since(start) > 3*leaseTTL {
				t.Fatal("no takeover")
			}
			time.Sleep(200 * time.Millisecond)
		}
		second := lease(t, doc)
		if second.Owner != nodeB || second.Token <= first.Token {
			t.Fatalf("after crash: %+v", second)
		}
		t.Logf("crash takeover after %v (lease %v)", time.Since(start).Round(100*time.Millisecond), leaseTTL)
		a.start(t)

		// clean shutdown: the lease is handed back, so there is no wait
		b.stop(syscall.SIGTERM)
		start = time.Now()
		want(t, onA.send(t, "f3", 2, ot.Op{Insert: "c"}), 200)
		if took := time.Since(start); took > leaseTTL/2 {
			t.Fatalf("handoff waited %v", took)
		}
		b.start(t)
		third := lease(t, doc)

		// a request to a frozen owner gives up at its deadline instead of hanging, and a resend succeeds
		a.cmd.Process.Signal(syscall.SIGCONT)
		onA.doc = newDocument(t, alice, "")
		frozen := join(t, gwA, wsA, onA.doc, alice)
		frozen.conn.Close()
		want(t, frozen.send(t, "g1", 0, ot.Op{Insert: "a"}), 200) // node A owns it
		a.cmd.Process.Signal(syscall.SIGSTOP)
		viaB := *frozen
		viaB.gw = gwB
		start = time.Now()
		want(t, viaB.send(t, "g2", 1, ot.Op{Insert: "b"}), 504)
		for viaB.send(t, "g2", 1, ot.Op{Insert: "b"}).code != 200 {
			if time.Since(start) > 5*leaseTTL {
				t.Fatal("never recovered from a frozen owner")
			}
		}
		a.cmd.Process.Signal(syscall.SIGCONT)
		time.Sleep(time.Second) // let A work through what queued up while it was frozen
		if got := content(t, alice, frozen.doc).body; got.Version != 2 || got.Content != "ba" {
			t.Fatalf("resend not applied exactly once: %+v", got)
		}
		onA.doc = doc

		// a frozen owner (long GC pause, VM stall) loses the document and cannot write on waking
		a.cmd.Process.Signal(syscall.SIGSTOP)
		defer a.cmd.Process.Signal(syscall.SIGCONT)
		time.Sleep(leaseTTL + 500*time.Millisecond)
		want(t, onB.send(t, "f4", 3, ot.Op{Insert: "d"}), 200)
		a.cmd.Process.Signal(syscall.SIGCONT)
		want(t, onA.send(t, "f5", 4, ot.Op{Insert: "e"}), 200) // forwarded to the new owner
		fourth := lease(t, doc)
		if fourth.Owner != nodeB || fourth.Token <= third.Token {
			t.Fatalf("after freeze: %+v", fourth)
		}
		if got := content(t, alice, doc).body; got.Version != 5 || got.Content != "edcba" {
			t.Fatalf("%+v", got)
		}
	})

	t.Run("delete", func(t *testing.T) {
		doc := newDocument(t, alice, "x")
		c := join(t, gwA, wsA, doc, alice)
		want(t, c.send(t, "x1", 0, ot.Op{Insert: "y"}), 200)
		want(t, call(t, "DELETE", gwA+"/document/"+doc, alice.token, nil), 200)
		want(t, c.send(t, "x2", 1, ot.Op{Insert: "z"}), 404)
		closedByServer(t, c.conn)
		out, err := db.Query(context.Background(), &dynamodb.QueryInput{
			TableName: aws.String("doc_log"), KeyConditionExpression: aws.String("document_id = :d"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":d": &types.AttributeValueMemberS{Value: doc}},
		})
		if err != nil || out.Count != 0 {
			t.Fatalf("log kept after delete: %v %v", out, err)
		}
	})
}
