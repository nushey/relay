#!/usr/bin/env node

const { spawnSync } = require("node:child_process");

const binaries = {
  "win32-x64": "bin/relay.exe",
  "linux-x64": "bin/relay",
  "linux-arm64": "bin/relay",
  "darwin-x64": "bin/relay",
  "darwin-arm64": "bin/relay",
};

function fail(message) {
  console.error(`error: ${message}`);
  process.exit(1);
}

const platform = `${process.platform}-${process.arch}`;
const bin = binaries[platform];
if (!bin) {
  fail(`Relay has no npm binary for ${platform}. Supported platforms: ${Object.keys(binaries).join(", ")}.`);
}

const pkg = `@nushey/relay-${platform}`;
let binPath;
try {
  binPath = require.resolve(`${pkg}/${bin}`);
} catch {
  fail(
    `${pkg} is not installed. Reinstall with optional dependencies enabled:\n` +
      "  npm install -g @nushey/relay --include=optional",
  );
}

if (process.platform !== "win32") {
  process.on("SIGINT", () => {});
}

const result = spawnSync(binPath, process.argv.slice(2), { stdio: "inherit" });
if (result.error) {
  fail(`could not run ${binPath}: ${result.error.message}`);
}
if (result.signal) {
  process.removeAllListeners("SIGINT");
  process.kill(process.pid, result.signal);
}
process.exit(result.status ?? 1);
