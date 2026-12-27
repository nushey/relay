package harnesstest

import (
	"bytes"
	"io"
)

func ReadLines(r io.Reader, count int) ([]byte, error) {
	var stream []byte
	chunk := make([]byte, 4096)
	for bytes.Count(stream, []byte("\n")) < count {
		n, err := r.Read(chunk)
		if err != nil {
			return nil, err
		}
		stream = append(stream, chunk[:n]...)
	}
	return stream, nil
}
