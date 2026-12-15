package updater

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// checkOnlyEngine returns an engine whose service, health, and lock panic when
// touched, for check-only runs that must fail before any mutation.
func checkOnlyEngine(env *updateTestEnvironment) *Engine {
	return testEngine(env, &fakeService{failOnUse: true}, &fakeHealth{failOnUse: true}, &fakeLocker{failOnUse: true}, scriptVerifier{})
}

func TestEngineAcceptsSignedRelease(t *testing.T) {
	t.Parallel()
	env := newUpdateTestEnvironment(t, "v1.1.0")
	var warnings []string
	engine := checkOnlyEngine(env)
	engine.Warn = func(msg string) { warnings = append(warnings, msg) }
	result, err := engine.Run(context.Background(), env.request(true))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !result.Checked {
		t.Fatalf("result = %+v", result)
	}
	if len(warnings) != 0 {
		t.Fatalf("signed release produced warnings: %v", warnings)
	}
}

func TestEngineRejectsMissingSignature(t *testing.T) {
	t.Parallel()
	env := newUpdateTestEnvironment(t, "v1.1.0")
	if err := os.Remove(env.source.ChecksumsPath + ".sig"); err != nil {
		t.Fatal(err)
	}
	_, err := checkOnlyEngine(env).Run(context.Background(), env.request(true))
	if err == nil || !strings.Contains(err.Error(), "signature missing") || !strings.Contains(err.Error(), env.source.ChecksumsPath+".sig") {
		t.Fatalf("error = %v", err)
	}
}

func TestEngineAllowsMissingSignatureOnlyWhenAllowedAndWarns(t *testing.T) {
	t.Parallel()
	env := newUpdateTestEnvironment(t, "v1.1.0")
	if err := os.Remove(env.source.ChecksumsPath + ".sig"); err != nil {
		t.Fatal(err)
	}
	var warnings []string
	engine := checkOnlyEngine(env)
	engine.AllowUnsigned = true
	engine.Warn = func(msg string) { warnings = append(warnings, msg) }
	result, err := engine.Run(context.Background(), env.request(true))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !result.Checked {
		t.Fatalf("result = %+v", result)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "unsigned") {
		t.Fatalf("warnings = %v", warnings)
	}
}

