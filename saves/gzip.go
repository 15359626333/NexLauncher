package saves

import (
	"compress/gzip"
	"io"
)

// gzipReader 打开 gzip 流（level.dat 为 gzip 压缩的 NBT）。
func gzipReader(r io.Reader) (io.ReadCloser, error) {
	return gzip.NewReader(r)
}
