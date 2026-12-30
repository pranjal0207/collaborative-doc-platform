// Package auth signs and verifies login tokens. user-service signs, the gateway verifies.
package auth

import (
	"errors"
	"os"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type claims struct {
	UserID string `json:"user_id"`
	Email  string `json:"email"`
	jwt.RegisteredClaims
}

// Key reads the shared HS256 secret; services refuse to start without a real one.
func Key() ([]byte, error) {
	key := os.Getenv("JWT_SECRET")
	if len(key) < 32 {
		return nil, errors.New("JWT_SECRET must be set to at least 32 characters")
	}
	return []byte(key), nil
}

func Sign(key []byte, userID, email string, lifetime time.Duration) (string, error) {
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims{
		UserID:           userID,
		Email:            email,
		RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(time.Now().Add(lifetime))},
	}).SignedString(key)
}

// Verify returns the user a token was issued to: their id and email.
func Verify(key []byte, token string) (string, string, error) {
	var c claims
	_, err := jwt.ParseWithClaims(token, &c, func(*jwt.Token) (any, error) { return key, nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired())
	if err == nil && c.UserID == "" {
		err = errors.New("token has no user")
	}
	return c.UserID, c.Email, err
}