func TestEngineRejectsInvalidSignatureEvenWhenUnsignedAllowed(t *testing.T) {
	t.Parallel()
	cases := map[string]func(t *testing.T, env *updateTestEnvironment){
		"wrong key": func(t *testing.T, env *updateTestEnvironment) {
			other := newTestSigningKey(t)
			writeFile(t, env.source.ChecksumsPath+".sig", signTestBody(t, other, []byte(readFile(t, env.source.ChecksumsPath))), 0o600)
		},
		"tampered sums": func(t *testing.T, env *updateTestEnvironment) {
			body := readFile(t, env.source.ChecksumsPath)
			writeFile(t, env.source.ChecksumsPath, []byte(body+"0000000000000000000000000000000000000000000000000000000000000000  extra\n"), 0o600)
		},
		"garbage signature": func(t *testing.T, env *updateTestEnvironment) {
			writeFile(t, env.source.ChecksumsPath+".sig", []byte("garbage"), 0o600)
		},
		"empty signature": func(t *testing.T, env *updateTestEnvironment) {
			writeFile(t, env.source.ChecksumsPath+".sig", nil, 0o600)
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := newUpdateTestEnvironment(t, "v1.1.0")
			mutate(t, env)
			engine := checkOnlyEngine(env)
			engine.AllowUnsigned = true
			engine.Warn = func(msg string) { t.Errorf("unexpected warning: %s", msg) }
			_, err := engine.Run(context.Background(), env.request(true))
			if err == nil || !strings.Contains(err.Error(), "signature mismatch") {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestEngineRejectsUnusableKeySets(t *testing.T) {
	t.Parallel()
	p256, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		keys []byte
		want string
	}{
		"zero keys":   {[]byte("# no keys yet\n"), "no release signing key built in"},
		"P-256 key":   {publicKeyPEM(t, &p256.PublicKey), "P-384"},
		"empty input": {[]byte{}, "no release signing key built in"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := newUpdateTestEnvironment(t, "v1.1.0")
			engine := checkOnlyEngine(env)
			engine.releaseKeysPEM = tc.keys
			engine.AllowUnsigned = true
			_, err := engine.Run(context.Background(), env.request(true))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestEngineDefaultsToBuiltInReleaseKeys(t *testing.T) {
	t.Parallel()
	// A throwaway test key is never one of the built-in release keys.
	env := newUpdateTestEnvironment(t, "v1.1.0")
	engine := checkOnlyEngine(env)
	engine.releaseKeysPEM = nil
	if _, err := engine.Run(context.Background(), env.request(true)); err == nil {
		t.Fatal("built-in keys accepted a throwaway test signature")
	}
}

func TestEngineVerifiesTheSignedChecksumBytes(t *testing.T) {
	t.Parallel()
	// The archive must be checked against the exact bytes whose signature was
	// verified, even if the source file changes afterwards.
	env := newUpdateTestEnvironment(t, "v1.1.0")
	signedSums := env.source.ChecksumsPath
	var once sync.Once
	engine := checkOnlyEngine(env)
	engine.Verifier = verifierFunc(func(context.Context, string, string, string, string) error { return nil })
	engine.Warn = func(string) {}
	engine.afterSignatureCheck = func() {
		once.Do(func() { writeFile(t, signedSums, []byte("ffff  something-else\n"), 0o600) })
	}
	if _, err := engine.Run(context.Background(), env.request(true)); err != nil {
		t.Fatalf("Run used the changed checksum file instead of the verified bytes: %v", err)
	}
}

func TestLocalSourceSignaturePaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	archive, sums := makeRelease(t, dir, "v1.1.0")

	release, err := (LocalSource{ArchivePath: archive, ChecksumsPath: sums, Version: "v1.1.0"}).Resolve(context.Background(), "", "linux", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	if release.SignaturePath != "" || release.SignatureOrigin != sums+".sig" {
		t.Fatalf("absent default signature: path=%q origin=%q", release.SignaturePath, release.SignatureOrigin)
	}

	writeFile(t, sums+".sig", []byte("sig"), 0o600)
	release, err = (LocalSource{ArchivePath: archive, ChecksumsPath: sums, Version: "v1.1.0"}).Resolve(context.Background(), "", "linux", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	if release.SignaturePath != sums+".sig" {
		t.Fatalf("default signature path = %q", release.SignaturePath)
	}

	explicit := filepath.Join(dir, "elsewhere.sig")
	_, err = (LocalSource{ArchivePath: archive, ChecksumsPath: sums, SignaturePath: explicit, Version: "v1.1.0"}).Resolve(context.Background(), "", "linux", "amd64")
	if err == nil || !strings.Contains(err.Error(), explicit) {
		t.Fatalf("missing explicit signature error = %v", err)
	}
	writeFile(t, explicit, []byte("sig"), 0o600)
	release, err = (LocalSource{ArchivePath: archive, ChecksumsPath: sums, SignaturePath: explicit, Version: "v1.1.0"}).Resolve(context.Background(), "", "linux", "amd64")
	if err != nil || release.SignaturePath != explicit {
		t.Fatalf("explicit signature: path=%q err=%v", release.SignaturePath, err)
	}
}

func TestGitHubSourceDownloadsSignature(t *testing.T) {
	t.Parallel()
	const version = "v1.2.0"
	archiveName := "runeconsole_v1.2.0_linux_amd64.tar.gz"
	cases := map[string]struct {
		sigStatus int
		wantPath  bool
		wantErr   string
	}{
		"present":      {http.StatusOK, true, ""},
		"missing":      {http.StatusNotFound, false, ""},
		"server error": {http.StatusInternalServerError, false, "signature"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/acme/console/releases/download/" + version + "/" + archiveName:
					_, _ = w.Write([]byte("archive"))
				case "/acme/console/releases/download/" + version + "/SHA256SUMS":
					_, _ = w.Write([]byte("sums"))
				case "/acme/console/releases/download/" + version + "/SHA256SUMS.sig":
					if tc.sigStatus != http.StatusOK {
						http.Error(w, "no", tc.sigStatus)
						return
					}
					_, _ = w.Write([]byte("signature-bytes"))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			release, err := (GitHubSource{Client: server.Client(), Repository: "acme/console", WebBaseURL: server.URL}).Resolve(context.Background(), version, "linux", "amd64")
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			defer release.Cleanup()
			wantOrigin := server.URL + "/acme/console/releases/download/" + version + "/SHA256SUMS.sig"
			if release.SignatureOrigin != wantOrigin {
				t.Fatalf("origin = %q, want %q", release.SignatureOrigin, wantOrigin)
			}
			if !tc.wantPath {
				if release.SignaturePath != "" {
					t.Fatalf("missing signature produced path %q", release.SignaturePath)
				}
				return
			}
			if got := readFile(t, release.SignaturePath); got != "signature-bytes" {
				t.Fatalf("signature content = %q", got)
			}
		})
	}
}
