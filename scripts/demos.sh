#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DEMOS_DIR="$ROOT/docs/demos"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

for tool in vhs ttyd ffmpeg git go; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "error: required tool '$tool' not found on PATH" >&2
    exit 1
  fi
done

BIN="$TMP/relay-demo"
REPO="$TMP/acme-api"
CONFIG_HOME="$TMP/config"
mkdir -p "$REPO/limiter" "$CONFIG_HOME"

(cd "$ROOT" && go build -tags demo -o "$BIN" ./cmd/relay)

cat > "$REPO/README.md" <<'EOF'
# acme-api

Lightweight HTTP rate limiter middleware.
EOF

cat > "$REPO/limiter/bucket.go" <<'EOF'
package limiter

import "time"

type Bucket struct {
	capacity   float64
	tokens     float64
	refillRate float64
	lastRefill time.Time
}

func NewBucket(capacity, refillRate float64) *Bucket {
	return &Bucket{
		capacity:   capacity,
		tokens:     capacity,
		refillRate: refillRate,
		lastRefill: time.Now(),
	}
}

func (b *Bucket) Allow() bool {
	now := time.Now()
	elapsed := now.Sub(b.lastRefill).Seconds()
	b.tokens = min(b.capacity, b.tokens+elapsed*b.refillRate)
	b.lastRefill = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
EOF

cat > "$REPO/limiter/middleware.go" <<'EOF'
package limiter

import (
	"fmt"
	"net/http"
)

func Middleware(b *Bucket, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !b.Allow() {
			w.Header().Set("Retry-After", fmt.Sprintf("%d", 0))
			http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}
EOF

cat > "$REPO/limiter/bucket_test.go" <<'EOF'
package limiter

import "testing"

func TestBucketAllow(t *testing.T) {
	b := NewBucket(1, 0)
	if !b.Allow() {
		t.Fatal("expected first request to pass")
	}
	if b.Allow() {
		t.Fatal("expected second request to be limited")
	}
}
EOF

git -C "$REPO" init -q -b main
git -C "$REPO" config user.name "Demo"
git -C "$REPO" config user.email "demo@example.com"
git -C "$REPO" add .
git -C "$REPO" commit -q -m "initial limiter"
git -C "$REPO" update-ref refs/remotes/origin/main refs/heads/main
git -C "$REPO" symbolic-ref refs/remotes/origin/HEAD refs/remotes/origin/main
git -C "$REPO" checkout -q -b feat/rate-limit

cat > "$REPO/limiter/bucket.go" <<'EOF'
package limiter

import (
	"sync"
	"time"
)

type Bucket struct {
	mu         sync.Mutex
	capacity   float64
	tokens     float64
	refillRate float64
	lastRefill time.Time
}

func NewBucket(capacity, refillRate float64) *Bucket {
	return &Bucket{
		capacity:   capacity,
		tokens:     capacity,
		refillRate: refillRate,
		lastRefill: time.Now(),
	}
}

func (b *Bucket) Allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	elapsed := max(0, now.Sub(b.lastRefill).Seconds())
	b.tokens = min(b.capacity, b.tokens+elapsed*b.refillRate)
	b.lastRefill = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
EOF

cat > "$REPO/limiter/middleware.go" <<'EOF'
package limiter

import (
	"fmt"
	"math"
	"net/http"
)

func Middleware(b *Bucket, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !b.Allow() {
			wait := max(1, int(math.Ceil(b.RetryAfter().Seconds())))
			w.Header().Set("Retry-After", fmt.Sprintf("%d", wait))
			http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}
EOF

LAUNCHER="$TMP/launch-relay.sh"
cat > "$LAUNCHER" <<EOF
#!/usr/bin/env bash
set -euo pipefail
cd "$REPO"
exec env -i \
  PATH="$PATH" \
  HOME="$TMP" \
  XDG_CONFIG_HOME="$CONFIG_HOME" \
  TERM="xterm-256color" \
  COLORTERM="truecolor" \
  LANG="C.UTF-8" \
  "$BIN"
EOF
chmod +x "$LAUNCHER"

for tape in switch-model.tape delegate-jobs.tape diff-viewer.tape; do
  rm -rf "$CONFIG_HOME/relay"
  echo "Recording $tape..."
  (cd "$DEMOS_DIR" && RELAY_DEMO_CMD="$LAUNCHER" vhs "$tape")
done

echo "Done. Generated GIFs in $DEMOS_DIR:"
ls -lh "$DEMOS_DIR"/*.gif
