# Changelog

## 0.3.0 - 2027-01-02

### Added

- **API descriptions.** `sentreq start -openapi openapi.yaml` compares requests and responses with an OpenAPI file, and shows what breaks it: a field of the wrong type, a missing header, a value that is not allowed. You need no similar request that worked. Agents have the tool `check_request` for it, and can name the file themselves.
- **VS Code.** `sentreq mcp install` also sets up GitHub Copilot in VS Code, and Copilot CLI with it.
- **Copy as code.** Copy a request as a program in Python, JavaScript or Go, besides curl. Agents get it from `export_curl`.

## 0.2.0 - 2027-01-02

### Changed

- **trafficmcp is called sentreq now.** It shows the request that your program really sent. The command, the packages, the MCP server, the folder with the certificate, and variables such as `SENTREQ_UPSTREAM` have the new name.

If you have used trafficmcp, clean up with it before you remove it: `trafficmcp mcp uninstall`, and `trafficmcp untrust` if you have run `trafficmcp trust`. Then install sentreq and set it up again. Exported HAR and rules files still work.

## 0.1.3 - 2027-01-02

### Added

- **npx.** `npx trafficmcp` runs it without an installation, if you have Node.js. Agents that `npx trafficmcp mcp install` sets up start it through `npx` too.
- **GitHub Action.** `uses: Prateeks16/trafficmcp@v0.1.3` records the requests of your tests, and lists the failed ones in the summary of the job.
- **Website.** The guide has a website now.

## 0.1.2 - 2027-01-02

### Added

- **An example to start with.** `trafficmcp example` sends two orders to a made-up shop on your machine, one of which fails, and shows how you or your agent find out why. It needs no certificate.
- **Homebrew and Scoop.** Install trafficmcp with one of them on macOS, Linux and Windows.
- **Proof of origin.** GitHub confirms for each download that it was built from this repository. The README says how to check it, what trafficmcp does with your data, and how to remove everything.

### Changed

- The README is short now. The details are in GUIDE.md.

## 0.1.1 - 2027-01-02

### Added

- **Setup of agents.** `trafficmcp mcp install` adds trafficmcp to Claude Code, Codex and Cursor, and `trafficmcp mcp uninstall` removes it again. `-dry-run` only shows what would change.

### Fixed

- `trafficmcp version` names the version also after `go install`, where it said `dev`. The MCP server reports the same one.

## 0.1.0 - 2027-01-02

### Added

- **Capture and decryption.** Record local HTTP and HTTPS requests and responses, with HTTPS decryption for clients that trust the per-installation CA. Read new captures through the `changes` command or the loopback API.
- **MCP.** List, filter, search and inspect requests and bodies, wait for a matching request, or export curl commands and HAR files. Connect over stdio or loopback HTTP. The tools mask recognized secrets by default, and those of a request also where its answer repeats them.
- **Rules.** Mock a captured request in two clicks. Rules answer, block, delay or change requests, or send them to another server, for HTTP and decrypted HTTPS. Edit them in the web UI, or load a file with `-rules`. Every exchange says which rules took part.
- **Slow networks.** Simulate slow 3G, 3G, slow 4G, a network with your own numbers, or none at all, for all hosts or for some. Turn it on and off in the web UI at any time, or start with `-network`. Sessions that it slowed down say so, to agents and in HAR files too.
- **Edit and send.** Change any part of a captured request in the web UI and send it, or write one from nothing. The new answer opens beside the old one.
- **Compare.** Put two requests side by side to see why one worked and the other did not: address, status, headers, and bodies by JSON value or by line. Agents get only the differences, with `compare_with` of `get_request`, and learn that two masked secrets differ without seeing them.
- **Breakpoints.** A rule can pause a request, its response or both. Edit it in the web UI and let it go on, answer it yourself, or drop it. Nothing waits longer than a time limit, and agents can see what waits but not touch it.
- **Changes by agents.** `-allow-changes` adds MCP tools that make rules and send captured requests again. It is off by default. A replay goes only to the server that got the original, and nothing that an agent causes gets to trafficmcp itself.
- **Web UI.** Watch captures arrive, filter the request table, inspect headers, bodies and timings, and copy requests as curl commands.
- **Programs.** The Log, the details, MCP and HAR files name the program that sent a request, such as `node.exe`. The filter `process:node` finds its requests.
- **Model calls.** Calls in the formats of Anthropic Messages, OpenAI Chat Completions and OpenAI Responses open as a conversation, with tokens, time to the first token and the approximate cost at list prices. Streamed replies are put together. The Overview adds them up by model, `type:model` finds them, agents get them in a short form, and `-prices` sets other prices.
- **HAR.** Import captures and export filtered sessions from the UI, CLI or API. Exports mask recognized secrets in text by default.
- **SAZ.** Import and export the session archives of Fiddler wherever HAR files work: in the UI, the CLI, the API and `record`. Times, programs, comments, WebSocket messages and what rules did survive the way out and back in. `trafficmcp saz import` also opens archives that have a password.
- **Record.** `trafficmcp record` runs one command, saves its requests as a masked HAR or SAZ file, and exits with the code of the command. It fits into CI jobs.
- **WebSocket.** Read the messages of `ws://` and `wss://` connections in the web UI, through MCP and in HAR files, also while a connection is open.
- **Upstream proxy.** `-upstream` or `TRAFFICMCP_UPSTREAM` sends all traffic through another HTTP or HTTPS proxy, with Basic login if needed. `-upstream-bypass` names hosts to reach directly.
- **Android (experimental).** `trafficmcp phone` uses `adb reverse` and the device proxy setting to capture traffic, with a watchdog and `phone off` for cleanup. Tested with simulated `adb`.
- **System integration.** `trust` and `untrust` manage CA trust or print platform-specific instructions. `-system-proxy` configures supported desktops and uses a watchdog to restore settings. `env` prints per-shell proxy and CA settings.
- **Storage limits.** Bodies over 1 MiB stream to temporary files. Memory and disk limits are configurable, and the oldest sessions are dropped as space is needed.
- **TLS passthrough.** Tunnel selected hosts without decryption. An optional fallback temporarily tunnels hosts after a rejected handshake when decryption has yet to succeed for that host.
- **Packaging.** Windows, macOS and Linux archives and checksums, Debian and RPM packages, a Homebrew source formula, and Scoop and Winget manifests.

The original header order is lost, WebSocket messages are not compressed on their way through, and rules do not apply to them. See [Known limits](https://github.com/Prateeks16/trafficmcp/blob/main/GUIDE.md#known-limits).
