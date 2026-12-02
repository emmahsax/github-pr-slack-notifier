// Package webhook verifies inbound webhook deliveries via the two
// HMAC-SHA256 signature formats this notifier's providers use.
package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

func hmacSHA256Hex(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifySignature reports whether sig (the raw value of GitHub's
// "X-Hub-Signature-256" header, hex-encoded and "sha256="-prefixed) is a
// valid HMAC-SHA256 signature of body under secret. Returns false for any
// malformed or mismatched signature.
func VerifySignature(secret, sig string, body []byte) bool {
	const prefix = "sha256="
	if secret == "" || !strings.HasPrefix(sig, prefix) {
		return false
	}

	return hmac.Equal([]byte(hmacSHA256Hex(secret, body)), []byte(strings.TrimPrefix(sig, prefix)))
}

// VerifySignatureHex reports whether sig (the raw value of Forgejo's
// "X-Forgejo-Signature" header — lowercase hex, with no "sha256=" prefix,
// unlike GitHub's format) is a valid HMAC-SHA256 signature of body under
// secret. Returns false for any malformed or mismatched signature.
func VerifySignatureHex(secret, sig string, body []byte) bool {
	if secret == "" || sig == "" {
		return false
	}

	return hmac.Equal([]byte(hmacSHA256Hex(secret, body)), []byte(sig))
}
