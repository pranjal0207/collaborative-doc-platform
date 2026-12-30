// Command createtables creates the DynamoDB tables (set AWS_ENDPOINT_URL for a local DynamoDB).
package main

import (
	"context"
	"log"

	"pranjal0207/collaborative-doc-platform/collaboration-service/store"
	"pranjal0207/collaborative-doc-platform/collaboration-service/utils"
)

func main() {
	db, err := utils.DynamoDBInstance()
	if err == nil {
		err = store.CreateTables(context.Background(), db)
	}
	if err != nil {
		log.Fatal(err)
	}
}
