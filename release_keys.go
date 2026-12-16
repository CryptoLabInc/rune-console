// Package runeconsole exposes repository-level assets that must be compiled
// into the binary.
package runeconsole

import _ "embed"

// ReleaseKeysPEM holds the release signing public keys from release-keys.pem.
//
//go:embed release-keys.pem
var ReleaseKeysPEM []byte
