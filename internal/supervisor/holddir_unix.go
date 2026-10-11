//go:build unix

package supervisor

import "os"

// holdDir holds nothing on Unix: an open directory does not stop it from
// being renamed (see docs/security.md).
func holdDir(string) (*os.File, error) { return nil, nil }
