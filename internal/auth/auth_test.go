package auth

import "testing"

func TestPasswordRoundTrip(t *testing.T) {
	hash, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	ok, err := VerifyPassword(hash, "correct horse battery staple")
	if err != nil || !ok {
		t.Fatalf("valid password rejected: %v", err)
	}
	ok, err = VerifyPassword(hash, "wrong password")
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("wrong password accepted")
	}
}

func TestPasswordMinimumLength(t *testing.T) {
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("expected an error for a short password")
	}
}

func TestTokenHashes(t *testing.T) {
	token, hash, prefix, err := NewAPIToken()
	if err != nil {
		t.Fatal(err)
	}
	if token == hash || len(hash) != 64 {
		t.Fatal("token must not equal its hash")
	}
	if prefix == "" || len(prefix) > len(token) {
		t.Fatal("invalid token prefix")
	}
	if HashToken(token) != hash {
		t.Fatal("token hash mismatch")
	}
}
