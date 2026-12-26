package process

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestStderrWarningChild(t *testing.T) {
	if os.Getenv("RELAY_TEST_WARNING") == "" {
		return
	}
	fmt.Fprintln(os.Stderr, "warning: rejected")
	fmt.Fprint(os.Stderr, strings.Repeat("noise\n", stderrKept))
	fmt.Println(`{}`)
	os.Exit(0)
}

func inspectFor(warning string, rejected error) func(string) error {
	return func(stderr string) error {
		if strings.Contains(stderr, warning) {
			return rejected
		}
		return nil
	}
}

func TestStreamKeepsEarlyStderrWarning(t *testing.T) {
	t.Setenv("RELAY_TEST_WARNING", "1")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	rejected := errors.New("rejected")
	spec := Spec{Name: "warning", Command: exec.CommandContext, Executable: os.Args[0], Args: []string{"-test.run=^TestStderrWarningChild$"}}
	err := Stream(ctx, spec, DefaultGrace, func(_ *json.Encoder, out *json.Decoder) error {
		var frame struct{}
		return out.Decode(&frame)
	}, inspectFor("warning: rejected", rejected))
	if !errors.Is(err, rejected) {
		t.Fatalf("Stream() = %v", err)
	}
}

func TestStderrWatchJoinsSplitLines(t *testing.T) {
	rejected := errors.New("rejected")
	watch := &stderrWatch{inspections: []func(string) error{inspectFor("warning: rejected", rejected)}}
	tail := &StderrTail{watch: watch}
	for _, chunk := range []string{"first\nwarn", "ing: rej", "ected\n", strings.Repeat("noise\n", stderrKept)} {
		if _, err := tail.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if !errors.Is(watch.err(), rejected) {
		t.Fatalf("err() = %v", watch.err())
	}
}
