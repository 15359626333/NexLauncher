package server

import (
	"bufio"
	"io"
)

// newScanner 包装行扫描器，供服务端日志逐行回调。
func newScanner(r io.Reader) *bufio.Scanner {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	return sc
}
