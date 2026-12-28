#!/usr/bin/env bash

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

die() { echo "error: $*" >&2; exit 1; }

[[ $# -eq 3 ]] || die "usage: scripts/npm-pack.sh <version> <dist-dir> <out-dir>"

version="${1#v}"
dist="$2"
out="$3"

[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] || die "invalid version '$1'"

targets=(
  "win32-x64 relay-windows-amd64.exe relay.exe"
  "linux-x64 relay-linux-amd64 relay"
  "linux-arm64 relay-linux-arm64 relay"
  "darwin-x64 relay-darwin-amd64 relay"
  "darwin-arm64 relay-darwin-arm64 relay"
)

for file in LICENSE README.md scripts/npm-relay.js; do
  [[ -f "$ROOT_DIR/$file" ]] || die "missing $file"
done
for target in "${targets[@]}"; do
  read -r _ asset _ <<<"$target"
  [[ -f "$dist/$asset" ]] || die "missing binary $dist/$asset"
done
for dir in "$out/platforms" "$out/relay"; do
  [[ ! -e "$dir" ]] || die "$dir already exists"
done

platforms=()
for target in "${targets[@]}"; do
  read -r platform asset bin <<<"$target"
  dir="$out/platforms/relay-$platform"
  mkdir -p "$dir/bin"
  install -m 755 "$dist/$asset" "$dir/bin/$bin"
  install -m 644 "$ROOT_DIR/LICENSE" "$dir/LICENSE"
  platforms+=("$platform")
done

mkdir -p "$out/relay/bin"
install -m 755 "$ROOT_DIR/scripts/npm-relay.js" "$out/relay/bin/relay.js"
install -m 644 "$ROOT_DIR/LICENSE" "$ROOT_DIR/README.md" "$out/relay/"

node - "$version" "$out" "${platforms[@]}" <<'JS'
const { writeFileSync } = require("node:fs");
const { join } = require("node:path");

const [version, out, ...platforms] = process.argv.slice(2);

function writeManifest(dir, name, description, fields) {
  const manifest = {
    name,
    version,
    description,
    license: "MIT",
    homepage: "https://github.com/nushey/relay#readme",
    repository: { type: "git", url: "git+https://github.com/nushey/relay.git" },
    ...fields,
  };
  writeFileSync(join(out, dir, "package.json"), `${JSON.stringify(manifest, null, 2)}\n`);
}

for (const platform of platforms) {
  const [os, cpu] = platform.split("-");
  writeManifest(`platforms/relay-${platform}`, `@nushey/relay-${platform}`, `Relay binary for ${platform}`, {
    os: [os],
    cpu: [cpu],
    files: ["bin", "LICENSE"],
  });
}

writeManifest("relay", "@nushey/relay", "Terminal chat for Codex, Claude Code, and Antigravity", {
  bin: { relay: "bin/relay.js" },
  files: ["bin", "README.md", "LICENSE"],
  engines: { node: ">=18" },
  optionalDependencies: Object.fromEntries(platforms.map((platform) => [`@nushey/relay-${platform}`, version])),
});
JS

echo "Staged @nushey/relay $version in $out"
