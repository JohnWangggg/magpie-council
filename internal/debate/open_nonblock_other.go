//go:build !unix

package debate

import "os"

func openReadOnlyNonBlock(path string) (*os.File, error) {
	return os.Open(path)
}
