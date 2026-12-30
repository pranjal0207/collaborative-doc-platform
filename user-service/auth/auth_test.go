package auth

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestVerify(t *testing.T) {
	key := []byte("0123456789012345678901234567890123456789")
	good, _ := Sign(key, "u1", "u1@example.test", time.Hour)
	if id, email, err := Verify(key, good); err != nil || id != "u1" || email != "u1@example.test" {
		t.Fatalf("good token: %q %v", id, err)
	}
	expired, _ := Sign(key, "u1", "", -time.Minute)
	otherKey, _ := Sign([]byte("another-key-another-key-another-key"), "u1", "", time.Hour)
	unsigned, _ := jwt.NewWithClaims(jwt.SigningMethodNone, claims{UserID: "u1"}).SignedString(jwt.UnsafeAllowNoneSignatureType)
	for name, token := range map[string]string{"expired": expired, "wrong key": otherKey, "alg none": unsigned, "junk": "x.y.z", "empty": ""} {
		if _, _, err := Verify(key, token); err == nil {
			t.Errorf("accepted %s token", name)
		}
	}
}
