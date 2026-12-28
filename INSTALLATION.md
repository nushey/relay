# Installing Relay

Install with [npm](#npm-windows-macos-linux) or [Go](#go-install), or download a binary for [Windows](#windows), [macOS](#macos), or [Linux](#linux).

## Prerequisites

- **At least one supported CLI**, installed on your `PATH` and signed in:

  | CLI | Sign in |
  | --- | --- |
  | Codex | `codex login` |
  | Claude Code | `claude auth login` |
  | Antigravity | `agy login` |

- **Git (optional)** enables `/diff`. Parallel editing requires Git 2.38 or newer.

## npm (Windows, macOS, Linux)

With Node.js 18 or newer:

```sh
npm install -g @nushey/relay
```

To update Relay later:

```sh
npm update -g @nushey/relay
```

npm installs a prebuilt binary for Windows x64, or for macOS and Linux on x64 or ARM64. The binary ships inside the package, so there are no postinstall scripts. It arrives as an optional dependency, so do not install with `--omit=optional` or `--no-optional`.

## Windows

### Manual binary (x64)

1. Download `relay-windows-amd64.exe` and `checksums.txt` from the [latest release](https://github.com/nushey/relay/releases/latest).
2. In PowerShell, open the download folder and compare the SHA-256 hash with the published one. The second command must print `True`:

   ```powershell
   $expected = ((Select-String -Path checksums.txt -Pattern 'relay-windows-amd64.exe' -SimpleMatch).Line -split '\s+')[0]
   (Get-FileHash relay-windows-amd64.exe -Algorithm SHA256).Hash -eq $expected
   ```

3. Move the file to a permanent folder as `relay.exe`:

   ```powershell
   New-Item -ItemType Directory -Force "$env:LOCALAPPDATA\Programs\relay"
   Move-Item relay-windows-amd64.exe "$env:LOCALAPPDATA\Programs\relay\relay.exe"
   ```

4. Add `%LOCALAPPDATA%\Programs\relay` to your user `Path` under **Edit environment variables for your account**, then open a new terminal.

You can also use [Go install](#go-install).

## macOS

### Manual binary

1. Download `checksums.txt` and the binary for your Mac from the [latest release](https://github.com/nushey/relay/releases/latest): `relay-darwin-arm64` for Apple Silicon or `relay-darwin-amd64` for Intel. On Intel, replace the file name in the commands below.
2. In the download folder, verify the SHA-256 checksum. The command must print `relay-darwin-arm64: OK`:

   ```sh
   grep relay-darwin-arm64 checksums.txt | shasum -a 256 -c
   ```

3. Install it as `relay` in a folder on your `PATH`, such as `~/.local/bin`:

   ```sh
   mkdir -p ~/.local/bin
   install -m 755 relay-darwin-arm64 ~/.local/bin/relay
   ```

   If your shell cannot find `relay`, [add the folder to your `PATH`](#add-a-folder-to-your-path).

The manual binaries are not signed with an Apple developer certificate, so Gatekeeper may block a copy downloaded with a browser. After verifying the checksum, remove the quarantine flag:

```sh
xattr -d com.apple.quarantine ~/.local/bin/relay
```

You can also use [Go install](#go-install).

## Linux

### Manual binary

1. Download `checksums.txt` and the binary for your machine from the [latest release](https://github.com/nushey/relay/releases/latest): `relay-linux-amd64` for x64 or `relay-linux-arm64` for ARM64. On ARM64, replace the file name in the commands below.
2. In the download folder, verify the SHA-256 checksum. The command must print `relay-linux-amd64: OK`:

   ```sh
   grep relay-linux-amd64 checksums.txt | sha256sum -c
   ```

3. Install it as `relay` in `~/.local/bin`:

   ```sh
   install -Dm755 relay-linux-amd64 ~/.local/bin/relay
   ```

   If your shell cannot find `relay`, [add the folder to your `PATH`](#add-a-folder-to-your-path).

You can also use [Go install](#go-install).

## Go install

On any platform with Go 1.26 or newer:

```sh
go install github.com/nushey/relay/cmd/relay@latest
```

Go places the binary in the folder shown by `go env GOBIN` or, if that is empty, in the `bin` folder inside `go env GOPATH`. Make sure that folder is on your `PATH`.

## Add a folder to your PATH

On macOS or Linux, add this line to your shell’s startup file (`~/.zshrc` for zsh, `~/.bashrc` for bash), then open a new terminal:

```sh
export PATH="$HOME/.local/bin:$PATH"
```

## Verify the installation

```sh
relay version
```

This prints `relay` followed by the installed version. Then start Relay inside your project directory:

| Command | Purpose |
| --- | --- |
| `relay` | Start with your default model or the first available CLI. |
| `relay CLI/model` | Start on a specific model. |
| `relay resume` | Reopen a saved conversation. |

## Local storage

Relay keeps conversations, settings, patches, and temporary worktrees in one folder:

| Platform | Folder |
| --- | --- |
| Windows | `%APPDATA%\relay` |
| macOS | `~/Library/Application Support/relay` |
| Linux | `$XDG_CONFIG_HOME/relay`, or `~/.config/relay` if the variable is not set |
