package keychain

import (
	"errors"
	"testing"
)

func TestCloudCredentialsRoundTrip(t *testing.T) {
	store := NewMemoryStore()

	if HasCloudCredentials(store, "r2") {
		t.Fatal("expected no credentials initially")
	}
	if _, err := LoadCloudCredentials(store, "r2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	want := CloudCredentials{
		AccessKeyID:     "AKIA_TEST_123",
		SecretAccessKey: "SECRET_TEST_456",
	}
	if err := SaveCloudCredentials(store, "r2", want); err != nil {
		t.Fatalf("SaveCloudCredentials failed: %v", err)
	}
	if !HasCloudCredentials(store, "r2") {
		t.Fatal("expected HasCloudCredentials=true after save")
	}

	got, err := LoadCloudCredentials(store, "r2")
	if err != nil {
		t.Fatalf("LoadCloudCredentials failed: %v", err)
	}
	if got.AccessKeyID != want.AccessKeyID || got.SecretAccessKey != want.SecretAccessKey {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	if err := DeleteCloudCredentials(store, "r2"); err != nil {
		t.Fatalf("DeleteCloudCredentials failed: %v", err)
	}
	if HasCloudCredentials(store, "r2") {
		t.Fatal("expected credentials deleted")
	}
}

func TestSaveCloudCredentialsRejectsEmpty(t *testing.T) {
	store := NewMemoryStore()
	if err := SaveCloudCredentials(store, "", CloudCredentials{AccessKeyID: "only"}); err == nil {
		t.Fatal("expected error when secret is empty")
	}
}
