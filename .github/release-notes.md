**destiny2-mcp VERSION**: a Go MCP server for the Bungie.net Destiny 2 API (port of [DevNvll/destiny-mcp](https://github.com/DevNvll/destiny-mcp), MIT).

## Install
Download the archive for your platform below, extract it, and put `destiny2-mcp` somewhere on your `PATH`. Or, with Go: `go install github.com/d4z3x/destiny2-mcp@VERSION`.

| Platform | File |
|---|---|
| macOS, Apple Silicon | `destiny2-mcp_VERSION_darwin_arm64.tar.gz` |
| macOS, Intel | `destiny2-mcp_VERSION_darwin_amd64.tar.gz` |
| Linux x86-64 | `destiny2-mcp_VERSION_linux_amd64.tar.gz` |
| Linux ARM64 | `destiny2-mcp_VERSION_linux_arm64.tar.gz` |
| Windows x86-64 | `destiny2-mcp_VERSION_windows_amd64.zip` |

Verify with `shasum -a 256 -c checksums.txt` (or `sha256sum -c`).

You need a free Bungie API key from https://www.bungie.net/en/Application, set as `BUNGIE_API_KEY`. See the README for the MCP client config, OAuth setup and the other settings.

## Notes
- The binaries are not code-signed. On macOS, if Gatekeeper blocks it, run `xattr -d com.apple.quarantine destiny2-mcp`. On Windows, SmartScreen may warn.
- Equipping needs the "Move or equip Destiny gear" scope on your Bungie app. Everything else is read-only.
