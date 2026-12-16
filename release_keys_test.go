package runeconsole

import (
	"bytes"
	"encoding/pem"
	"os"
	"strings"
	"testing"
)

func pemBlocks(t *testing.T, data []byte) []*pem.Block {
	t.Helper()
	var blocks []*pem.Block
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			return blocks
		}
		blocks = append(blocks, block)
	}
}

// install.sh runs from curl|bash without a checkout, so it carries its own
// copy of the release keys. It must match release-keys.pem exactly.
func TestInstallScriptEmbedsReleaseKeys(t *testing.T) {
	script, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	const marker = "\nRELEASE_KEYS_PEM='"
	if strings.Count(string(script), marker) != 1 {
		t.Fatalf("install.sh must assign RELEASE_KEYS_PEM exactly once")
	}
	start := strings.Index(string(script), marker) + len(marker)
	end := strings.IndexByte(string(script[start:]), '\'')
	if end < 0 {
		t.Fatal("install.sh RELEASE_KEYS_PEM is not terminated")
	}
	embedded := pemBlocks(t, script[start:start+end])
	want := pemBlocks(t, ReleaseKeysPEM)
	if len(embedded) != len(want) {
		t.Fatalf("install.sh embeds %d release keys, release-keys.pem has %d", len(embedded), len(want))
	}
	for i := range want {
		if embedded[i].Type != want[i].Type || !bytes.Equal(embedded[i].Bytes, want[i].Bytes) {
			t.Fatalf("install.sh release key %d differs from release-keys.pem", i+1)
		}
	}
}
