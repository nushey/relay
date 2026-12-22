package harness

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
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
