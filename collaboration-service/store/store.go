// Package store is everything collaboration nodes share. DynamoDB is the only arbiter:
// a node's own memory is never trusted for content, version, session or ownership.
package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	docs "pranjal0207/collaborative-doc-platform/document-service/model"

	"pranjal0207/collaborative-doc-platform/collaboration-service/ot"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

const (
	SessionTable = "doc_sessions" // key: session_id
	LeaseTable   = "doc_leases"   // key: document_id

	// A full copy of the text is logged every SnapshotEvery versions; restore replays the edits in between.
	SnapshotEvery = 100
)

var (
	ErrStale     = errors.New("document or lease changed underneath this commit")
	ErrNoVersion = errors.New("version not available")
	ErrNoSession = errors.New("session is unknown or has expired")
)

// Entry is one committed edit. Content is set on snapshots and whole-document replaces.
// shortcut: the log is never deleted while the document lives, compact it when storage matters.
type Entry struct {
	DocumentID string  `dynamodbav:"document_id" json:"-"`
	Version    uint64  `dynamodbav:"version" json:"version"`
	UserID     string  `dynamodbav:"user_id" json:"user_id"`
	OpID       string  `dynamodbav:"op_id,omitempty" json:"op_id,omitempty"`
	Ops        []ot.Op `dynamodbav:"ops,omitempty" json:"ops,omitempty"`
	Replace    bool    `dynamodbav:"replace,omitempty" json:"replace,omitempty"`
	Content    *string `dynamodbav:"content,omitempty" json:"content,omitempty"`
	At         string  `dynamodbav:"at" json:"at"` // commit time, RFC 3339
}

type Session struct {
	SessionID  string `dynamodbav:"session_id"`
	DocumentID string `dynamodbav:"document_id"`
	UserID     string `dynamodbav:"user_id"`
	Expires    int64  `dynamodbav:"expires"` // unix seconds; also usable as the table's TTL attribute
}

// Lease says which node may commit to a document. Token rises on every change of hands.
type Lease struct {
	DocumentID string `dynamodbav:"document_id"`
	Owner      string `dynamodbav:"owner"`
	Token      uint64 `dynamodbav:"token"`
	Expires    int64  `dynamodbav:"expires"` // unix milliseconds
}

type Store struct {
	DB   *dynamodb.Client
	Docs *docs.DocumentModel
	Now  func() time.Time // replaced in tests to skew a node's clock
}

func New(db *dynamodb.Client) *Store {
	return &Store{DB: db, Docs: &docs.DocumentModel{DynamoDB: db, TableName: "docs"}, Now: time.Now}
}

func str(v string) types.AttributeValue { return &types.AttributeValueMemberS{Value: v} }
func num(v uint64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatUint(v, 10)}
}

func (s *Store) get(ctx context.Context, table, keyName, key string, out any) (bool, error) {
	res, err := s.DB.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      &table,
		Key:            map[string]types.AttributeValue{keyName: str(key)},
		ConsistentRead: aws.Bool(true),
	})
	if err != nil || res.Item == nil {
		return false, err
	}
	return true, attributevalue.UnmarshalMap(res.Item, out)
}

func (s *Store) put(ctx context.Context, table string, item any) error {
	av, err := attributevalue.MarshalMap(item)
	if err != nil {
		return err
	}
	_, err = s.DB.PutItem(ctx, &dynamodb.PutItemInput{TableName: &table, Item: av})
	return err
}

func (s *Store) PutSession(ctx context.Context, session Session) error {
	return s.put(ctx, SessionTable, session)
}

func (s *Store) Session(ctx context.Context, id string) (Session, error) {
	var session Session
	if id == "" {
		return session, ErrNoSession
	}
	found, err := s.get(ctx, SessionTable, "session_id", id, &session)
	if err == nil && (!found || session.Expires <= s.Now().Unix()) {
		err = ErrNoSession
	}
	return session, err
}

