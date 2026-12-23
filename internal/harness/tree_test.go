package harness

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSurvivingChild(t *testing.T) {
	address := os.Getenv("RELAY_TEST_CHILD")
	if address == "" {
		return
	}
	conn, err := net.Dial("tcp", address)
	if err != nil {
		os.Exit(2)
	}
	_, _ = io.Copy(io.Discard, conn)
	os.Exit(0)
}

func TestHangingParent(t *testing.T) {
	if os.Getenv("RELAY_TEST_PARENT") != "" {
		hangWithChild()
	}
}

func startChild() *exec.Cmd {
	child := exec.Command(os.Args[0], "-test.run=^TestSurvivingChild$")
	child.Env = append(os.Environ(), "RELAY_TEST_CHILD="+os.Getenv("RELAY_TEST_DIAL"))
	if err := child.Start(); err != nil {
		os.Exit(2)
	}
	return child
}

func hangWithChild() { _ = startChild().Wait() }

func cancelWithChild(t *testing.T, turn func(context.Context) error) {
	t.Helper()
	previous := cancelGrace
	cancelGrace = 200 * time.Millisecond
	t.Cleanup(func() { cancelGrace = previous })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	t.Setenv("RELAY_TEST_DIAL", listener.Addr().String())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- turn(ctx) }()
	_ = listener.(*net.TCPListener).SetDeadline(time.Now().Add(10 * time.Second))
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled turn returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("turn did not stop")
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var timeout net.Error
	if _, err := conn.Read(make([]byte, 1)); err == nil || errors.As(err, &timeout) && timeout.Timeout() {
		t.Fatalf("child command survived the cancelled turn: %v", err)
	}
}

func TestPrintEnvironment(t *testing.T) {
	if os.Getenv("RELAY_TEST_ENVIRONMENT") != "" {
		cwd, _ := os.Getwd()
		fmt.Printf("cwd=%s git=%q kept=%s\n", cwd, os.Getenv("GIT_DIR")+os.Getenv("GIT_WORK_TREE")+os.Getenv("GIT_INDEX_FILE"), os.Getenv("GIT_AUTHOR_NAME"))
		os.Exit(0)
	}
}

func TestLeavingParent(t *testing.T) {
	if os.Getenv("RELAY_TEST_LEAVE") != "" {
		startChild()
		time.Sleep(500 * time.Millisecond)
		os.Exit(0)
	}
}

func testCommand(name string) string {
	return `"` + os.Args[0] + `" -test.run=^` + name + `$`
}

func TestRunCommand(t *testing.T) {
	t.Setenv("RELAY_TEST_ENVIRONMENT", "1")
	for _, name := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE"} {
		t.Setenv(name, "inherited")
	}
	t.Setenv("GIT_AUTHOR_NAME", "author")
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	output, err := RunCommand(t.Context(), directory, testCommand("TestPrintEnvironment"), time.Minute)
	if want := fmt.Sprintf("cwd=%s git=\"\" kept=author", directory); err != nil || !strings.Contains(output, want) {
		t.Fatalf("output = %q, %v", output, err)
	}
	output, err = RunCommand(t.Context(), "", "echo diagnostic && exit 3", time.Minute)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 || !strings.Contains(output, "diagnostic") {
		t.Fatalf("output = %q, %v", output, err)
	}
}

func TestRunCommandKillsChildren(t *testing.T) {
	t.Run("cancelled", func(t *testing.T) {
		t.Setenv("RELAY_TEST_PARENT", "1")
		cancelWithChild(t, func(ctx context.Context) error {
			_, err := RunCommand(ctx, "", testCommand("TestHangingParent"), time.Minute)
			return err
		})
	})
	t.Run("finished", func(t *testing.T) {
		t.Setenv("RELAY_TEST_LEAVE", "1")
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		t.Setenv("RELAY_TEST_DIAL", listener.Addr().String())
		if output, err := RunCommand(t.Context(), "", testCommand("TestLeavingParent"), time.Minute); err != nil {
			t.Fatal(output, err)
		}
		_ = listener.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
		conn, err := listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		var timeout net.Error
		if _, err := conn.Read(make([]byte, 1)); err == nil || errors.As(err, &timeout) && timeout.Timeout() {
			t.Fatalf("background child survived: %v", err)
		}
	})
	t.Run("timed out", func(t *testing.T) {
		t.Setenv("RELAY_TEST_PARENT", "1")
		t.Setenv("RELAY_TEST_DIAL", "127.0.0.1:1")
		if _, err := RunCommand(t.Context(), "", testCommand("TestHangingParent"), time.Nanosecond); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("timeout = %v", err)
		}
	})
}
