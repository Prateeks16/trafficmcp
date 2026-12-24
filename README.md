# trafficmcp

trafficmcp is a free HTTP and HTTPS debugging proxy for coding agents. It runs on your own machine, decrypts HTTPS with a root certificate that is unique to that machine, and records every request, so that an agent or a script can see what your program really sent and received. It is one Go binary with no other dependencies.

**Status: early development.** Today it has the proxy, an in-memory store, a web UI, an MCP server for coding agents, a small local API, and commands that get the traffic of browsers and terminals into the proxy.

See the [changelog](CHANGELOG.md) for release changes.

## Build

Needs Go 1.27 or newer.

```sh
go build ./cmd/trafficmcp
```

## Install

From a local checkout:

```sh
go install ./cmd/trafficmcp
trafficmcp version
```

After the first public release, use `go install github.com/Prateeks16/trafficmcp/cmd/trafficmcp@latest` or download an archive from GitHub Releases. With an up-to-date Homebrew, run:

```sh
brew install Prateeks16/tap/trafficmcp
```

Homebrew installs Go as a build dependency and builds trafficmcp on your machine. Allow a few minutes for the build. The planned Windows package manager commands are `winget install Prateeks16.trafficmcp` and `scoop bucket add prateeks16 https://github.com/Prateeks16/scoop-bucket` followed by `scoop install prateeks16/trafficmcp`.

The macOS downloads lack Developer ID signatures and notarization. The Windows downloads lack publisher signatures. `go install` and Homebrew build from source and avoid the download warning. If you trust the release download:

