# trafficmcp

trafficmcp is a free HTTP and HTTPS debugging proxy for coding agents. It runs on your own machine, decrypts HTTPS with a root certificate that is unique to that machine, and records every request, so that an agent or a script can see what your program really sent and received. It is one Go binary with no other dependencies.

**Status: early development.** Today it has the proxy, an in-memory store, a web UI, an MCP server for coding agents, a small local API, and commands that get the traffic of browsers and terminals into the proxy.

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

## Get your traffic into the proxy

A program has to use the proxy, and for HTTPS it also has to trust the CA certificate of trafficmcp. There is a command for each kind of program. When `trafficmcp start` is ready, it shows the ones that you still need.

### Terminals: `trafficmcp env`

This prints commands that set environment variables, such as `HTTPS_PROXY`. Your shell has to run them, and they count for this one terminal only:

| Shell | Use the proxy | Stop using it |
| --- | --- | --- |
| PowerShell | `trafficmcp env \| Invoke-Expression` | `trafficmcp env -unset \| Invoke-Expression` |
| bash, zsh | `eval "$(trafficmcp env)"` | `eval "$(trafficmcp env -unset)"` |
| fish | `trafficmcp env \| source` | `trafficmcp env -unset \| source` |
| cmd | run `trafficmcp env`, then copy its lines and paste them | the same with `trafficmcp env -unset` |

It detects the shell. If it is wrong, name the shell, as in `trafficmcp env -shell bash`. If the proxy does not listen at `127.0.0.1:8888`, add `-listen` with its address.

