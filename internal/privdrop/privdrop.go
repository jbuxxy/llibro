// Package privdrop lets the container start as root (so it can fix ownership
// of /config) and then run as PUID/PGID, like the linuxserver images do. The
// scratch image has no shell or su, so the binary does it itself.
package privdrop

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// Drop chowns dir to uid:gid (only entries that differ) and switches the
// process to that user. No-op unless running as root with a non-zero uid.
func Drop(uid, gid int, dir string) error {
	if os.Geteuid() != 0 || uid <= 0 {
		return nil
	}
	if gid <= 0 {
		gid = uid
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	err := filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok && (int(st.Uid) != uid || int(st.Gid) != gid) {
			return os.Lchown(p, uid, gid)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("chown %s: %w", dir, err)
	}
	if err := syscall.Setgroups([]int{gid}); err != nil {
		return fmt.Errorf("setgroups: %w", err)
	}
	if err := syscall.Setgid(gid); err != nil {
		return fmt.Errorf("setgid: %w", err)
	}
	if err := syscall.Setuid(uid); err != nil {
		return fmt.Errorf("setuid: %w", err)
	}
	return nil
}
