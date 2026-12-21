# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Users

Solo builders and small teams who build apps with a coding agent (Claude Code, Codex) and debug through it. The agent reads captured traffic through MCP; the human opens the web UI beside it to glance at what is happening, confirm what the agent saw, and dig into one request in detail. Long hand-debugging sessions in the UI, in the style of Fiddler or Charles, are a secondary use.

## Product Purpose

trafficmcp is a free, MIT-licensed HTTP(S) debugging proxy shipped as one Go binary. It records every request and response that passes through it (from terminals, browsers and Android devices) so that the developer and their coding agent see the real network traffic of the app they are building. Success: a failing request is found and understood in seconds, by the agent or by the human.

## Positioning

Agent-first and free with no caps: an MCP server with short, token-lean answers and secrets masked by default, one binary with one-command setup and an undo for every system change. HTTP Toolkit's MCP is capped on its free tier, Proxyman's MCP is part of a paid app, and the mitmproxy MCP add-ons need Python and manual certificate setup.

## Operating Context

- The UI runs at `http://127.0.0.1:8889/`, served by `trafficmcp start`, usually in a browser window next to a terminal or editor, either narrow (about 700 to 900 px) or full screen; both must work.
- Traffic arrives live; the table grows while the person watches.
- The same captures are read by the agent (MCP), the terminal (`trafficmcp changes`) and the UI.

## Capabilities and Constraints

- Web UI features: live request table, filter box with a small filter language (`host:`, `status:4xx`, `method:`, `type:`, `error`, `-` negation), detail view with the request beside its response (headers, query, bodies with JSON as a numbered tree, timing), copy as curl, HAR export and import, passthrough tunnel rows.
- Overview view: requests, failed and last updated for a time window (5m default), failures grouped by endpoint that open in the log, a timeline, a status mix, and a host list that narrows the page to one host.
- Sidebar: every host as a folder of endpoints, with counts and error marks over all captured requests. Picking one adds a scope next to the filter; it does not change the filter text, and it tells ports apart.
- Keyboard: O and L switch between Overview and Log, S shows or hides the sidebar, Up/Down select, Enter goes to the response, Esc goes back or shows all requests, `/` focuses the filter.
- The UI shows original values (passwords, tokens); MCP and HAR exports mask them.
- Stack: plain HTML, CSS and JavaScript in `web/ui`, no build step, embedded into the binary with `go:embed`. Tests in `web/web_test.go` must keep passing.
- Fully offline: the UI makes no requests outside trafficmcp's own loopback API. No CDNs; the fonts (Geist and Geist Mono) are bundled into the binary.
- Headers are shown sorted by name (Go does not keep their order).

## Evidence on Hand

No users, testimonials or benchmarks yet; v0.1 is not released. The token benchmark with Claude Code and Codex has not been run. Do not invent numbers or claims.

## Product Principles

- The agent is a first-class reader; the UI is where the human checks and digs in.
- Never leave the machine worse off: every system change is visible and has an undo.
- Show the real thing: real requests, real values, nothing invented or hidden from the person at the keyboard.
- Small and plain: one binary, no setup, no build step, code a learner can read.

## Accessibility & Inclusion

Keyboard operation of the table and detail view is required. Light and dark system themes must both read well.
