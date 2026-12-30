package model

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

var (
	ErrNotFound   = errors.New("user not found")
	ErrEmailTaken = errors.New("email is already registered")
)

type User struct {
	UserID   string `dynamodbav:"user_id"`
	Email    string `dynamodbav:"email"`
	Password string `dynamodbav:"password"`
	UserName string `dynamodbav:"username"`
}

type UserModel struct {
	DynamoDB  *dynamodb.Client
	TableName string
}

func (m *UserModel) CreateUser(ctx context.Context, user *User) error {
	av, err := attributevalue.MarshalMap(user)

	if err != nil {
		return fmt.Errorf("failed to create new User %w", err)
	}

	input := &dynamodb.PutItemInput{
		Item:                av,
		TableName:           &m.TableName,
		ConditionExpression: aws.String("attribute_not_exists(email)"), // otherwise this overwrites the account
	}

	_, err = m.DynamoDB.PutItem(ctx, input)

	var taken *types.ConditionalCheckFailedException
	if errors.As(err, &taken) {
		return ErrEmailTaken
	}
	if err != nil {
		return fmt.Errorf("failed to put item: %w", err)
	}

	return nil
}

func (m *UserModel) GetUserByEmail(ctx context.Context, email string) (*User, error) {
	input := &dynamodb.GetItemInput{
		TableName: &m.TableName,
		Key: map[string]types.AttributeValue{
			"email": &types.AttributeValueMemberS{Value: email},
		},
	}

	result, err := m.DynamoDB.GetItem(ctx, input)

	if err != nil {
		return nil, fmt.Errorf("failed to scan items: %w", err)
	}

	if result.Item == nil {
		return nil, ErrNotFound
	}

	var user User

	err = attributevalue.UnmarshalMap(result.Item, &user)

	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal user : %w", err)
	}

	return &user, nil
}
