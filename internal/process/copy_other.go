//go:build !linux

package process

import (
	"io"
	"os"
)

// plainCopy copies with ordinary reads and writes, flushing every 64 MB.
func plainCopy(dst *os.File, src io.Reader) (int64, error) {
	buf := make([]byte, 1<<20)
	var total, unsynced int64
	for {
		n, rerr := src.Read(buf)
		if n > 0 {
			if _, err := dst.Write(buf[:n]); err != nil {
				return total, err
			}
			total += int64(n)
			if unsynced += int64(n); unsynced >= 64<<20 {
				if err := dst.Sync(); err != nil {
					return total, err
				}
				unsynced = 0
			}
		}
		if rerr == io.EOF {
			return total, nil
		}
		if rerr != nil {
			return total, rerr
		}
	}
}
