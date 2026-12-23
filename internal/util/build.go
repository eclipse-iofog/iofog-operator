package util

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
)

// ReconciledByAnnotation returns the mirror-specific annotation that records which operator build
// last brought a ControlPlane up to date.
func ReconciledByAnnotation() string {
	return fmt.Sprintf("%s/reconciled-by", componentLabelDomain)
}

// BuildID identifies the running operator build by a digest of its executable. It changes with the
// code and with the default image tags, and stays the same when the pod only restarts.
func BuildID() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	f, err := os.Open(path) // #nosec G304 -- the path of the running executable
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}
