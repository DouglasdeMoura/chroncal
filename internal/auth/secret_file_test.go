package auth

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolvePasswordReadsFileFirstLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("hunter2\r\nsecond line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cred := Credential{Username: "alice", PasswordFile: path}
	got, err := cred.ResolvePassword(t.Context())
	if err != nil {
		t.Fatalf("ResolvePassword() error = %v", err)
	}
	if got != "hunter2" {
		t.Errorf("ResolvePassword() = %q, want %q", got, "hunter2")
	}
}

func TestResolvePasswordReportsMissingFileWithoutContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing-secret")
	_, err := (Credential{PasswordFile: path}).ResolvePassword(t.Context())
	if err == nil {
		t.Fatal("ResolvePassword() returned no error for a missing file")
	}
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error = %q, want the file path in it", err)
	}
}

func TestResolvePasswordRejectsAnEmptyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty-secret")
	if err := os.WriteFile(path, []byte("\nsecond line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := (Credential{PasswordFile: path}).ResolvePassword(t.Context())
	if err == nil {
		t.Fatal("ResolvePassword() returned no error for an empty first line")
	}
}

func TestResolvePasswordRejectsMultipleSources(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, cred := range map[string]Credential{
		"password and file": {Password: "secret", PasswordFile: path},
		"command and file":  {PasswordCommand: "true", PasswordFile: path},
	} {
		if _, err := cred.ResolvePassword(t.Context()); !errors.Is(err, ErrPasswordSourceConflict) {
			t.Errorf("%s: ResolvePassword() error = %v, want ErrPasswordSourceConflict", name, err)
		}
		if err := cred.ValidatePasswordSources(); !errors.Is(err, ErrPasswordSourceConflict) {
			t.Errorf("%s: ValidatePasswordSources() error = %v, want ErrPasswordSourceConflict", name, err)
		}
	}
}

func TestResolveAccessTokenReadsFileFirstLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("token-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cred := Credential{Username: "alice", BearerTokenFile: path}
	got, err := cred.ResolveAccessToken()
	if err != nil {
		t.Fatalf("ResolveAccessToken() error = %v", err)
	}
	if got != "token-value" {
		t.Errorf("ResolveAccessToken() = %q, want %q", got, "token-value")
	}
	if !cred.HasBearerSource() {
		t.Error("HasBearerSource() = false for a bearer token file")
	}
}

func TestResolveAccessTokenRejectsMultipleSources(t *testing.T) {
	cred := Credential{AccessToken: "token", BearerTokenFile: "/run/secrets/token"}
	if err := cred.ValidateTokenSources(); !errors.Is(err, ErrTokenSourceConflict) {
		t.Fatalf("ValidateTokenSources() error = %v, want ErrTokenSourceConflict", err)
	}
	if _, err := cred.ResolveAccessToken(); !errors.Is(err, ErrTokenSourceConflict) {
		t.Fatalf("ResolveAccessToken() error = %v, want ErrTokenSourceConflict", err)
	}
}

func TestCredentialJSONKeepsTheFilePathOnly(t *testing.T) {
	cred := Credential{
		AccountID:    1,
		Username:     "alice",
		PasswordFile: "/run/secrets/caldav/password",
	}
	data, err := json.Marshal(cred)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, `"password_file":"/run/secrets/caldav/password"`) {
		t.Errorf("credential JSON = %s, want a password_file field", text)
	}
	if strings.Contains(text, `"password"`) || strings.Contains(text, `"password_cmd"`) {
		t.Errorf("credential JSON = %s, want no password value or command", text)
	}
}

func TestHasStoredSecretIgnoresSecretFiles(t *testing.T) {
	cred := Credential{Username: "alice", PasswordFile: "/run/secrets/p", BearerTokenFile: "/run/secrets/t"}
	if cred.HasStoredSecret() {
		t.Error("HasStoredSecret() = true for credential file paths, want false")
	}
}

func TestPlaintextStoreAcceptsSecretFileWithoutPlaintextWarning(t *testing.T) {
	store := &PlaintextFileStore{dir: t.TempDir(), namespace: "test", warn: io.Discard}
	cred := Credential{AccountID: 1, Username: "alice", PasswordFile: "/run/secrets/password"}
	if err := store.Set(cred); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	got, err := store.Get(1, "")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if got.PasswordFile != cred.PasswordFile || got.Password != "" {
		t.Errorf("Get() = %+v, want the file path only", got)
	}
}

func TestHasPasswordSourceKeepsWhitespaceLiteralPassword(t *testing.T) {
	cred := Credential{Username: "alice", Password: "   "}
	if !cred.HasPasswordSource() {
		t.Error("HasPasswordSource() = false for a non-empty whitespace password")
	}
	if err := cred.ValidatePasswordSources(); err != nil {
		t.Errorf("ValidatePasswordSources() error = %v", err)
	}
}
