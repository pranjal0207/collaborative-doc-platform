package store

import (
	"context"
	"errors"

	docs "pranjal0207/collaborative-doc-platform/document-service/model"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// CreateTables makes every table the platform uses, skipping those that exist.
func CreateTables(ctx context.Context, db *dynamodb.Client) error {
	for _, t := range []struct {
		name, hash, sort string
		sortType         types.ScalarAttributeType
	}{
		{name: "doc_users", hash: "email"},
		{name: "docs", hash: "document_id"},
		{docs.LogTable, "document_id", "version", types.ScalarAttributeTypeN},
		{name: SessionTable, hash: "session_id"},
		{name: LeaseTable, hash: "document_id"},
		{PresenceTable, "document_id", "session_id", types.ScalarAttributeTypeS},
	} {
		in := &dynamodb.CreateTableInput{
			TableName:            aws.String(t.name),
			BillingMode:          types.BillingModePayPerRequest,
			AttributeDefinitions: []types.AttributeDefinition{{AttributeName: aws.String(t.hash), AttributeType: types.ScalarAttributeTypeS}},
			KeySchema:            []types.KeySchemaElement{{AttributeName: aws.String(t.hash), KeyType: types.KeyTypeHash}},
		}
		if t.sort != "" {
			in.AttributeDefinitions = append(in.AttributeDefinitions, types.AttributeDefinition{AttributeName: aws.String(t.sort), AttributeType: t.sortType})
			in.KeySchema = append(in.KeySchema, types.KeySchemaElement{AttributeName: aws.String(t.sort), KeyType: types.KeyTypeRange})
		}
		var exists *types.ResourceInUseException
		if _, err := db.CreateTable(ctx, in); err != nil && !errors.As(err, &exists) {
			return err
		}
	}
	return nil
}