Programs also learn from these variables which certificates to trust, so you do not need `trafficmcp trust` for Node.js, Python and most others. Many of them use the given file *instead of* their own list. With only our CA in it, they could not reach any server without the proxy. So they get `trafficmcp-bundle.pem`, which has the root certificates of your system as well. It is made again after 7 days. curl and Git on Windows need a bit more, see [Known limits](#known-limits).

### Browsers: `trafficmcp trust` and `-system-proxy`

```sh
trafficmcp trust                 # once
trafficmcp start -system-proxy
```

**`trafficmcp trust`** makes your system trust the CA certificate. `trafficmcp trust -status` only tells whether it does, and `trafficmcp untrust` removes this one certificate again.

- **Windows:** it goes into the root certificates of your user. Windows asks you first, and shows a thumbprint that has to match the one in the terminal.
- **macOS:** it goes into your login keychain. macOS may ask for your password.
- **Linux:** every distribution does this in its own way, so you get the commands to run.
- **Firefox** has its own list on every system. The command prints what to do.

Whoever has the private key of the CA can read and change the HTTPS traffic of a computer that trusts it. The key was made on your machine and stays there. Run `trafficmcp untrust` when you no longer need trafficmcp.

**`-system-proxy`** makes trafficmcp the proxy in the settings of your system, until it ends. It works with `trafficmcp mcp` as well. On Windows, macOS and desktops like GNOME it does that by itself, and for other Linux desktops it prints what to set.

Your old settings come back, also when something goes wrong:

- They are saved to a file before anything changes.
- Ctrl-C, closing the terminal, and an agent that ends its MCP server all restore them.
- If trafficmcp crashes or is killed, a second small process restores them. It does nothing but wait for that. What it did is in `watchdog.log`, next to the CA certificate.
- If both are gone, for example after a power cut, the next `trafficmcp start` restores them. `trafficmcp proxy off` does it without starting anything.
- If you have chosen another proxy in the meantime, or none, your choice stays.

### Phones (Android)

Install [Android SDK Platform-Tools](https://developer.android.com/tools/releases/platform-tools). Enable USB debugging and approve the prompt on the device, or pair and connect using [wireless debugging](https://developer.android.com/tools/adb#connect-to-a-device-over-wi-fi). Then run:

```sh
trafficmcp phone
trafficmcp phone -serial emulator-5554 -listen 127.0.0.1:8888
```

Run `adb devices -l` to find the serial when more than one device is ready. Use `-adb` to give the path to `adb` if it is outside your SDK and `PATH`.

The command saves the device's global proxy settings, adds an `adb reverse` rule, and points the device at `127.0.0.1` on the chosen port. The proxy, UI, API and MCP server still listen on your computer's loopback addresses. Chrome and WebView on an emulator use its global proxy. To have a stdio MCP client start and stop the Android session itself, set its command to `trafficmcp mcp -phone` with the desired device flags.

For HTTPS, the command copies `trafficmcp-ca.crt` to Downloads on the device. On Android 11 and later, go to **Settings > Security > Encryption & credentials > Install a certificate > CA certificate**, then select the file. The Settings labels can vary by device.

In your app's `res/xml/network_security_config.xml`, add the debug trust override. Merge it into your existing configuration if you already have one.

```xml
<network-security-config>
    <debug-overrides>
        <trust-anchors>
            <certificates src="user" />
        </trust-anchors>
    </debug-overrides>
</network-security-config>
```

Set `android:networkSecurityConfig="@xml/network_security_config"` on `<application>` in `AndroidManifest.xml`. The override applies to debuggable builds. Most store apps ignore user-installed CAs, and pinning enforced by the app or its HTTP library can still prevent capture. iOS is outside the scope of this command.

On exit, trafficmcp restores the saved proxy settings, removes its reverse rule and deletes the certificate from Downloads. A separate watchdog tries the same cleanup if trafficmcp is killed. If the device has disconnected, reconnect it under the same `adb` serial and run `trafficmcp phone off -serial SERIAL`, or start another `phone` session for that device. A proxy setting you changed during the session is preserved. Android versions can differ in when they apply restored proxy scripts or exclusion lists.

With `-keep`, a normal exit leaves the proxy setting and reverse rule on the device even though the local proxy has stopped. Run `trafficmcp phone off -serial SERIAL` to restore the saved settings. Remove the installed CA manually when finished, under **Settings > Security > Encryption & credentials > Trusted credentials > User**.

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

The agent sees nothing until the program it works on uses the proxy. In the terminal where the program runs, use [`trafficmcp env`](#terminals-trafficmcp-env). For a browser, see [above](#browsers-trafficmcp-trust-and--system-proxy).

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

- **curl on Windows** needs `--ssl-no-revoke`, because it asks for a revocation list, and a local CA has none. It also ignores the certificates from `trafficmcp env`. Pass them with `--cacert`, or use `trafficmcp trust`.
- **Git for Windows** ignores the certificates from `trafficmcp env` too, unless you allow it: `git -c http.schannelUseSSLCAInfo=true clone ...`.
- **The order of headers is not kept.** Go, the language of trafficmcp, stores them in a map, which has no order. So they are shown sorted by name.
- **The certificate bundle on Windows can miss a root certificate.** Windows downloads some of them only when it first needs them. This can affect a program in a terminal with `trafficmcp env` when it goes around the proxy.
- **A proxy script (PAC) on macOS** stays active with `-system-proxy`, and can send some hosts around trafficmcp.
- **HTTPS to a bare IP address**, such as `https://127.0.0.1:8443`, fails. This is a problem in go-mitmproxy, the library behind the proxy. Use a host name such as `localhost`.
- **Some failed HTTPS connections are only logged, not captured:** a server whose certificate is not trusted, and a client that rejects the CA of trafficmcp. Capturing them would mean giving up HTTP/2 between the client and the proxy. The log goes to the terminal of `start` (`start -v` shows more). A rejected CA appears there only as a short TLS error, such as `EOF`.
- **WebSocket messages** pass through, but are not captured yet.
- The proxy and the API accept connections from this machine only.

## Good to know

- Captured requests can contain passwords, cookies and tokens. They are kept in memory only, and the API answers only to this machine. Secrets are masked in the MCP tools, but not in the web UI, in `trafficmcp changes` and under `/api/`.
- The folder of the CA certificate also holds its private key (`trafficmcp-ca.key`). Never share that file.
- Only `trafficmcp trust` and `untrust` change which certificates your system trusts, and only `-system-proxy` changes its proxy settings.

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