func (s *Store) DeleteSession(ctx context.Context, id string) error {
	_, err := s.DB.DeleteItem(ctx, &dynamodb.DeleteItemInput{
		TableName: aws.String(SessionTable),
		Key:       map[string]types.AttributeValue{"session_id": str(id)},
	})
	return err
}

// Acquire returns the document's live lease, first taking it (or renewing it) for node when allowed.
// Callers compare Owner with their own address.
func (s *Store) Acquire(ctx context.Context, documentID, node string, ttl time.Duration) (Lease, error) {
	for attempt := 0; attempt < 5; attempt++ {
		var old Lease
		found, err := s.get(ctx, LeaseTable, "document_id", documentID, &old)
		if err != nil {
			return Lease{}, fmt.Errorf("read lease: %w", err)
		}
		now := s.Now()
		live := found && old.Expires > now.UnixMilli()
		if live && (old.Owner != node || old.Expires-now.UnixMilli() > ttl.Milliseconds()/2) {
			return old, nil
		}
		next := Lease{DocumentID: documentID, Owner: node, Token: old.Token, Expires: now.Add(ttl).UnixMilli()}
		if !live {
			next.Token++ // a new grant fences every earlier one
		}
		av, err := attributevalue.MarshalMap(next)
		if err != nil {
			return Lease{}, err
		}
		in := &dynamodb.PutItemInput{TableName: aws.String(LeaseTable), Item: av, ConditionExpression: aws.String("attribute_not_exists(document_id)")}
		if found {
			in.ConditionExpression = aws.String("#t = :t AND #e = :e")
			in.ExpressionAttributeNames = map[string]string{"#t": "token", "#e": "expires"}
			in.ExpressionAttributeValues = map[string]types.AttributeValue{":t": num(old.Token), ":e": num(uint64(old.Expires))}
		}
		_, err = s.DB.PutItem(ctx, in)
		var lost *types.ConditionalCheckFailedException
		if errors.As(err, &lost) {
			continue
		}
		if err != nil {
			return Lease{}, fmt.Errorf("write lease: %w", err)
		}
		return next, nil
	}
	return Lease{}, ErrStale
}

// Release expires a lease this node holds so the next owner need not wait it out.
func (s *Store) Release(ctx context.Context, documentID, node string) error {
	_, err := s.DB.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:                 aws.String(LeaseTable),
		Key:                       map[string]types.AttributeValue{"document_id": str(documentID)},
		UpdateExpression:          aws.String("SET #e = :zero"),
		ConditionExpression:       aws.String("#o = :o"),
		ExpressionAttributeNames:  map[string]string{"#e": "expires", "#o": "owner"},
		ExpressionAttributeValues: map[string]types.AttributeValue{":zero": num(0), ":o": str(node)},
	})
	var notOurs *types.ConditionalCheckFailedException
	if errors.As(err, &notOurs) {
		return nil
	}
	return err
}

