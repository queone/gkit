//go:build !unix

package approval

import "io/fs"

// checkPrivate accepts every nonce folder where Unix modes and owners do not
// apply, such as on Windows.
func checkPrivate(string, fs.FileInfo) error { return nil }
