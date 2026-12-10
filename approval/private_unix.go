//go:build unix

package approval

import (
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// checkPrivate refuses a nonce folder that group or other can write, that its
// owner cannot write or search, or that another user owns.
func checkPrivate(dir string, info fs.FileInfo) error {
	if info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("approval: nonce folder %s has mode %04o, so other users can remove its records; run chmod 700 %s", dir, info.Mode().Perm(), dir)
	}
	if info.Mode().Perm()&0o300 != 0o300 {
		return fmt.Errorf("approval: nonce folder %s has mode %04o, so nonces cannot be recorded in it; run chmod 700 %s", dir, info.Mode().Perm(), dir)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return fmt.Errorf("approval: nonce folder %s is owned by user %d, not you; use a folder you own with mode 700", dir, st.Uid)
	}
	return nil
}
