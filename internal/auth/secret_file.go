package auth

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/douglasdemoura/chroncal/internal/fsutil"
)

// ErrTokenSourceConflict reports a credential that holds both an access token
// and a bearer token file. Two sources hide which token the program sends, so
// every write path rejects the pair.
var ErrTokenSourceConflict = errors.New(
	"an access token and a bearer token file are mutually exclusive; set only one")

// HasBearerTokenFile reports whether the credential resolves its bearer token
// from a file.
func (c Credential) HasBearerTokenFile() bool {
	return strings.TrimSpace(c.BearerTokenFile) != ""
}

// HasBearerSource reports whether the credential carries any bearer token
// source.
func (c Credential) HasBearerSource() bool {
	return strings.TrimSpace(c.AccessToken) != "" || c.HasBearerTokenFile()
}

// ValidateTokenSources reports a conflict between the two bearer token
// sources. Call it before a write to the credential store.
func (c Credential) ValidateTokenSources() error {
	if strings.TrimSpace(c.AccessToken) != "" && c.HasBearerTokenFile() {
		return ErrTokenSourceConflict
	}
	return nil
}

// ResolveAccessToken returns the bearer token of the credential. It reads the
// configured token file when the credential holds one. The caller must not
// log, print, or store the result.
func (c Credential) ResolveAccessToken() (string, error) {
	if err := c.ValidateTokenSources(); err != nil {
		return "", err
	}
	if c.HasBearerTokenFile() {
		return ReadSecretFile(c.BearerTokenFile)
	}
	return c.AccessToken, nil
}

// ReadSecretFile returns the first line of path, without its line terminator.
// A file that cannot be read, or whose first line is blank, gives an error that
// names the path and never the file content.
func ReadSecretFile(path string) (string, error) {
	resolved, err := fsutil.ExpandHome(path)
	if err != nil {
		return "", fmt.Errorf("resolve credential file path: %w", err)
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return "", fmt.Errorf("read credential file %s: %w", path, err)
	}
	secret := string(data)
	if i := strings.IndexByte(secret, '\n'); i >= 0 {
		secret = secret[:i]
	}
	secret = strings.TrimSuffix(secret, "\r")
	if strings.TrimSpace(secret) == "" {
		return "", fmt.Errorf("credential file %s holds no secret", path)
	}
	return secret, nil
}
