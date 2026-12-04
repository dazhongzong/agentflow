package auth

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func TestCredentialFormatAndPrefixSeparation(t *testing.T) {
	for _, prefix := range []string{keyPrefix, operatorPrefix} {
		secret, digest, err := newSecret(prefix)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := base64.RawURLEncoding.Strict().DecodeString(strings.TrimPrefix(secret, prefix))
		if err != nil || len(raw) != 32 || digest != sha256.Sum256([]byte(secret)) {
			t.Fatal("credential does not encode 32 bytes without padding or digest disagrees")
		}
		if got, err := credentialDigest(secret, prefix); err != nil || got != digest {
			t.Fatal("issued credential failed validation")
		}
		for _, bad := range []string{secret + "=", secret + " ", secret[:len(secret)-1], prefix + strings.Repeat("!", 43)} {
			if _, err := credentialDigest(bad, prefix); !errors.Is(err, ErrUnauthenticated) {
				t.Fatal("malformed credential was accepted")
			}
		}
		other := keyPrefix
		if prefix == keyPrefix {
			other = operatorPrefix
		}
		if _, err := credentialDigest(secret, other); !errors.Is(err, ErrUnauthenticated) {
			t.Fatal("credential crossed the prefix boundary")
		}
	}
}
