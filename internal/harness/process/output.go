package process

import (
	"bytes"
	"io"
	"os"
	"sync"
)

type drain struct {
	source io.ReadCloser
	mu     sync.Mutex
	ready  sync.Cond
	data   bytes.Buffer
	err    error
}

func drainOutput(source io.ReadCloser) *drain {
	d := &drain{source: source}
	d.ready.L = &d.mu
	go d.fill()
	return d
}

func (d *drain) fill() {
	chunk := make([]byte, 32<<10)
	for {
		n, err := d.source.Read(chunk)
		d.mu.Lock()
		closed := d.err != nil
		if !closed {
			d.data.Write(chunk[:n])
			d.err = err
		}
		d.ready.Broadcast()
		d.mu.Unlock()
		if closed || err != nil {
			return
		}
	}
}

func (d *drain) Read(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for d.data.Len() == 0 && d.err == nil {
		d.ready.Wait()
	}
	if d.data.Len() == 0 {
		return 0, d.err
	}
	return d.data.Read(p)
}

func (d *drain) Close() error {
	d.mu.Lock()
	d.data, d.err = bytes.Buffer{}, os.ErrClosed
	d.ready.Broadcast()
	d.mu.Unlock()
	return d.source.Close()
}
