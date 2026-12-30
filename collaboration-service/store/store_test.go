package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	docs "pranjal0207/collaborative-doc-platform/document-service/model"

	"pranjal0207/collaborative-doc-platform/collaboration-service/ot"
	"pranjal0207/collaborative-doc-platform/collaboration-service/utils"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"
)

// local returns a store on a local DynamoDB; these tests never run against real AWS.
func local(t *testing.T) *Store {
	endpoint := os.Getenv("AWS_ENDPOINT_URL")
	if !strings.Contains(endpoint, "127.0.0.1") && !strings.Contains(endpoint, "localhost") {
		t.Skip("set AWS_ENDPOINT_URL to a local DynamoDB")
	}
	db, err := utils.DynamoDBInstance()
	if err != nil {
		t.Fatal(err)
	}
	if err := CreateTables(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	return New(db)
}

func newDoc(t *testing.T, s *Store, content string) *docs.Document {
	doc := &docs.Document{DocumentID: uuid.NewString(), Author: "u1", Content: content}
	if err := s.Docs.CreateDocument(context.Background(), doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func read(t *testing.T, s *Store, id string) *docs.Document {
	doc, err := s.Docs.GetDocumentByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func acquire(t *testing.T, s *Store, id, node string) Lease {
	lease, err := s.Acquire(context.Background(), id, node, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return lease
}

func insert(text string) Entry {
	return Entry{UserID: "u1", Ops: []ot.Op{{Insert: text}}}
}

// A node whose clock runs an hour fast takes a lease its owner still believes it holds.
// The token, not either clock, decides who can commit.
func TestSkewedClockCannotCauseDoubleWrite(t *testing.T) {
	ctx := context.Background()
	a := local(t)
	b := New(a.DB)
	b.Now = func() time.Time { return time.Now().Add(time.Hour) }
	doc := newDoc(t, a, "")

	leaseA := acquire(t, a, doc.DocumentID, "A")
	leaseB := acquire(t, b, doc.DocumentID, "B")
	if leaseB.Owner != "B" || leaseB.Token <= leaseA.Token {
		t.Fatalf("B did not take over: %+v after %+v", leaseB, leaseA)
	}
	if err := a.Commit(ctx, doc, insert("stale"), "stale", leaseA.Token); !errors.Is(err, ErrStale) {
		t.Fatalf("old owner committed: %v", err)
	}
	if err := b.Commit(ctx, doc, insert("new"), "new", leaseB.Token); err != nil {
		t.Fatal(err)
	}
	if got := read(t, a, doc.DocumentID); got.Content != "new" || got.Version != 1 {
		t.Fatalf("%+v", got)
	}
}

func TestOnlyOneWriterPerVersion(t *testing.T) {
	ctx := context.Background()
	s := local(t)
	doc := newDoc(t, s, "")
	token := acquire(t, s, doc.DocumentID, "A").Token

	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := s.Commit(ctx, doc, insert("x"), "x", token) // all based on version 0
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				won++
			} else if !errors.Is(err, ErrStale) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if won != 1 {
		t.Fatalf("%d writers won version 1", won)
	}
}

func TestOnlyOneNodeGetsAFreeLease(t *testing.T) {
	s := local(t)
	doc := newDoc(t, s, "")
	owners := make(chan string, 16)
	for i := 0; i < cap(owners); i++ {
		go func() {
			lease, err := s.Acquire(context.Background(), doc.DocumentID, fmt.Sprint(i), 10*time.Second)
			if err != nil {
				t.Error(err)
			}
			owners <- lease.Owner
		}()
	}
	first := <-owners
	for i := 1; i < cap(owners); i++ {
		if owner := <-owners; owner != first {
			t.Fatalf("two owners: %s and %s", first, owner)
		}
	}
}

func TestDeletedAndPreVersionRows(t *testing.T) {
	ctx := context.Background()
	s := local(t)

	doc := newDoc(t, s, "")
	token := acquire(t, s, doc.DocumentID, "A").Token
	if err := s.Docs.Delete(ctx, doc.DocumentID, "u1"); err != nil {
		t.Fatal(err)
	}
	if err := s.Commit(ctx, doc, insert("x"), "x", token); !errors.Is(err, ErrStale) {
		t.Fatalf("commit brought a deleted document back: %v", err)
	}

	// A row written by the old code has no version attribute.
	id := uuid.NewString()
	_, err := s.DB.PutItem(ctx, &dynamodb.PutItemInput{TableName: aws.String("docs"), Item: map[string]types.AttributeValue{
		"document_id": str(id), "author": str("u1"), "content": str("old text"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	legacy := read(t, s, id)
	if err := s.Commit(ctx, legacy, insert("x "), "x old text", acquire(t, s, id, "A").Token); err != nil {
		t.Fatal(err)
	}
	if before, _, err := s.ContentAt(ctx, read(t, s, id), 0); err != nil || before != "old text" {
		t.Fatalf("starting text not restorable: %q %v", before, err)
	}
}
