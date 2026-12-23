package harness

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nushey/relay/internal/testkit"
)

func TestSurvivingChild(t *testing.T) { testkit.SurvivingChild() }

func TestHangingParent(t *testing.T) {
	if os.Getenv("RELAY_TEST_PARENT") != "" {
		testkit.HangWithChild()
	}
}

func cancelWithChild(t *testing.T, turn func(context.Context) error) {
	t.Helper()
	previous := cancelGrace
	cancelGrace = 200 * time.Millisecond
	t.Cleanup(func() { cancelGrace = previous })
	testkit.CancelWithChild(t, turn)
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
		testkit.StartChild()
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
		listener := testkit.ListenForChild(t)
		if output, err := RunCommand(t.Context(), "", testCommand("TestLeavingParent"), time.Minute); err != nil {
			t.Fatal(output, err)
		}
		testkit.ExpectChildKilled(t, listener.Accept(t), time.Second)
	})
	t.Run("timed out", func(t *testing.T) {
		t.Setenv("RELAY_TEST_PARENT", "1")
		t.Setenv("RELAY_TEST_DIAL", "127.0.0.1:1")
		if _, err := RunCommand(t.Context(), "", testCommand("TestHangingParent"), time.Nanosecond); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("timeout = %v", err)
		}
	})
}
