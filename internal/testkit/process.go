package testkit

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

const (
	childAddress = "RELAY_TEST_CHILD"
	dialAddress  = "RELAY_TEST_DIAL"
)

func SurvivingChild() {
	address := os.Getenv(childAddress)
	if address == "" {
		return
	}
	conn, err := net.Dial("tcp", address)
	if err != nil {
		os.Exit(2)
	}
	if _, err := os.Stdout.Write([]byte{'\n'}); err != nil {
		os.Exit(2)
	}
	_, _ = io.Copy(io.Discard, conn)
	os.Exit(0)
}

func StartChild() *exec.Cmd {
	child := exec.Command(os.Args[0], "-test.run=^TestSurvivingChild$")
	child.Env = append(os.Environ(), childAddress+"="+os.Getenv(dialAddress))
	connected, err := child.StdoutPipe()
	if err != nil {
		os.Exit(2)
	}
	if err := child.Start(); err != nil {
		os.Exit(2)
	}
	if _, err := io.ReadFull(connected, make([]byte, 1)); err != nil {
		os.Exit(2)
	}
	return child
}

func HangWithChild() { _ = StartChild().Wait() }

type ChildListener struct {
	listener *net.TCPListener
}

func ListenForChild(t testing.TB) ChildListener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	t.Setenv(dialAddress, listener.Addr().String())
	return ChildListener{listener.(*net.TCPListener)}
}

func (l ChildListener) Accept(t testing.TB) net.Conn {
	t.Helper()
	conn, err := l.TryAccept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func (l ChildListener) TryAccept() (net.Conn, error) {
	_ = l.listener.SetDeadline(time.Now().Add(10 * time.Second))
	return l.listener.Accept()
}

func ExpectChildKilled(t testing.TB, conn net.Conn, within time.Duration) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(within))
	var timeout net.Error
	if _, err := conn.Read(make([]byte, 1)); err == nil || errors.As(err, &timeout) && timeout.Timeout() {
		t.Fatalf("child command survived: %v", err)
	}
}

func CancelWithChild(t testing.TB, turn func(context.Context) error) {
	t.Helper()
	listener := ListenForChild(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- turn(ctx) }()
	conn := listener.Accept(t)
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled turn returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("turn did not stop")
	}
	ExpectChildKilled(t, conn, 5*time.Second)
}
