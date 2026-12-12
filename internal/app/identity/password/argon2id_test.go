package password

import (
	"strings"
	"testing"
)

func TestHashAndVerify(t *testing.T) {
	hasher, err := New(Parameters{Memory: 8 * 1024, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32})
	if err != nil {
		t.Fatalf("create hasher: %v", err)
	}
	password := []byte("correct horse battery staple")
	encoded, err := hasher.Hash(password)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	if !strings.HasPrefix(encoded, "argon2id$v=19$m=8192,t=1,p=1$") {
		t.Fatalf("hash has unexpected versioned format: %q", encoded)
	}
	if !hasher.Verify(password, encoded) {
		t.Fatal("correct password did not verify")
	}
	if hasher.Verify([]byte("incorrect password"), encoded) {
		t.Fatal("incorrect password verified")
	}
	second, err := hasher.Hash(password)
	if err != nil {
		t.Fatalf("hash password a second time: %v", err)
	}
	if encoded == second {
		t.Fatal("independent hashes reused the same salt")
	}
}

func TestVerifyRejectsMalformedOrExpensiveStoredParameters(t *testing.T) {
	hasher, err := New(Parameters{Memory: 8 * 1024, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32})
	if err != nil {
		t.Fatalf("create hasher: %v", err)
	}
	for _, encoded := range []string{
		"not-a-password-hash",
		"argon2id$v=19$m=131073,t=3,p=1$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		"argon2id$v=19$m=8192,t=1,p=257$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
	} {
		if hasher.Verify([]byte("some password"), encoded) {
			t.Errorf("malformed hash verified: %q", encoded)
		}
	}
}

func TestNewAndHashRejectInvalidSettings(t *testing.T) {
	if _, err := New(Parameters{Memory: 1, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32}); err == nil {
		t.Fatal("New accepted insufficient memory")
	}
	hasher, err := New(Parameters{Memory: 8 * 1024, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32})
	if err != nil {
		t.Fatalf("create hasher: %v", err)
	}
	if _, err := hasher.Hash(make([]byte, maximumPasswordLength+1)); err == nil {
		t.Fatal("Hash accepted an oversized password")
	}
}
