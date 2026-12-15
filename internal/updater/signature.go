package updater

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha512"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	runeconsole "github.com/CryptoLabInc/rune-console"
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

// stageSignedChecksums reads SHA256SUMS once, verifies its detached signature,
// and writes the verified bytes to a private directory. The archive is then
// checked against that copy, so the source file cannot change in between.
func (e *Engine) stageSignedChecksums(release Release) (string, string, error) {
	body, err := readLimitedRegularFile(release.ChecksumsPath, maxMetadataBytes)
	if err != nil {
		return "", "", fmt.Errorf("read SHA256SUMS: %w", err)
	}
	origin := release.SignatureOrigin
	if origin == "" {
		origin = release.SignaturePath
	}
	if release.SignaturePath == "" {
		if !e.AllowUnsigned {
			return "", "", fmt.Errorf("SHA256SUMS signature missing: %s", origin)
		}
		e.warn(fmt.Sprintf("WARNING: SHA256SUMS signature missing (%s); installing an unsigned release because unsigned releases were explicitly allowed", origin))
	} else {
		sig, err := readLimitedRegularFile(release.SignaturePath, maxSignatureBytes)
		if err != nil {
			return "", "", fmt.Errorf("read SHA256SUMS signature %s: %w", origin, err)
		}
		keys := e.releaseKeysPEM
		if keys == nil {
			keys = runeconsole.ReleaseKeysPEM
		}
		if err := verifyReleaseSignature(keys, body, sig); err != nil {
			return "", "", fmt.Errorf("verify SHA256SUMS signature %s: %w", origin, err)
		}
	}

	dir, err := os.MkdirTemp("", "runeconsole-sums-")
	if err != nil {
		return "", "", errors.New("create private checksum workspace failed")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		removePrivateTree(dir)
		return "", "", errors.New("secure checksum workspace failed")
	}
	path := filepath.Join(dir, "SHA256SUMS")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		removePrivateTree(dir)
		return "", "", errors.New("stage verified SHA256SUMS failed")
	}
	return dir, path, nil
}

func (e *Engine) warn(msg string) {
	if e.Warn != nil {
		e.Warn(msg)
		return
	}
	fmt.Fprintln(os.Stderr, msg)
}

func readLimitedRegularFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("file exceeds size limit")
	}
	return data, nil
}
