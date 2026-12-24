package changes

import (
	"errors"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/testkit"
)

func head(t *testing.T, ref string) string {
	t.Helper()
	return strings.TrimSpace(testkit.Git(t, "rev-parse", ref))
}

func remoteDefault(t *testing.T, remote, branch, commit string) {
	t.Helper()
	testkit.Git(t, "remote", "add", remote, "https://example.invalid/"+remote+".git")
	testkit.Git(t, "update-ref", "refs/remotes/"+remote+"/"+branch, commit)
	testkit.Git(t, "symbolic-ref", "refs/remotes/"+remote+"/HEAD", "refs/remotes/"+remote+"/"+branch)
}

func resolve(t *testing.T, override string) BaseInfo {
	t.Helper()
	base, err := ResolveBase(t.Context(), override)
	if err != nil {
		t.Fatal(err)
	}
	return base
}

func TestResolveBaseDiscoversRemoteDefault(t *testing.T) {
	seedRepo(t, nil)
	fork := head(t, "HEAD")
	testkit.Git(t, "commit", "--allow-empty", "-m", "feature")

	remoteDefault(t, "upstream", "trunk", fork)
	want := BaseInfo{Name: "upstream/trunk", Ref: "refs/remotes/upstream/trunk", MergeBase: fork}
	if got := resolve(t, ""); got != want {
		t.Fatalf("sole remote: %+v", got)
	}

	testkit.Git(t, "remote", "add", "other", "https://example.invalid/other.git")
	if _, err := ResolveBase(t.Context(), ""); !errors.Is(err, ErrNoBase) {
		t.Fatalf("two remotes without origin: %v", err)
	}

	remoteDefault(t, "origin", "main", fork)
	if got := resolve(t, ""); got.Name != "origin/main" || got.MergeBase != fork {
		t.Fatalf("origin: %+v", got)
	}
}

func TestResolveBaseOverride(t *testing.T) {
	seedRepo(t, nil)
	fork := head(t, "HEAD")
	testkit.Git(t, "branch", "dev")
	testkit.Git(t, "update-ref", "refs/remotes/origin/dev", fork)
	testkit.Git(t, "commit", "--allow-empty", "-m", "feature")

	for name, ref := range map[string]string{"dev": "refs/heads/dev", "origin/dev": "refs/remotes/origin/dev"} {
		want := BaseInfo{Name: name, Ref: ref, MergeBase: fork, Override: true}
		if got := resolve(t, name); got != want {
			t.Fatalf("%s: %+v", name, got)
		}
		if got, err := ValidateBase(t.Context(), name); err != nil || got != ref {
			t.Fatalf("ValidateBase(%s) = %q, %v", name, got, err)
		}
	}
	for _, name := range []string{"missing", "dev~1", "HEAD", fork, "-x"} {
		if _, err := ResolveBase(t.Context(), name); !errors.Is(err, ErrInvalidBase) {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := ValidateBase(t.Context(), name); !errors.Is(err, ErrInvalidBase) {
			t.Fatalf("validate %s: %v", name, err)
		}
	}
}

func TestResolveBaseWithoutBase(t *testing.T) {
	seedRepo(t, nil)
	if _, err := ResolveBase(t.Context(), ""); !errors.Is(err, ErrNoBase) {
		t.Fatalf("no remote: %v", err)
	}
	testkit.Git(t, "remote", "add", "origin", "https://example.invalid/origin.git")
	testkit.Git(t, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/gone")
	if _, err := ResolveBase(t.Context(), ""); !errors.Is(err, ErrNoBase) {
		t.Fatalf("dangling origin/HEAD: %v", err)
	}
	testkit.Git(t, "checkout", "-q", "--orphan", "alone")
	testkit.Git(t, "commit", "--allow-empty", "-m", "unrelated")
	testkit.Git(t, "branch", "other", "HEAD")
	testkit.Git(t, "checkout", "-q", "--orphan", "island")
	testkit.Git(t, "commit", "--allow-empty", "-m", "island")
	if _, err := ResolveBase(t.Context(), "other"); !errors.Is(err, ErrNoBase) {
		t.Fatalf("unrelated history: %v", err)
	}
}

func TestResolveBaseUnbornAndOutsideRepository(t *testing.T) {
	t.Chdir(testkit.InitRepo(t))
	if got := resolve(t, "dev"); got != (BaseInfo{Name: "dev", Override: true, Unborn: true}) {
		t.Fatalf("unborn: %+v", got)
	}
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("GIT_CEILING_DIRECTORIES", dir)
	if _, err := ResolveBase(t.Context(), ""); !errors.Is(err, ErrOutsideRepository) {
		t.Fatalf("outside: %v", err)
	}
}
