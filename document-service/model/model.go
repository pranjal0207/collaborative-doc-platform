package model

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// MaxContent keeps items under DynamoDB's 400 KB: a log entry can hold the text and the insert that made it.
const MaxContent = 180_000

// LogTable holds one item per committed edit, keyed (document_id, version).
const LogTable = "doc_log"

var (
	ErrNotFound  = errors.New("document not found")
	ErrForbidden = errors.New("not allowed for this user")
)

type DocumentModel struct {
	DynamoDB  *dynamodb.Client
	TableName string
}

// Document is the one definition of a docs item, shared with collaboration-service.
// This service creates, shares and deletes it; only collaboration-service changes Content and Version.
type Document struct {
	DocumentID    string   `dynamodbav:"document_id"`
	Title         string   `dynamodbav:"title"`
	Content       string   `dynamodbav:"content"`
	Author        string   `dynamodbav:"author"`
	Collaborators []string `dynamodbav:"collaborators,stringset,omitempty"`
	Version       uint64   `dynamodbav:"version"`
	Timestamp     string   `dynamodbav:"timestamp"`
}

// CanEdit reports whether userID may read and edit the document.
func (d *Document) CanEdit(userID string) bool {
	return userID != "" && (d.Author == userID || slices.Contains(d.Collaborators, userID))
}

func key(documentID string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{"document_id": &types.AttributeValueMemberS{Value: documentID}}
}

func (d *DocumentModel) CreateDocument(ctx context.Context, document *Document) error {
	av, err := attributevalue.MarshalMap(document)
	if err != nil {
		return fmt.Errorf("failed to create new document %w", err)
	}

	if _, err = d.DynamoDB.PutItem(ctx, &dynamodb.PutItemInput{Item: av, TableName: &d.TableName}); err != nil {
		return fmt.Errorf("failed to put item: %w", err)
	}
	return nil
}

// GetDocumentByID returns ErrNotFound for a missing document.
func (d *DocumentModel) GetDocumentByID(ctx context.Context, documentID string) (*Document, error) {
	result, err := d.DynamoDB.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      &d.TableName,
		Key:            key(documentID),
		ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get item: %w", err)
	}
	if result.Item == nil {
		return nil, ErrNotFound
	}

	var document Document
	if err := attributevalue.UnmarshalMap(result.Item, &document); err != nil {
		return nil, fmt.Errorf("failed to unmarshal document: %w", err)
	}
	return &document, nil
}

// Share adds or removes a collaborator. Only the author may.
func (d *DocumentModel) Share(ctx context.Context, documentID, requesterID, userID string, remove bool) ([]string, error) {
	action := "ADD"
	if remove {
		action = "DELETE"
	}
	out, err := d.DynamoDB.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:           &d.TableName,
		Key:                 key(documentID),
		UpdateExpression:    aws.String(action + " collaborators :u"),
		ConditionExpression: aws.String("author = :r"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":u": &types.AttributeValueMemberSS{Value: []string{userID}},
			":r": &types.AttributeValueMemberS{Value: requesterID},
		},
		ReturnValues: types.ReturnValueAllNew,
	})
	var failed *types.ConditionalCheckFailedException
	if errors.As(err, &failed) {
		return nil, ErrForbidden
	}
	if err != nil {
		return nil, fmt.Errorf("failed to share document: %w", err)
	}
	var document Document
	if err := attributevalue.UnmarshalMap(out.Attributes, &document); err != nil {
		return nil, fmt.Errorf("failed to unmarshal document: %w", err)
	}
	return document.Collaborators, nil
}

// Delete removes the document and then its edit log. Only the author may.
func (d *DocumentModel) Delete(ctx context.Context, documentID, requesterID string) error {
	doc, err := d.GetDocumentByID(ctx, documentID)
	if err != nil {
		return err
	}
	if doc.Author != requesterID {
		return ErrForbidden
	}
	// The document goes first: after this no further commit can succeed, so the log stops growing.
	if _, err := d.DynamoDB.DeleteItem(ctx, &dynamodb.DeleteItemInput{TableName: &d.TableName, Key: key(documentID)}); err != nil {
		return fmt.Errorf("failed to delete item: %w", err)
	}
	// A retry would get "not found", so the cleanup must not stop when the request does.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	pages := dynamodb.NewQueryPaginator(d.DynamoDB, &dynamodb.QueryInput{
		TableName:                 aws.String(LogTable),
		KeyConditionExpression:    aws.String("document_id = :d"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":d": &types.AttributeValueMemberS{Value: documentID}},
		ProjectionExpression:      aws.String("document_id, #v"),
		ConsistentRead:            aws.Bool(true),
		ExpressionAttributeNames:  map[string]string{"#v": "version"},
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("document deleted, but listing its log failed: %w", err)
		}
		for _, item := range page.Items {
			if _, err := d.DynamoDB.DeleteItem(ctx, &dynamodb.DeleteItemInput{TableName: aws.String(LogTable), Key: item}); err != nil {
				return fmt.Errorf("document deleted, but deleting its log failed: %w", err)
			}
		}
	}
	return nil
}

// Versions lists every version of a document: they are numbered 0..current without gaps.
func (d *Document) Versions() []string {
	out := make([]string, 0, d.Version+1)
	for v := uint64(0); v <= d.Version; v++ {
		out = append(out, strconv.FormatUint(v, 10))
	}
	return out
}