- macOS may say it can't verify the developer. After trying to open the binary, choose **Open Anyway** under **System Settings → Privacy & Security**. [Apple Support](https://support.apple.com/en-us/102445)
- Microsoft Defender SmartScreen may show **Windows protected your PC**. Choose **More info → Run anyway** if that option is available. [Microsoft Learn](https://learn.microsoft.com/windows/apps/package-and-deploy/smartscreen-reputation)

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

### One command: `trafficmcp record`

This runs a command with the same variables, and saves its requests as a [HAR file](#har-files) when it ends. It needs no other terminal and no running trafficmcp, so it also fits into scripts and CI jobs:

```sh
trafficmcp record -har out.har -- npm test
```

```
trafficmcp: 42 requests, 3 failed, saved to out.har
```

- Without `-har`, the file is `trafficmcp.har`. It is also saved if the command fails or is interrupted. If it cannot be replaced at the end, for example because another program has it open, a message names the file that has the requests instead.
- "Failed" counts what the web UI counts: a status of 400 or more, or no answer.
- Secrets in text are masked, as in every [HAR export](#har-files). `-unmask-all` saves the original values. `-unmask`, `-passthrough`, `-upstream`, `-max-memory` and `-max-disk` work as for `start`.
- Requests to `localhost` go past the proxy, unless you add `-local`. Programs written in Go never use a proxy for `localhost`, not even with `-local`. For them, use a host name of your own that points to `127.0.0.1`. With `-upstream`, name it in `-upstream-bypass` too.
- Programs that ignore the proxy variables are not recorded. If nothing was recorded, a message says so.

The exit code is that of the command, so a failed test still fails the CI job. Four codes are different:

| Exit code | Meaning |
| --- | --- |
| 125 | trafficmcp itself failed, for example because it could not save the file |
| 126 | the command was found, but could not be started |
| 127 | the command was not found |
| 128 + n | signal n ended the command (Linux and macOS) |

In GitHub Actions, keep the file with `actions/upload-artifact` and `if: always()`. The `record` job in [ci.yml](.github/workflows/ci.yml) is an example.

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

> **Experimental.** `trafficmcp phone` has been tested against a simulated `adb`, not yet on a real phone or emulator. Please [open an issue](https://github.com/Prateeks16/trafficmcp/issues) if it misbehaves on your device. If the device is left with the proxy setting on, `trafficmcp phone off -serial SERIAL` restores it.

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

`trafficmcp start` serves a page at `http://127.0.0.1:8889/`. It has a sidebar and two views.

**The sidebar** lists every host as a folder with its endpoints inside, how many requests each one got, and a mark when some went wrong: a red disc for server errors and failures, an orange ring for 4xx. Click a host to see only that host, or an endpoint to open its requests in the Log. What you picked appears as a label next to the filter, and works together with it. Unlike the `host:` filter, it tells ports apart, so `localhost:3000` and `localhost:4010` are two hosts. A HAR export follows the filter only, not this label.

**Overview** answers "is anything broken?" for the last 5 minutes (or 15 minutes, an hour, or everything). The first line says how many requests there were, how many failed (any 4xx, 5xx or missing answer), and when the page last got something new. Requests appear by themselves; the round arrow (or `R`) loads them all again. Under it, failures are grouped by endpoint (`/users/41` and `/users/42` count as `/users/:id`); click a group to see its requests in the Log, with the newest one open. A timeline and a status bar show the traffic, and a host list shows requests, errors, p50 and p95 times per host; click a host to see only that one.

**Log** shows every request in a table, and new ones as they happen. Select a row to see the request and its response side by side: headers, query, both bodies (JSON with line numbers, and parts that you can close) and timing. **Copy as curl** copies a command for a POSIX shell, such as bash or Git Bash, that repeats the request. For a binary, compressed or very large body, that command gets the body from trafficmcp, which has to be running then.

The box at the top filters both views. All terms must match:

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
| O, L | opens the Overview, or the Log |
| Up, Down | selects another request |
| Enter | goes to the response, and Esc goes back |
| S | shows or hides the sidebar |
| / | goes to the filter |
| Esc | clears the filter and what you picked, to show all requests |

**The request details and copied commands show original values**, including passwords and tokens. The toolbar exports HAR files with text secrets masked by default.

Headers are sorted by name. The order in which they were sent is not known.

## WebSocket

A WebSocket connection (`ws://` or `wss://`) appears as soon as it is open, with the status 101 and the type `websocket`. The **Messages** tab shows what went over it, and new messages while it stays open. The filter `type:websocket` finds these connections.

trafficmcp keeps the newest 1,000 messages of each connection, up to 1 MiB together, and the first 64 KiB of each message. The counts and sizes include all messages. The table shows a connection as `open` until you select it or refresh (`R`).

The client and the server agree on everything between themselves, such as cookies, the subprotocol, or a refusal like 401. There is one exception: trafficmcp takes the offer to compress messages (`Sec-WebSocket-Extensions`) out of the request, so that it can read them. The captured request still shows it.

## HAR files

Use **Export HAR** to download the sessions that match the current web filter. Use **Import HAR** to open a HAR from Chrome DevTools, Firefox or another trafficmcp instance. Imported sessions get new IDs and appear as `imported` in the table and the changes feed.

The CLI uses the running proxy. Pass `-api` if it listens on a different port.

```sh
trafficmcp har export -o login.har method:POST host:example.com
trafficmcp har import login.har
```

Without `-o`, the CLI writes the HAR to stdout and reports the masking mode on stderr. HAR exports use the same masking rules as MCP for text. Binary payloads are included. Use `har export -unmask` or `GET /api/har?unmask=1` when you need original values. The loopback API accepts a HAR up to 512 MiB in `POST /api/har`. WebSocket messages are stored as Chrome does it, in `_webSocketMessages`, and an import brings them back. Imports skip malformed entries and unsupported schemes such as `data:`, and report both counts plus the first skip reason. A damaged JSON stream stops the import and leaves any earlier entries in the session list.

## Capture storage

The running proxy keeps up to 1 GiB of retained session data in memory by default. Request and response bodies over 1 MiB stream to a private temporary folder named `trafficmcp-<pid>`. The disk limit defaults to 4 GiB. The oldest sessions and their files are dropped as space is needed. A body that cannot fit on disk still reaches the client, and its capture may be incomplete. `-max-memory` and `-max-disk` accept bytes or binary units such as `64MB`.

The process removes its body directory on exit. Startup removes a leftover directory for the current PID and checks for directories left by dead processes. `-max-memory` counts retained session metadata and in-memory bodies. The process also uses memory for active streams, temporary allocations from reads such as HAR export, and the Go runtime. By default the Go collector uses a soft target of 125% of `-max-memory` plus 32 MiB. Set `GOMEMLIMIT` to supply your own target. Export a HAR to keep traffic after the proxy stops.

## TLS passthrough

Use `-passthrough` with `start`, `mcp`, `phone` or `record` to tunnel selected HTTPS hosts:

```sh
trafficmcp start -passthrough login.example.com,*.payments.example.com
```

You can also put one pattern per line in `passthrough.txt`, next to the CA certificate. `#` starts a comment. `*.payments.example.com` matches subdomains at any depth. Add `payments.example.com` separately to match that exact host.

When a client rejects the proxy certificate and the host has yet to complete a decrypted handshake in this run, new connections to that host pass through for five minutes. A later rejection after a successful handshake leaves decryption enabled and records a failed CONNECT with a hint about the CA. Pass `-no-auto-passthrough` to any of these commands to disable this fallback. The configured passthrough list still applies. Each completed tunnel appears as `tunnel` with its host and port, bytes sent and received, duration, and reason (`listed` or `auto`). A tunnel carries encrypted bytes, so it has no captured HTTP headers or bodies.

## Upstream proxy

In some networks, the internet can only be reached through a proxy. Tell trafficmcp to use it with `start`, `mcp`, `phone` or `record`:

```sh
trafficmcp start -upstream http://user:password@proxy.example.com:8080
```

Or put the address into the variable `TRAFFICMCP_UPSTREAM`. That is better for a password, because other users of the computer may see the command line. Write special characters in it as in a URL, such as `%40` for `@`.

- All traffic takes this way: HTTP, decrypted HTTPS, WebSocket connections and tunnels.
- `localhost`, names that end in `.localhost`, and loopback addresses such as `127.0.0.1` are reached directly. Other names and addresses of this computer are not known to be local, so list them in `-upstream-bypass`. Add any other host there too: `-upstream-bypass intranet.example.com,*.corp.example.com`, in the same form as for `-passthrough`.
- The proxy can be an `http://` or `https://` one, without a login or with a user and password (Basic).
- The password is never shown or stored. If the proxy refuses the login, the failed request says so.
- `HTTP_PROXY` and `HTTPS_PROXY` are ignored here, because they often point to trafficmcp itself.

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
| `get_request` | one request and its response: headers, and the start or an outline of each body, or the last messages of a WebSocket |
| `get_body` | any part of a body, or of the list of WebSocket messages, as text |
| `search` | requests that contain a text, also in WebSocket messages, with a snippet |
| `changes_since` | what is new since the last call |
| `wait_for_request` | the next request that matches, as soon as it has finished |
| `export_curl` | a `curl` command that repeats a request |
| `export_har` | the path and entry count of a masked HAR saved locally |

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
- **An upstream TLS verification failure** is reported in the proxy log. The client still has to trust the origin server when trafficmcp passes the connection through.
- **WebSocket messages** are never compressed on their way through trafficmcp, so a bug in the compression itself does not show. WebSocket over HTTP/2 is not supported; clients use HTTP/1.1 instead.
- **An upstream proxy** cannot come from a proxy script (PAC file), use SOCKS, or need a login with NTLM or Kerberos.
- **`trafficmcp phone` is experimental.** It is untested on real Android devices. iOS is not supported.
- The proxy and the API accept connections from this machine only.

## Good to know

- Captured requests can contain passwords, cookies and tokens. They stay in memory or the run's private body directory, and the API answers only to this machine. The web UI, `trafficmcp changes` and the detail API show original values. MCP and HAR export mask by default.
- The folder of the CA certificate also holds its private key (`trafficmcp-ca.key`). Never share that file.
- Only `trafficmcp trust` and `untrust` change which certificates your system trusts, and only `-system-proxy` changes its proxy settings.

See the [security policy](SECURITY.md) for private vulnerability reports and CA key locations.

## Benchmark

[bench/](bench/README.md) measures whether trafficmcp helps Claude Code and Codex fix network bugs (six tasks with planted bugs, each run with and without trafficmcp), and what the proxy costs in speed and memory. It runs locally with your own agent plans.

## Development

See [Contributing](CONTRIBUTING.md) for build, test and CI commands.

The web UI is plain HTML, CSS and JavaScript in `web/ui`, with no build step. The files become part of the program, so restart it after a change. To try the UI with a lot of traffic, let trafficmcp make some up:

```sh
go run ./cmd/trafficmcp start -demo 10000
```

It starts with that many requests, and adds another one every 200 ms. The flag is not in the help text, as it is of no use otherwise.

## Releasing

Check a packaging snapshot in **Actions → Packaging**, or run `goreleaser check` and `goreleaser release --snapshot --clean` locally. Replace `Unreleased` in the changelog's version heading with the release date. Tag the reviewed commit on `main` with a version such as `v0.1.0` and push the tag. The **Release** workflow runs the Linux checks, verifies the tag and changelog, and publishes the packages with the matching changelog notes.

Once the repository is public, enable [private vulnerability reporting](https://docs.github.com/en/code-security/how-tos/report-and-fix-vulnerabilities/configure-vulnerability-reporting/configure-for-a-repository) in its GitHub settings.

After the release is public, render the formula into `Formula/trafficmcp.rb` in a checkout of `Prateeks16/homebrew-tap`. Use the release tag and the full commit ID it points to.

```sh
tag=v0.1.0
sh packaging/homebrew/render-formula.sh "$tag" "$(git rev-parse "${tag}^{commit}")" ../homebrew-tap/Formula/trafficmcp.rb
```

Review the formula, then commit and push it in the tap repository.

The release run keeps the Scoop and Winget manifests in its `windows-manifests` artifact. Scoop publishing starts once the bucket repository and its `SCOOP_BUCKET_TOKEN` secret are configured. Submit the Winget manifests to `microsoft/winget-pkgs` after the downloads are public.

## License

MIT. The web UI includes the [Geist](https://github.com/vercel/geist-font) fonts, under the [SIL Open Font License](web/ui/fonts/OFL.txt). Release archives, Linux packages and the Homebrew formula include [third-party notices](THIRD_PARTY_NOTICES.txt).
