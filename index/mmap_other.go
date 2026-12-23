//go:build !unix

package index

import "os"

// mapFile reads the whole file into memory on platforms without mmap
// support in this package. The rest of the code can't tell the difference.
func mapFile(path string) (data []byte, unmap func() error, err error) {
	data, err = os.ReadFile(path)
	return data, func() error { return nil }, err
}
