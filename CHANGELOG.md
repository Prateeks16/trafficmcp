# Changelog

## 0.1.0 - Unreleased

### Added

- **Capture and decryption.** Record local HTTP and HTTPS requests and responses, with HTTPS decryption for clients that trust the per-installation CA. Read new captures through the `changes` command or the loopback API.
- **MCP.** List, filter, search and inspect requests and bodies, wait for a matching request, or export curl commands and HAR files. Connect over stdio or loopback HTTP. The tools mask recognized secrets by default.
- **Web UI.** Watch captures arrive, filter the request table, inspect headers, bodies and timings, and copy requests as curl commands.
- **HAR.** Import captures and export filtered sessions from the UI, CLI or API. Exports mask recognized secrets in text by default.
- **Record.** `trafficmcp record` runs one command, saves its requests as a masked HAR file, and exits with the code of the command. It fits into CI jobs.
- **WebSocket.** Read the messages of `ws://` and `wss://` connections in the web UI, through MCP and in HAR files, also while a connection is open.
- **Upstream proxy.** `-upstream` or `TRAFFICMCP_UPSTREAM` sends all traffic through another HTTP or HTTPS proxy, with Basic login if needed. `-upstream-bypass` names hosts to reach directly.
- **Android (experimental).** `trafficmcp phone` uses `adb reverse` and the device proxy setting to capture traffic, with a watchdog and `phone off` for cleanup. Tested with simulated `adb`.
- **System integration.** `trust` and `untrust` manage CA trust or print platform-specific instructions. `-system-proxy` configures supported desktops and uses a watchdog to restore settings. `env` prints per-shell proxy and CA settings.
- **Storage limits.** Bodies over 1 MiB stream to temporary files. Memory and disk limits are configurable, and the oldest sessions are dropped as space is needed.
- **TLS passthrough.** Tunnel selected hosts without decryption. An optional fallback temporarily tunnels hosts after a rejected handshake when decryption has yet to succeed for that host.
- **Packaging.** Windows, macOS and Linux archives and checksums, Debian and RPM packages, a Homebrew source formula, and Scoop and Winget manifests.

The original header order is lost, and WebSocket messages are not compressed on their way through. See [Known limits](https://github.com/Prateeks16/trafficmcp/blob/main/README.md#known-limits).