// Commit writes content as version doc.Version+1 and logs entry, in one transaction that fails
// with ErrStale unless the document is still at doc.Version and the lease token is still current.
func (s *Store) Commit(ctx context.Context, doc *docs.Document, entry Entry, content string, token uint64) error {
	entry.DocumentID, entry.Version = doc.DocumentID, doc.Version+1
	entry.At = s.Now().Format(time.RFC3339)
	if entry.Replace || entry.Version%SnapshotEvery == 0 {
		entry.Content = &content
	}
	condition := "attribute_exists(document_id) AND #v = :cur"
	if doc.Version == 0 { // rows written before versions existed have no attribute
		condition = "attribute_exists(document_id) AND (attribute_not_exists(#v) OR #v = :cur)"
	}
	items := []types.TransactWriteItem{
		{Update: &types.Update{
			TableName:                &s.Docs.TableName,
			Key:                      map[string]types.AttributeValue{"document_id": str(doc.DocumentID)},
			UpdateExpression:         aws.String("SET #c = :c, #v = :next, #t = :now"),
			ConditionExpression:      aws.String(condition),
			ExpressionAttributeNames: map[string]string{"#c": "content", "#v": "version", "#t": "timestamp"},
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":c": str(content), ":next": num(entry.Version), ":cur": num(doc.Version), ":now": str(entry.At),
			},
		}},
		{ConditionCheck: &types.ConditionCheck{
			TableName:                 aws.String(LeaseTable),
			Key:                       map[string]types.AttributeValue{"document_id": str(doc.DocumentID)},
			ConditionExpression:       aws.String("#t = :t"),
			ExpressionAttributeNames:  map[string]string{"#t": "token"},
			ExpressionAttributeValues: map[string]types.AttributeValue{":t": num(token)},
		}},
	}
	logged := []Entry{entry}
	if doc.Version == 0 { // keep the starting text restorable
		logged = append(logged, Entry{DocumentID: doc.DocumentID, UserID: doc.Author, Content: &doc.Content, At: doc.Timestamp})
	}
	for _, e := range logged {
		av, err := attributevalue.MarshalMap(e)
		if err != nil {
			return err
		}
		items = append(items, types.TransactWriteItem{Put: &types.Put{TableName: aws.String(docs.LogTable), Item: av}})
	}

	_, err := s.DB.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: items})
	var cancelled *types.TransactionCanceledException
	if errors.As(err, &cancelled) {
		for _, r := range cancelled.CancellationReasons {
			if code := aws.ToString(r.Code); code == "ConditionalCheckFailed" || code == "TransactionConflict" {
				return ErrStale
			}
		}
	}
	if err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

func (s *Store) logQuery(documentID, condition string, version uint64) *dynamodb.QueryInput {
	return &dynamodb.QueryInput{
		TableName:                 aws.String(docs.LogTable),
		KeyConditionExpression:    aws.String("document_id = :d AND #v " + condition + " :v"),
		ExpressionAttributeNames:  map[string]string{"#v": "version"},
		ExpressionAttributeValues: map[string]types.AttributeValue{":d": str(documentID), ":v": num(version)},
		ConsistentRead:            aws.Bool(true),
	}
}

// Log returns the edits committed after version, oldest first.
func (s *Store) Log(ctx context.Context, documentID string, after uint64) ([]Entry, error) {
	var out []Entry
	pages := dynamodb.NewQueryPaginator(s.DB, s.logQuery(documentID, ">", after))
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("read log: %w", err)
		}
		var entries []Entry
		if err := attributevalue.UnmarshalListOfMaps(page.Items, &entries); err != nil {
			return nil, err
		}
		out = append(out, entries...)
	}
	return out, nil
}

// ContentAt rebuilds the text of a version from the nearest snapshot at or before it, and says when
// that version was committed.
func (s *Store) ContentAt(ctx context.Context, doc *docs.Document, version uint64) (text, at string, err error) {
	if version == doc.Version {
		return doc.Content, doc.Timestamp, nil
	}
	if version > doc.Version {
		return "", "", ErrNoVersion
	}
	query := s.logQuery(doc.DocumentID, "<=", version)
	query.ScanIndexForward = aws.Bool(false)
	var since []Entry // newest first
	pages := dynamodb.NewQueryPaginator(s.DB, query)
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return "", "", fmt.Errorf("read log: %w", err)
		}
		var entries []Entry
		if err := attributevalue.UnmarshalListOfMaps(page.Items, &entries); err != nil {
			return "", "", err
		}
		for _, e := range entries {
			if e.Version == version {
				at = e.At
			}
			if e.Content == nil {
				since = append(since, e)
				continue
			}
			text = *e.Content
			for i := len(since) - 1; i >= 0; i-- {
				if text, err = ot.Apply(text, since[i].Ops); err != nil {
					return "", "", err
				}
			}
			return text, at, nil
		}
	}
	return "", "", ErrNoVersion
}
