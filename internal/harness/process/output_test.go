package process

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
)

const floodFrames = 2000

type floodFrame struct {
	Seq      int    `json:"seq"`
	Pad      string `json:"pad"`
	Received int    `json:"received"`
}

func TestFloodingChild(t *testing.T) {
	if os.Getenv("RELAY_TEST_FLOOD") == "" {
		return
	}
	out := json.NewEncoder(os.Stdout)
	pad := strings.Repeat("a", 1<<10)
	for i := range floodFrames {
		_ = out.Encode(floodFrame{Seq: i, Pad: pad})
	}
	var input string
	if json.NewDecoder(os.Stdin).Decode(&input) != nil {
		os.Exit(2)
	}
	_ = out.Encode(floodFrame{Seq: floodFrames, Received: len(input)})
	os.Exit(0)
}

func floodSpec(t *testing.T) (context.Context, Spec, string) {
	t.Helper()
	t.Setenv("RELAY_TEST_FLOOD", "1")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	spec := Spec{Name: "flood", Command: exec.CommandContext, Executable: os.Args[0], Args: []string{"-test.run=^TestFloodingChild$"}}
	return ctx, spec, strings.Repeat("a", 1<<20)
}

func readFlood(input string, next func(*floodFrame) error) error {
	for seq := 0; ; seq++ {
		var frame floodFrame
		if err := next(&frame); err != nil {
			return fmt.Errorf("frame %d: %w", seq, err)
		}
		if frame.Seq != seq {
			return fmt.Errorf("frame %d arrived as %d", frame.Seq, seq)
		}
		if seq == floodFrames {
			if frame.Received != len(input) {
				return fmt.Errorf("child received %d of %d bytes", frame.Received, len(input))
			}
			return nil
		}
	}
}

func TestStreamDrainsOutputWhileWriting(t *testing.T) {
	ctx, spec, input := floodSpec(t)
	err := Stream(ctx, spec, DefaultGrace, func(in *json.Encoder, out *json.Decoder) error {
		if err := in.Encode(input); err != nil {
			return err
		}
		return readFlood(input, func(frame *floodFrame) error { return out.Decode(frame) })
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
}

func TestStartDrainsOutputWhileWriting(t *testing.T) {
	ctx, spec, input := floodSpec(t)
	p, err := Start[floodFrame](ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if err := p.Send(input); err != nil {
		t.Fatal(err)
	}
	err = readFlood(input, func(frame *floodFrame) (err error) {
		*frame, err = p.Receive(ctx)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Receive(ctx); err == nil || err.Error() != "flood process closed its output" {
		t.Fatalf("after the child exited: %v", err)
	}
}

func TestDrainReturnsBufferedBytesBeforeTheReadError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		broken := errors.New("broken pipe")
		d := drainOutput(io.NopCloser(io.MultiReader(strings.NewReader("last words"), iotest.ErrReader(broken))))
		synctest.Wait()
		got, err := io.ReadAll(d)
		if string(got) != "last words" || !errors.Is(err, broken) {
			t.Fatalf("read = %q, %v", got, err)
		}
	})
}

func TestDrainCloseReleasesWaitingRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source, sink := io.Pipe()
		d := drainOutput(source)
		result := make(chan error, 1)
		go func() {
			_, err := d.Read(make([]byte, 1))
			result <- err
		}()
		synctest.Wait()
		if err := d.Close(); err != nil {
			t.Fatal(err)
		}
		if err := <-result; !errors.Is(err, os.ErrClosed) {
			t.Fatalf("read after close = %v", err)
		}
		if _, err := sink.Write([]byte{0}); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("write after close = %v", err)
		}
	})
}
