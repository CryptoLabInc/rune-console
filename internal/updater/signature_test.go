package updater

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha512"
	"crypto/x509"
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	runeconsole "github.com/CryptoLabInc/rune-console"
)

func newTestSigningKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func publicKeyPEM(t *testing.T, pub any) []byte {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
}

func signTestBody(t *testing.T, key *ecdsa.PrivateKey, body []byte) []byte {
	t.Helper()
	digest := sha512.Sum384(body)
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return sig
}

func TestParseReleaseKeysAcceptsP384BlocksAndIgnoresText(t *testing.T) {
	t.Parallel()
	a, b := newTestSigningKey(t), newTestSigningKey(t)
	data := "# comment line\nfree text\n" + string(publicKeyPEM(t, &a.PublicKey)) + "\n# backup\n" + string(publicKeyPEM(t, &b.PublicKey))
	keys, err := parseReleaseKeys([]byte(data))
	if err != nil {
		t.Fatalf("parseReleaseKeys: %v", err)
	}
	if len(keys) != 2 || !keys[0].Equal(&a.PublicKey) || !keys[1].Equal(&b.PublicKey) {
		t.Fatalf("parsed %d keys, want the two configured keys in order", len(keys))
	}
}

func TestParseReleaseKeysRejectsZeroKeys(t *testing.T) {
	t.Parallel()
	for _, data := range [][]byte{nil, []byte("# comments only\n")} {
		if _, err := parseReleaseKeys(data); err == nil || !strings.Contains(err.Error(), "no release signing key built in") {
			t.Fatalf("parseReleaseKeys(%q) error = %v", data, err)
		}
	}
}

func TestParseReleaseKeysRejectsNonP384Keys(t *testing.T) {
	t.Parallel()
	p256, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p521, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	edPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	good := publicKeyPEM(t, &newTestSigningKey(t).PublicKey)
	for name, pub := range map[string]any{"P-256": &p256.PublicKey, "P-521": &p521.PublicKey, "RSA": &rsaKey.PublicKey, "Ed25519": edPub} {
		data := append(append([]byte(nil), good...), publicKeyPEM(t, pub)...)
		if _, err := parseReleaseKeys(data); err == nil {
			t.Errorf("%s key was accepted", name)
		}
	}
	privateDER, err := x509.MarshalPKCS8PrivateKey(newTestSigningKey(t))
	if err != nil {
		t.Fatal(err)
	}
	withPrivate := append(append([]byte(nil), good...), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER})...)
	if _, err := parseReleaseKeys(withPrivate); err == nil {
		t.Error("a private key block was accepted")
	}
	if _, err := parseReleaseKeys([]byte("-----BEGIN PUBLIC KEY-----\nAAAA\n-----END PUBLIC KEY-----\n")); err == nil {
		t.Error("a malformed public key block was accepted")
	}
}

func TestVerifyReleaseSignature(t *testing.T) {
	t.Parallel()
	primary, backup, other := newTestSigningKey(t), newTestSigningKey(t), newTestSigningKey(t)
	keys := append(publicKeyPEM(t, &primary.PublicKey), publicKeyPEM(t, &backup.PublicKey)...)
	body := []byte("0123  runeconsole_v1.2.0_linux_amd64.tar.gz\n")

	if err := verifyReleaseSignature(keys, body, signTestBody(t, primary, body)); err != nil {
		t.Fatalf("primary signature: %v", err)
	}
	if err := verifyReleaseSignature(keys, body, signTestBody(t, backup, body)); err != nil {
		t.Fatalf("backup signature: %v", err)
	}
	if err := verifyReleaseSignature(keys, body, signTestBody(t, other, body)); err == nil {
		t.Fatal("signature from an unknown key was accepted")
	}
	tampered := append(append([]byte(nil), body...), 'x')
	if err := verifyReleaseSignature(keys, tampered, signTestBody(t, primary, body)); err == nil {
		t.Fatal("signature over different bytes was accepted")
	}
	if err := verifyReleaseSignature(keys, body, []byte("not a signature")); err == nil {
		t.Fatal("garbage signature was accepted")
	}
	if err := verifyReleaseSignature([]byte("# none\n"), body, signTestBody(t, primary, body)); err == nil || !strings.Contains(err.Error(), "no release signing key built in") {
		t.Fatalf("zero keys error = %v", err)
	}
}

func TestBuiltInReleaseKeysFileParsesOrIsEmpty(t *testing.T) {
	t.Parallel()
	// The committed file is either comment-only (verification fails closed)
	// or contains only valid P-384 keys.
	_, err := parseReleaseKeys(runeconsole.ReleaseKeysPEM)
	if err != nil && !strings.Contains(err.Error(), "no release signing key built in") {
		t.Fatalf("built-in release-keys.pem is invalid: %v", err)
	}
}

func TestVerifyReleaseSignatureAcceptsOpenSSLSignature(t *testing.T) {
	t.Parallel()
	openssl, err := exec.LookPath("openssl")
	if err != nil {
		t.Skip("openssl not available")
	}
	dir := t.TempDir()
	key := newTestSigningKey(t)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "key.pem")
	writeFile(t, keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600)
	pubPath := filepath.Join(dir, "pub.pem")
	writeFile(t, pubPath, publicKeyPEM(t, &key.PublicKey), 0o600)
	body := []byte("abcd  runeconsole_v1.2.0_linux_amd64.tar.gz\n")
	sumsPath := filepath.Join(dir, "SHA256SUMS")
	writeFile(t, sumsPath, body, 0o600)

	sigPath := sumsPath + ".sig"
	if out, err := exec.Command(openssl, "dgst", "-sha384", "-sign", keyPath, "-out", sigPath, sumsPath).CombinedOutput(); err != nil {
		t.Fatalf("openssl sign: %v\n%s", err, out)
	}
	sig, err := os.ReadFile(sigPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyReleaseSignature(publicKeyPEM(t, &key.PublicKey), body, sig); err != nil {
		t.Fatalf("Go rejected an openssl signature: %v", err)
	}

	goSigPath := filepath.Join(dir, "go.sig")
	writeFile(t, goSigPath, signTestBody(t, key, body), 0o600)
	if out, err := exec.Command(openssl, "dgst", "-sha384", "-verify", pubPath, "-signature", goSigPath, sumsPath).CombinedOutput(); err != nil {
		t.Fatalf("openssl rejected a Go signature: %v\n%s", err, out)
	}
}
