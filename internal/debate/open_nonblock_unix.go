//go:build unix

package debate

import (
	"os"
	"syscall"
)

// openReadOnlyNonBlock opens a file read-only with O_NONBLOCK so FIFO/named pipes
// fail fast at the subsequent fstat regular-file check instead of hanging the caller.
func openReadOnlyNonBlock(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
