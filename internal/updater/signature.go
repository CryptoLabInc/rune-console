package updater

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha512"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
)

// maxSignatureBytes bounds a detached signature read. A DER ECDSA P-384
// signature is at most 104 bytes.
const maxSignatureBytes = 4 << 10

// errNoReleaseKeys is returned while release-keys.pem contains no key, so
// verification fails closed until real keys are committed.
var errNoReleaseKeys = errors.New("no release signing key built in")

// parseReleaseKeys returns every "PUBLIC KEY" block in data. Text outside PEM
// blocks is ignored. Any other PEM block, or a key that is not ECDSA P-384, is
// an error rather than being skipped.
func parseReleaseKeys(data []byte) ([]*ecdsa.PublicKey, error) {
	var keys []*ecdsa.PublicKey
	rest := data
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "PUBLIC KEY" {
			return nil, fmt.Errorf("release key file contains an unexpected %q block", block.Type)
		}
		parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse release public key: %w", err)
		}
		key, ok := parsed.(*ecdsa.PublicKey)
		if !ok || key.Curve != elliptic.P384() {
			return nil, errors.New("release public keys must be ECDSA P-384")
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return nil, errNoReleaseKeys
	}
	return keys, nil
}

// verifyReleaseSignature checks a DER ECDSA signature over SHA-384(body), the
// format written by `openssl dgst -sha384 -sign`. Any configured key may
// verify it.
func verifyReleaseSignature(keysPEM, body, sig []byte) error {
	keys, err := parseReleaseKeys(keysPEM)
	if err != nil {
		return err
	}
	digest := sha512.Sum384(body)
	for _, key := range keys {
		if ecdsa.VerifyASN1(key, digest[:], sig) {
			return nil
		}
	}
	return errors.New("signature mismatch")
}
