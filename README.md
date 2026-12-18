# trafficmcp

trafficmcp is a free HTTP and HTTPS debugging proxy for coding agents. It runs on your own machine, decrypts HTTPS with a root certificate that is unique to that machine, and records every request, so that an agent or a script can see what your program really sent and received. It is one Go binary with no other dependencies.

**Status: early development.** Today it has the proxy, an in-memory store, a web UI, an MCP server for coding agents and a small local API.

## Build

Needs Go 1.27 or newer.

```sh
go build ./cmd/trafficmcp
```

## Run

Start the proxy. It prints the address of the [web UI](#web-ui), its other addresses, and the path of its CA certificate:

```sh
go run ./cmd/trafficmcp start
```

In another terminal, send requests through it, using that path:

```sh
curl -x http://127.0.0.1:8888 http://example.com
curl -x http://127.0.0.1:8888 --cacert <path of the CA certificate> https://example.com
```

On Windows, add `--ssl-no-revoke` to the second command (see [Known limits](#known-limits)).

Open `http://127.0.0.1:8889/` in a browser to see them. Or list what was captured in the terminal:

```sh
go run ./cmd/trafficmcp changes -since 0
```

```
1 200 GET example.com/ 577B 41ms html
2 200 GET example.com/ 577B 9ms html
next 2
```

Pass the number after `next` as `-since` to see only what is new. For one request in full, open `http://127.0.0.1:8889/api/requests/1`.

## Web UI

`trafficmcp start` serves a page at `http://127.0.0.1:8889/`. It shows every request in a table, and new ones as they happen. Select a row to see its headers, both bodies (JSON as a tree) and its timing. **Copy as curl** copies a command for a POSIX shell, such as bash or Git Bash, that repeats the request. For a binary, compressed or very large body, that command gets the body from trafficmcp, which has to be running then.

The box at the top filters the table. All terms must match:

| Filter | Shows |
| --- | --- |
| `login` | URLs that contain this text |
| `host:example.com` | this host and its subdomains |
| `status:404`, `status:4xx`, `status:>=400` | the status of the response |
| `method:POST type:json` | JSON responses to POST requests |
| `error` | requests that failed |
| `-host:cdn.example.com` | everything except this; works with every term |

| Key | Does |
| --- | --- |
| Up, Down | selects another request |
| Enter | goes to the details, and Esc goes back |
| / | goes to the filter |
| Esc | clears the filter |

**The page shows secrets as they are**, such as passwords and tokens, because it is your own traffic on your own machine. Only the tools for agents mask them. Think of this before you share your screen or a copied command.

Headers are sorted by name. The order in which they were sent is not known.

## Connect a coding agent

trafficmcp is an [MCP](https://modelcontextprotocol.io) server, in two forms:

- **stdio:** the agent starts `trafficmcp mcp` itself. If no trafficmcp is running yet, this also starts the proxy, which then ends together with the agent. If one is running, it connects to that one, so several agents and you see the same traffic.
- **HTTP:** the agent connects to `http://127.0.0.1:8889/mcp`, while you keep `trafficmcp start` running.

The commands below expect `trafficmcp` in your `PATH` (`go install ./cmd/trafficmcp` puts it into Go's `bin` folder). Otherwise, write the full path of the program.

**Claude Code**, with one of these:

```sh
claude mcp add trafficmcp -- trafficmcp mcp
claude mcp add --transport http trafficmcp http://127.0.0.1:8889/mcp
```

**Codex**, in `~/.codex/config.toml`:

```toml
[mcp_servers.trafficmcp]
command = "trafficmcp"
args = ["mcp"]
# For HTTP, write this instead of command and args:
# url = "http://127.0.0.1:8889/mcp"

# Codex stops a tool after 60 seconds, but wait_for_request can take up to 120.
tool_timeout_sec = 130
```

**Other MCP clients** mostly read JSON like this:

```json
{
  "mcpServers": {
    "trafficmcp": {
      "command": "trafficmcp",
      "args": ["mcp"]
    }
  }
}
```

For HTTP, the entry is usually `{"type": "http", "url": "http://127.0.0.1:8889/mcp"}`. The names differ a little between clients.

### Send traffic through the proxy

The agent sees nothing until the program it works on uses the proxy. Most programs read these variables:

```sh
export HTTP_PROXY=http://127.0.0.1:8888
export HTTPS_PROXY=http://127.0.0.1:8888
```

For HTTPS, the program must also trust the CA certificate that trafficmcp prints when it starts. How to do that depends on the program: `curl --cacert <path>`, `NODE_EXTRA_CA_CERTS=<path>` for Node.js, `REQUESTS_CA_BUNDLE=<path>` for the Python package requests. Node.js 24 and newer also needs `NODE_USE_ENV_PROXY=1` to read the proxy variables.

### Tools

| Tool | What it returns |
| --- | --- |
| `list_requests` | captured requests, newest first, one line each |
| `get_request` | one request and its response: headers, and the start or an outline of each body |
| `get_body` | any part of a body, as text |
| `search` | requests that contain a text, with a snippet |
| `changes_since` | what is new since the last call |
| `wait_for_request` | the next request that matches, as soon as it has finished |
| `export_curl` | a `curl` command that repeats a request |

Most tools take a filter, in the same language as the [web UI](#web-ui).

### Secrets

The MCP tools mask secrets, like `Authorization: Bearer [masked, 42 chars]`: the headers that carry credentials, cookies, fields with names like `password` or `token`, the parameters `code` and `key` of URLs and forms, and text that looks like a well-known kind of key. To show a value anyway, start trafficmcp with `-unmask` and the name of its header, cookie or field. The flag can be repeated:

```sh
trafficmcp start -unmask X-Api-Key -unmask code
```

Masking goes by names and known patterns, so it cannot find every secret. One that is part of a URL path, or in the middle of a sentence, is shown. Use test accounts where you can.

## Known limits

- **curl on Windows** needs `--ssl-no-revoke` together with `--cacert`. It asks for a revocation list, and a local CA has none.
- **HTTPS to a bare IP address**, such as `https://127.0.0.1:8443`, fails. This is a problem in go-mitmproxy, the library behind the proxy. Use a host name such as `localhost`.
- **Some failed HTTPS connections are only logged, not captured:** a server whose certificate is not trusted, and a client that rejects the CA of trafficmcp. Capturing them would mean giving up HTTP/2 between the client and the proxy. The log goes to the terminal of `start` (`start -v` shows more). A rejected CA appears there only as a short TLS error, such as `EOF`.
- **WebSocket messages** pass through, but are not captured yet.
- The proxy and the API accept connections from this machine only.

## Good to know

- Captured requests can contain passwords, cookies and tokens. They are kept in memory only, and the API answers only to this machine. Secrets are masked in the MCP tools, but not in the web UI, in `trafficmcp changes` and under `/api/`.
- The folder of the CA certificate also holds its private key (`trafficmcp-ca.key`). Never share that file.
- trafficmcp does not change your system's proxy settings or its trusted certificates.

## Development

```sh
go test ./...
```

The web UI is plain HTML, CSS and JavaScript in `web/ui`, with no build step. The files become part of the program, so restart it after a change. To try the UI with a lot of traffic, let trafficmcp make some up:

```sh
go run ./cmd/trafficmcp start -demo 10000
```

It starts with that many requests, and adds another one every 200 ms. The flag is not in the help text, as it is of no use otherwise.

## License

MIT
