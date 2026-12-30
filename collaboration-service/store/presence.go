package store

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

const PresenceTable = "doc_presence" // key: document_id, session_id

// Presence is where one open tab's cursor was, at a version of the document.
type Presence struct {
	DocumentID string `dynamodbav:"document_id" json:"-"`
	SessionID  string `dynamodbav:"session_id" json:"-"` // never sent out: it opens that tab's socket
	UserID     string `dynamodbav:"user_id" json:"user_id"`
	Name       string `dynamodbav:"name" json:"name"`
	Pos        int    `dynamodbav:"pos" json:"pos"` // code points
	Version    uint64 `dynamodbav:"version" json:"version"`
	Expires    int64  `dynamodbav:"expires" json:"-"` // unix seconds; also usable as the table's TTL attribute
}

func (s *Store) PutPresence(ctx context.Context, p Presence) error {
	return s.put(ctx, PresenceTable, p)
}

func (s *Store) DeletePresence(ctx context.Context, documentID, sessionID string) error {
	_, err := s.DB.DeleteItem(ctx, &dynamodb.DeleteItemInput{
		TableName: aws.String(PresenceTable),
		Key:       map[string]types.AttributeValue{"document_id": str(documentID), "session_id": str(sessionID)},
	})
	return err
}

// Others lists the unexpired cursors in a document apart from one session's own.
// shortcut: one page of results (1 MB, thousands of tabs), paginate if a document ever has that many.
func (s *Store) Others(ctx context.Context, documentID, sessionID string) ([]Presence, error) {
	out, err := s.DB.Query(ctx, &dynamodb.QueryInput{
		TableName:                 aws.String(PresenceTable),
		KeyConditionExpression:    aws.String("document_id = :d"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":d": str(documentID)},
	})
	if err != nil {
		return nil, err
	}
	var all []Presence
	if err := attributevalue.UnmarshalListOfMaps(out.Items, &all); err != nil {
		return nil, err
	}
	others := []Presence{} // not nil: an empty list must reach the browser as []
	for _, p := range all {
		if p.SessionID != sessionID && p.Expires > s.Now().Unix() {
			others = append(others, p)
		}
	}
	return others, nil
}
