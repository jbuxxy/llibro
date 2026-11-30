//go:build linux

package process

import (
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// copyChunk is how much is written before the kernel is told to send it.
const copyChunk = 32 << 20

// plainCopy copies with ordinary reads and writes, streaming the data out
// as it goes: after each 32 MB the kernel starts sending that chunk without
// waiting, and the copy waits only for the chunk two before. On an SMB share
// inside a memory-limited container, unsent writes otherwise pile up until
// the kernel fails the write with "bad address"; this keeps at most a few
// chunks pending while the network stays busy, as fast as a plain copy.
// (It also keeps io.Copy's copy_file_range/splice out of it.)
func plainCopy(dst *os.File, src io.Reader) (int64, error) {
	buf := make([]byte, 1<<20)
	fd := int(dst.Fd())
	var total, done int64 // done: bytes handed to the kernel to send
	streaming := true
	for {
		n, rerr := src.Read(buf)
		if n > 0 {
			if _, err := dst.Write(buf[:n]); err != nil {
				return total, err
			}
			total += int64(n)
			for total-done >= copyChunk {
				if streaming {
					if err := unix.SyncFileRange(fd, done, copyChunk, unix.SYNC_FILE_RANGE_WRITE); err != nil {
						streaming = false // not supported here: fall back to fsync
					} else if done >= 2*copyChunk {
						unix.SyncFileRange(fd, done-2*copyChunk, copyChunk,
							unix.SYNC_FILE_RANGE_WAIT_BEFORE|unix.SYNC_FILE_RANGE_WRITE|unix.SYNC_FILE_RANGE_WAIT_AFTER)
					}
				}
				if !streaming {
					if err := dst.Sync(); err != nil {
						return total, err
					}
				}
				done += copyChunk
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
