# Guide

All parts of sentreq in detail. The [README](README.md) shows how to install it and try it.

- [Get your traffic into the proxy](#get-your-traffic-into-the-proxy)
- [Web UI](#web-ui)
- [In the terminal: `sentreq changes`](#in-the-terminal-sentreq-changes)
- [Model calls](#model-calls)
- [API descriptions](#api-descriptions)
- [Rules](#rules)
- [Slow networks](#slow-networks)
- [WebSocket](#websocket)
- [HAR and SAZ files](#har-and-saz-files)
- [Capture storage](#capture-storage)
- [TLS passthrough](#tls-passthrough)
- [Upstream proxy](#upstream-proxy)
- [Connect a coding agent](#connect-a-coding-agent)
- [Known limits](#known-limits)

## Get your traffic into the proxy

A program has to use the proxy, and for HTTPS it also has to trust the CA certificate of sentreq. There is a command for each kind of program. When `sentreq start` is ready, it shows the ones that you still need.

`sentreq start` also prints where that certificate is. For a program that takes a proxy and a certificate itself, such as curl:

```sh
curl -x http://127.0.0.1:8888 --cacert <path of the CA certificate> https://example.com
```

On Windows, add `--ssl-no-revoke` (see [Known limits](#known-limits)).

### Terminals: `sentreq env`

This prints commands that set environment variables, such as `HTTPS_PROXY`. Your shell has to run them, and they count for this one terminal only:

| Shell | Use the proxy | Stop using it |
| --- | --- | --- |
| PowerShell | `sentreq env \| Invoke-Expression` | `sentreq env -unset \| Invoke-Expression` |
| bash, zsh | `eval "$(sentreq env)"` | `eval "$(sentreq env -unset)"` |
| fish | `sentreq env \| source` | `sentreq env -unset \| source` |
| cmd | run `sentreq env`, then copy its lines and paste them | the same with `sentreq env -unset` |

It detects the shell. If it is wrong, name the shell, as in `sentreq env -shell bash`. If the proxy does not listen at `127.0.0.1:8888`, add `-listen` with its address.

Programs also learn from these variables which certificates to trust, so you do not need `sentreq trust` for Node.js, Python and most others. Many of them use the given file *instead of* their own list. With only our CA in it, they could not reach any server without the proxy. So they get `sentreq-bundle.pem`, which has the root certificates of your system as well. It is made again after 7 days. curl and Git on Windows need a bit more, see [Known limits](#known-limits).

### One command: `sentreq record`

This runs a command with the same variables, and saves its requests as a [HAR file](#har-and-saz-files) when it ends. It needs no other terminal and no running sentreq, so it also fits into scripts and CI jobs:

```sh
sentreq record -har out.har -- npm test
```

```
sentreq: 42 requests, 3 failed, saved to out.har
```

- Without `-har`, the file is `sentreq.har`. With a name that ends in `.saz`, it is a [file for Fiddler](#har-and-saz-files). It is also saved if the command fails or is interrupted. If it cannot be replaced at the end, for example because another program has it open, a message names the file that has the requests instead.
- "Failed" counts what the web UI counts: a status of 400 or more, or no answer.
- Secrets in text are masked, as in every [HAR export](#har-and-saz-files). `-unmask-all` saves the original values. `-unmask`, `-passthrough`, `-upstream`, `-rules`, `-network`, `-max-memory` and `-max-disk` work as for `start`.
- Requests to `localhost` go past the proxy, unless you add `-local`. Programs written in Go never use a proxy for `localhost`, not even with `-local`. For them, use a host name of your own that points to `127.0.0.1`. With `-upstream`, name it in `-upstream-bypass` too.
- Programs that ignore the proxy variables are not recorded. If nothing was recorded, a message says so.

The exit code is that of the command, so a failed test still fails the CI job. Four codes are different:

| Exit code | Meaning |
| --- | --- |
| 125 | sentreq itself failed, for example because it could not save the file |
| 126 | the command was found, but could not be started |
| 127 | the command was not found |
| 128 + n | signal n ended the command (Linux and macOS) |

#### In GitHub Actions

The action of this repository downloads sentreq, records your commands, and lists the failed requests in the summary of the job. The step fails if the commands fail:

```yaml
- uses: Prateeks16/sentreq@v0.3.0
  with:
    run: npm test
- uses: actions/upload-artifact@v7
  if: always()
  with:
    name: requests
    path: sentreq.har
```

Set `local: true` to record requests to `localhost` too, and `har` for another file that ends in `.har`. The action downloads the version of sentreq that its tag names; `version` chooses another. It runs on Linux, macOS and Windows. Everybody who can read the repository can download such a file, and [masking cannot find every secret](#secrets).

### Browsers: `sentreq trust` and `-system-proxy`

```sh
sentreq trust                 # once
sentreq start -system-proxy
```

**`sentreq trust`** makes your system trust the CA certificate. `sentreq trust -status` only tells whether it does, and `sentreq untrust` removes this one certificate again.

- **Windows:** it goes into the root certificates of your user. Windows asks you first, and shows a thumbprint that has to match the one in the terminal.
- **macOS:** it goes into your login keychain. macOS may ask for your password.
- **Linux:** every distribution does this in its own way, so you get the commands to run.
- **Firefox** has its own list on every system. The command prints what to do.

Whoever has the private key of the CA can read and change the HTTPS traffic of a computer that trusts it. The key was made on your machine and stays there. Run `sentreq untrust` when you no longer need sentreq.

**`-system-proxy`** makes sentreq the proxy in the settings of your system, until it ends. It works with `sentreq mcp` as well. On Windows, macOS and desktops like GNOME it does that by itself, and for other Linux desktops it prints what to set.

Your old settings come back, also when something goes wrong:

- They are saved to a file before anything changes.
- Ctrl-C, closing the terminal, and an agent that ends its MCP server all restore them.
- If sentreq crashes or is killed, a second small process restores them. It does nothing but wait for that. What it did is in `watchdog.log`, next to the CA certificate.
- If both are gone, for example after a power cut, the next `sentreq start` restores them. `sentreq proxy off` does it without starting anything.
- If you have chosen another proxy in the meantime, or none, your choice stays.

### Phones (Android)

> **Experimental.** `sentreq phone` has been tested against a simulated `adb`, not yet on a real phone or emulator. Please [open an issue](https://github.com/Prateeks16/sentreq/issues) if it misbehaves on your device. If the device is left with the proxy setting on, `sentreq phone off -serial SERIAL` restores it.

Install [Android SDK Platform-Tools](https://developer.android.com/tools/releases/platform-tools). Enable USB debugging and approve the prompt on the device, or pair and connect using [wireless debugging](https://developer.android.com/tools/adb#connect-to-a-device-over-wi-fi). Then run:

```sh
sentreq phone
sentreq phone -serial emulator-5554 -listen 127.0.0.1:8888
```

Run `adb devices -l` to find the serial when more than one device is ready. Use `-adb` to give the path to `adb` if it is outside your SDK and `PATH`.

The command saves the device's global proxy settings, adds an `adb reverse` rule, and points the device at `127.0.0.1` on the chosen port. The proxy, UI, API and MCP server still listen on your computer's loopback addresses. Chrome and WebView on an emulator use its global proxy. To have a stdio MCP client start and stop the Android session itself, set its command to `sentreq mcp -phone` with the desired device flags.

For HTTPS, the command copies `sentreq-ca.crt` to Downloads on the device. On Android 11 and later, go to **Settings > Security > Encryption & credentials > Install a certificate > CA certificate**, then select the file. The Settings labels can vary by device.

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

On exit, sentreq restores the saved proxy settings, removes its reverse rule and deletes the certificate from Downloads. A separate watchdog tries the same cleanup if sentreq is killed. If the device has disconnected, reconnect it under the same `adb` serial and run `sentreq phone off -serial SERIAL`, or start another `phone` session for that device. A proxy setting you changed during the session is preserved. Android versions can differ in when they apply restored proxy scripts or exclusion lists.

With `-keep`, a normal exit leaves the proxy setting and reverse rule on the device even though the local proxy has stopped. Run `sentreq phone off -serial SERIAL` to restore the saved settings. Remove the installed CA manually when finished, under **Settings > Security > Encryption & credentials > Trusted credentials > User**.

## Web UI

`sentreq start` serves a page at `http://127.0.0.1:8889/`. It has a sidebar and three views.

**The sidebar** lists every host as a folder with its endpoints inside, how many requests each one got, and a mark when some went wrong: a red disc for server errors and failures, an orange ring for 4xx. Click a host to see only that host, or an endpoint to open its requests in the Log. What you picked appears as a label next to the filter, and works together with it. Unlike the `host:` filter, it tells ports apart, so `localhost:3000` and `localhost:4010` are two hosts. An export follows the filter only, not this label.

**Overview** answers "is anything broken?" for the last 5 minutes (or 15 minutes, an hour, or everything). The first line says how many requests there were, how many failed (any 4xx, 5xx or missing answer), and when the page last got something new. Requests appear by themselves; the round arrow (or `R`) loads them all again. Under it, failures are grouped by endpoint (`/users/41` and `/users/42` count as `/users/:id`); click a group to see its requests in the Log, with the newest one open. A timeline and a status bar show the traffic, and a host list shows requests, errors, p50 and p95 times per host; click a host to see only that one.

**Log** shows every request in a table, and new ones as they happen. Select a row to see the request and its response side by side: headers, query, both bodies (JSON with line numbers, and parts that you can close) and timing. **Copy** copies what repeats the request: a curl command for a POSIX shell, such as bash or Git Bash, or a program in Python (with the package `requests`), JavaScript (with `fetch`, for Node.js) or Go. A binary, compressed or very large body does not fit in there. Then the curl command gets it from sentreq, which has to be running, and a program reads it from a file and says where to download that.

**Edit and send** opens the selected request in a form: change the method, the address, the headers or the body, and press **Send** (or Ctrl+Enter). **New request** (or `N`) starts with an empty form. The request goes through the proxy like any other, so rules apply to it, and it is captured with the mark `sent`. Then the new response opens, and beside it the tab **Answer of #12** has the old one. Redirects are not followed. A binary or incomplete body stays as it was captured, unless you replace it with a text. **Cancel** stops waiting for the answer. Requests to sentreq itself are refused.

**Compare** (or `C`) answers why one request worked and another did not. Press it on the first request, select the second one, and press it again. Ctrl and a click on another row does the same at once. The two then stand side by side: address, status, time, headers and bodies, with a `≠` in front of what differs. **Show all** adds what is the same. JSON is compared by its values, so the order of the names does not matter, and other texts line by line. Of a binary body you see the size and a SHA-256 (its first 16 digits). Times count as different from twice as long and 100 ms on.

**Rules** lists the [rules](#rules) that change traffic, and has the [simulated network](#slow-networks) over them. While any of them are on, every view says so under the top bar. It also says how many exchanges wait at a [breakpoint](#breakpoints).

The box at the top filters the Overview and the Log. All terms must match:

| Filter | Shows |
| --- | --- |
| `login` | URLs that contain this text |
| `host:example.com` | this host and its subdomains |
| `status:404`, `status:4xx`, `status:>=400` | the status of the response |
| `method:POST type:json` | JSON responses to POST requests |
| `error` | requests that failed |
| `rule` | requests that a rule answered, changed or delayed |
| `type:model` | [calls to language models](#model-calls) |
| `process:node` | requests of programs whose name contains this text |
| `-host:cdn.example.com` | everything except this; works with every term |

| Key | Does |
| --- | --- |
| O, L, U | opens the Overview, the Log, or the Rules |
| N | writes a new request |
| C | picks the selected request to compare it, or compares it with the one picked before |
| Up, Down | selects another request |
| Enter | goes to the response, and Esc goes back |
| S | shows or hides the sidebar |
| / | goes to the filter |
| Esc | clears the filter and what you picked, to show all requests |

**The request details and copied commands show original values**, including passwords and tokens. The toolbar exports files with text secrets masked by default.

Headers are sorted by name. The order in which they were sent is not known.

**Program** says which program on this computer sent a request, such as `node.exe`. The column hides when the table is narrow, and the details always have it, with the process ID. `phone` stands for requests that come through `adb`, `composer` for those you send from the form, and `replay` for those an agent sends again. It is empty if sentreq could not find out, see [Known limits](#known-limits).

## In the terminal: `sentreq changes`

`sentreq changes -since 0` lists what was captured, one line for each request:

```
1 200 GET example.com/ 577B 41ms html
2 200 GET example.com/ 577B 9ms html
next 2
```

Pass the number after `next` as `-since` to see only what is new. For one request in full, open `http://127.0.0.1:8889/api/requests/1`.

## Model calls

When a program calls a language model, sentreq shows the call as a conversation. A reply that came in hundreds of small events is one message again. It knows three formats, plain and streamed:

- Anthropic Messages (`/v1/messages`)
- OpenAI Chat Completions (`/v1/chat/completions`), which OpenRouter, Ollama, LM Studio, Azure and many others speak too
- OpenAI Responses (`/v1/responses`)

The path and the fields of the request decide, not the host. Such a call gets a **Model** tab as the first one on both sides of the details: the system prompt, the tools and the messages on the left; the model, the tokens, the cost, the reason why it stopped, and the reply on the right. If a stream broke off, it shows what had arrived, and says so. The Overview adds up the calls of the filter and the time window, by model.

Replies are shown as plain text. Markdown and HTML in them are not rendered, since anybody could have written them.

**The cost is an estimate.** It is the tokens times the list price, with the prices for cached tokens, large prompts and the service tier. The prices come with sentreq, from the price pages of Anthropic and OpenAI, and the date when they were read is beside each cost. A model without an exact match has no cost. `-prices` for `start`, `mcp` or `phone` adds models or replaces their prices, in dollars per million tokens:

```sh
sentreq start -prices prices.json
```

```json
{
  "models": {
    "my-model": { "input": 1.5, "output": 6, "cache_read": 0.15, "also": ["my-model-latest"] }
  }
}
```

The other fields are `cache_write`, `cache_write_long` (for the cache that lasts longer), `tiers` (a factor for each service tier, such as `{"batch": 0.5}`), and `above` (other prices for the whole call if its input has more than `tokens`: `{"tokens": 200000, "input": 3, "output": 9}`). The entry replaces the old one as a whole. A cost from this file says that it is at your price.

Model calls have [limits](#known-limits).

## API descriptions

Many APIs come with a description in the [OpenAPI](https://www.openapis.org) format, often a file called `openapi.yaml`. With it, sentreq can say what is wrong with a request, even if you have no similar one that worked:

```sh
sentreq start -openapi openapi.yaml
```

The details of a request then begin with what breaks the description:

```
Breaks the API description in 2 places (openapi.yaml, POST /orders)
  Request body quantity must be a whole number, but is text
  Request header X-Api-Key is missing
```

An agent sees the same in `get_request`. It can also pick the file itself, without the flag: ask it to "check the last order against openapi.yaml", and it uses the tool `check_request`.

**What is compared:** the path and the method, parameters in the path, query, headers and cookies, whether there are credentials, the type and the fields of the body, and of the response also the status and the headers. A body has to be JSON or a URL-encoded form, also with names such as `items[0][price]`. Others are only compared by their type.

**Which requests:** those to the `servers` in the file, and those to this machine, for a server that you develop. Add others with `-openapi-hosts staging.example.com,*.test.example.com`. If an agent names the file itself, the host does not matter.

Good to know:

- It reads OpenAPI 3.0 and later versions of 3, in YAML or JSON. Convert Swagger 2.0 first, for example with `npx swagger2openapi`. A description in several files has to become one, for example with `npx @redocly/cli bundle`.
- When you change the file, the next look at a request uses the new one.
- A message names the field and what belongs there, but not the value that was sent. For agents, a masked value itself is not judged, as the answer could give it away. All else is.
- Where sentreq cannot be certain, it reports nothing: for a regular expression that Go cannot read, `unevaluatedProperties`, and a schema that contains itself without end. Dates with no time zone are accepted, because many servers send them.
- Very large bodies are checked only in part, and the details say so.
- A break is a difference between the request and the description. The description can be the one that is wrong.
- Fields that the description does not mention are fine, unless it forbids them. Query parameters that it does not mention are listed, because they are often a typing mistake.

## Rules

A rule changes the requests that match it. To mock one, select it in the Log, press **Mock this**, then **Save**: from the next request on, sentreq gives the same answer, and the server is not asked. The mock works while the server is down, and also for a host name that does not exist, with `https://` as well.

**Which requests.** All parts that you fill in must fit: the host (as for `-passthrough`, with a port if you like), the path (`*` stands for any text, or use a regular expression), the method, a request header, and the status of the response.

**What happens.** One of the first four, or none, and any of the others that make sense with it:

| Action | Does |
| --- | --- |
| mock | answers with a status, headers and a body of yours |
| file | answers with the content of a file, read again for each request |
| block | answers 403, so that a program gets a clear answer and does not try again as after a lost connection |
| another server | sends the request somewhere else, for example from `api.example.com` to `http://localhost:3000` |
| headers | sets or removes headers of the request or the response |
| replace | replaces texts in the body of the request or the response |
| delay | waits before the request goes on; with a status to match, before the response does |
| pause | stops the request, the response or both until you let it go on, see [Breakpoints](#breakpoints) |

**Several rules.** They work from top to bottom. The first one that answers a request ends it: no rule below it is used, and none changes the answer. If two set the same header, the lower one wins. If two send a request to another server, the upper one counts. Every rule is compared with what the client asked for, not with what another rule made of it.

**What you see.** The Log, the API, MCP and HAR files show the request as the server got it and the response as your program got it. They mark it with `rule`, `mock`, `file` or `block`, and name the rules. What you did at a breakpoint is marked with `edited` or `manual`. If a rule could not do its work, the details say why.

Rules are kept in memory. **Export** saves them as a JSON file, and `-rules` loads one for `start`, `mcp`, `phone` or `record`:

```sh
sentreq record -rules offline.json -- npm test
```

```json
{
  "rules": [
    {
      "name": "Payments are down",
      "match": { "host": "api.example.com", "path": "/v1/payments/*", "method": "POST" },
      "actions": { "mock": { "status": 503, "headers": [{ "name": "Retry-After", "value": "5" }], "body": "{}" } }
    },
    {
      "name": "Local users service",
      "match": { "host": "api.example.com", "path_regex": "^/v[12]/users" },
      "actions": { "map_remote": "http://localhost:3000", "set_request_headers": [{ "name": "X-Debug", "value": "1" }] }
    }
  ]
}
```

The other parts of `match` are `header`, `header_contains` and `status`. The other actions are `map_local` (with `file`, `status` and `headers`), `block`, `remove_request_headers`, `replace_in_request` (a list of `old` and `new`), `set_response_headers`, `remove_response_headers`, `replace_in_response`, `delay_ms`, and `pause` (with `at`, which is `request`, `response` or `both`, and `limit_seconds`). `"off": true` keeps a rule for later. A mistake stops the start, with the name of the rule and the field. The file has bodies and headers as they are, without masking.

Rules have [limits](#known-limits).

### Breakpoints

A rule with the action **Pause it at a breakpoint** stops what matches, so that you can look at it, edit it, and let it go on. It shows in the Log as `waiting` at once. Select it, or press **Show** in the line under the top bar:

- **Continue** sends it with your changes, and **Continue unchanged** without them.
- **Answer yourself** gives the program an answer of yours. The server never sees the request.
- **Drop** ends the exchange, and the program gets no answer. Some programs then try again by themselves.
- **Continue all**, under the top bar, lets everything go on unchanged. Turning the rule off or deleting it does the same for what it holds.

A request stops once, after the changes of all rules and right before it is sent, wherever the rule is in the list. So what you see is what goes out. If a rule below it answers the request, it stops before that answer, and a rule above it that answers comes first. A response stops right before the program gets it. Answers of rules do not stop.

Nothing waits forever:

- After 5 minutes it goes on unchanged, and the details say so. A rule can have another limit, from 1 second to 1 hour.
- When the program gives up, the wait ends, and the exchange is stored as failed. Many programs have a time limit of their own, often 30 seconds.
- If that happens while you are writing, your text stays in view. You can open an edited request as a new one, or copy what you need.
- At most 100 exchanges wait at the same time. More pass, and say so.
- When sentreq ends, what waits is dropped and never sent. `sentreq record` has no web UI, so nothing stops there.

You edit the body as text, without compression, and sentreq fits `Content-Length` and `Content-Encoding`. Bodies over 1 MB and event streams pass piece by piece: only their status, address and headers can change. The time that something waited is shown apart from the time of the server, and is `blocked` in HAR files.

## Slow networks

How does a program behave on a train? Choose a network at the top of the **Rules** view, or start with one:

```sh
sentreq start -network slow-3g
sentreq start -network 3g -network-hosts api.example.com,*.cdn.example.com
sentreq record -network delay=300,down=1000,up=500 -- npm test
```

| Network | Delay | Down | Up | The numbers are those of |
| --- | --- | --- | --- | --- |
| `offline` | - | - | - | |
| `slow-3g` | 2000 ms | 400 kbit/s | 400 kbit/s | [Chrome DevTools](https://github.com/ChromeDevTools/devtools-frontend/blob/main/front_end/core/sdk/NetworkManager.ts), which calls it 3G today |
| `3g` | 1125 ms | 1440 kbit/s | 691 kbit/s | [WebPageTest](https://github.com/catchpoint/WebPageTest/blob/master/www/settings/connectivity.ini.sample) (300 ms, 1600 and 768 kbit/s), changed as DevTools does it |
| `slow-4g` | 562 ms | 1440 kbit/s | 675 kbit/s | Chrome DevTools |
| your own | `delay=` in ms | `down=` in kbit/s | `up=` in kbit/s | what you leave out has no limit |

- **It works as in DevTools.** Each request waits for the delay once, and then the bodies pass at the given speed. So 1 MB takes about 7 seconds with `3g`. The delay is longer than that of a real network, because it stands for all the round trips that opening a connection takes.
- **All requests share the speed**, as they would share one line: two downloads at a time take twice as long. That counts for HTTP/1.1, HTTP/2, event streams, uploads, answers of rules, WebSocket messages and connections that pass through without decryption. Upload and download do not share.
- **You can change it at any time**, also while something is under way. A transfer that is not finished goes on at the new speed. If the network goes offline, it breaks off, and so do requests that still wait for the delay or for their answer. New ones get no answer.
- **Every view says so** while it is on, with a button to turn it off. A session that was slowed has a note in the details, the word `slowed` in the changes feed and for agents, and `_slowed` in HAR files, with about how much time it added. So nobody has to look for the reason at the server.

It is off by default, and costs nothing then. Agents cannot turn it on. With `-allow-changes`, they can make a rule with a delay.

It has [limits](#known-limits).

## WebSocket

A WebSocket connection (`ws://` or `wss://`) appears as soon as it is open, with the status 101 and the type `websocket`. The **Messages** tab shows what went over it, and new messages while it stays open. The filter `type:websocket` finds these connections.

sentreq keeps the newest 1,000 messages of each connection, up to 1 MiB together, and the first 64 KiB of each message. The counts and sizes include all messages. The table shows a connection as `open` until you select it or refresh (`R`).

The client and the server agree on everything between themselves, such as cookies, the subprotocol, or a refusal like 401. There is one exception: sentreq takes the offer to compress messages (`Sec-WebSocket-Extensions`) out of the request, so that it can read them. The captured request still shows it.

## HAR and SAZ files

HAR is the format of browsers and most tools, and SAZ is the one of Fiddler. Use **Export** to download the sessions that match the current web filter, in one of the two. Use **Import** to open a HAR from Chrome DevTools or Firefox, a SAZ from Fiddler, or a file from another sentreq instance. Imported sessions get new IDs and appear as `imported` in the table and the changes feed.

The CLI uses the running proxy. Pass `-api` if it listens on a different port.

```sh
sentreq har export -o login.har method:POST host:example.com
sentreq har import login.har
sentreq saz export -o login.saz method:POST host:example.com
sentreq saz import login.saz
```

Without `-o`, the CLI writes the HAR to stdout and reports the masking mode on stderr. HAR exports use the same masking rules as MCP for text. Binary payloads are included. Use `har export -unmask` or `GET /api/har?unmask=1` when you need original values. The loopback API accepts a HAR up to 512 MiB in `POST /api/har`, from programs such as curl and from its own page, but not from other pages in a browser. WebSocket messages are stored as Chrome does it, in `_webSocketMessages`, and an import brings them back. The name of the program that sent a request is in `_process`. Imports skip malformed entries and unsupported schemes such as `data:`, and report both counts plus the first skip reason. A damaged JSON stream stops the import and leaves any earlier entries in the session list.

All of that goes for SAZ files too, with `/api/saz` in the API. A SAZ also keeps the comments that somebody wrote in Fiddler, which the details show, and the PID of the program. Some things are different:

- Bodies are stored as they were sent, so they can be compressed. Only a text in which something was masked is stored without compression, and its headers fit that.
- What Fiddler has no place for, such as the rules that took part, is in a session flag named `x-sentreq`. Fiddler ignores it, and an import here brings it back.
- An import unpacks at most 128 MiB for one part of a request, and never writes a file under a name from the archive. It stops after 4 GiB in all, where the compressed data counts as well. One request with the largest parts can need 400 MB of memory for a moment.
- An archive with a password opens in the terminal: put the password into the variable `SENTREQ_SAZ_PASSWORD`, and run `sentreq saz import`. The archive has to be encrypted with AES, as in WinZip. The web UI cannot open such archives, and sentreq cannot save them.

## Capture storage

The running proxy keeps up to 1 GiB of retained session data in memory by default. Request and response bodies over 1 MiB stream to a private temporary folder named `sentreq-<pid>`. The disk limit defaults to 4 GiB. The oldest sessions and their files are dropped as space is needed. A body that cannot fit on disk still reaches the client, and its capture may be incomplete. `-max-memory` and `-max-disk` accept bytes or binary units such as `64MB`.

The process removes its body directory on exit. Startup removes a leftover directory for the current PID and checks for directories left by dead processes. `-max-memory` counts retained session metadata and in-memory bodies. The process also uses memory for active streams, temporary allocations from reads such as HAR export, and the Go runtime. By default the Go collector uses a soft target of 125% of `-max-memory` plus 32 MiB. Set `GOMEMLIMIT` to supply your own target. Export a HAR to keep traffic after the proxy stops.

## TLS passthrough

Use `-passthrough` with `start`, `mcp`, `phone` or `record` to tunnel selected HTTPS hosts:

```sh
sentreq start -passthrough login.example.com,*.payments.example.com
```

You can also put one pattern per line in `passthrough.txt`, next to the CA certificate. `#` starts a comment. `*.payments.example.com` matches subdomains at any depth. Add `payments.example.com` separately to match that exact host.

When a client rejects the proxy certificate and the host has yet to complete a decrypted handshake in this run, new connections to that host pass through for five minutes. A later rejection after a successful handshake leaves decryption enabled and records a failed CONNECT with a hint about the CA. Pass `-no-auto-passthrough` to any of these commands to disable this fallback. The configured passthrough list still applies. Each completed tunnel appears as `tunnel` with its host and port, bytes sent and received, duration, and reason (`listed` or `auto`). A tunnel carries encrypted bytes, so it has no captured HTTP headers or bodies.

## Upstream proxy

In some networks, the internet can only be reached through a proxy. Tell sentreq to use it with `start`, `mcp`, `phone` or `record`:

```sh
sentreq start -upstream http://user:password@proxy.example.com:8080
```

Or put the address into the variable `SENTREQ_UPSTREAM`. That is better for a password, because other users of the computer may see the command line. Write special characters in it as in a URL, such as `%40` for `@`.

- All traffic takes this way: HTTP, decrypted HTTPS, WebSocket connections and tunnels.
- `localhost`, names that end in `.localhost`, and loopback addresses such as `127.0.0.1` are reached directly. Other names and addresses of this computer are not known to be local, so list them in `-upstream-bypass`. Add any other host there too: `-upstream-bypass intranet.example.com,*.corp.example.com`, in the same form as for `-passthrough`.
- The proxy can be an `http://` or `https://` one, without a login or with a user and password (Basic).
- The password is never shown or stored. If the proxy refuses the login, the failed request says so.
- `HTTP_PROXY` and `HTTPS_PROXY` are ignored here, because they often point to sentreq itself.

## Connect a coding agent

sentreq is an [MCP](https://modelcontextprotocol.io) server, in two forms:

- **stdio:** the agent starts `sentreq mcp` itself. If no sentreq is running yet, this also starts the proxy, which then ends together with the agent. If one is running, it connects to that one, so several agents and you see the same traffic.
- **HTTP:** the agent connects to `http://127.0.0.1:8889/mcp`, while you keep `sentreq start` running.

### With one command

```sh
sentreq mcp install
```

This adds the stdio form to Claude Code (for all of your projects), Codex, Cursor and VS Code with GitHub Copilot, as far as they are on this machine. Restart the ones that are running.

- To choose, name them: `sentreq mcp install claude vscode`. The others are `codex` and `cursor`.
- `-dry-run` shows what would change, and changes nothing: `sentreq mcp install -dry-run`.
- An entry that is there already stays as it is, even if its flags differ.
- `sentreq mcp uninstall` removes the entries again.

For Claude Code and Codex, it runs their own `mcp add` command, and also lets Codex wait long enough for `wait_for_request`. For Cursor, it edits `~/.cursor/mcp.json`, and for VS Code `~/.copilot/mcp-config.json`, which Copilot CLI reads too. The entries have the full path of the program, so run `uninstall` and `install` again if you move it.

### By hand

The commands below expect `sentreq` in your `PATH` (`go install` puts it into Go's `bin` folder). Otherwise, write the full path of the program.

**Claude Code**, with one of these:

```sh
claude mcp add sentreq -- sentreq mcp
claude mcp add --transport http sentreq http://127.0.0.1:8889/mcp
```

**Codex**, in `~/.codex/config.toml`:

```toml
[mcp_servers.sentreq]
command = "sentreq"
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
    "sentreq": {
      "command": "sentreq",
      "args": ["mcp"]
    }
  }
}
```

For HTTP, the entry is usually `{"type": "http", "url": "http://127.0.0.1:8889/mcp"}`. The names differ a little between clients.

### Send traffic through the proxy

The agent sees nothing until the program it works on uses the proxy. In the terminal where the program runs, use [`sentreq env`](#terminals-sentreq-env). For a browser, see [above](#browsers-sentreq-trust-and--system-proxy).

### Tools

| Tool | What it returns |
| --- | --- |
| `list_requests` | captured requests, newest first, one line each; a model call has its tokens at the end |
| `get_request` | one request and its response: headers, and the start or an outline of each body, or the last messages of a WebSocket. For a [model call](#model-calls), the tokens, the cost, the last message and the reply instead. With `compare_with` and the ID of another request, only what differs between the two |
| `get_body` | any part of a body, of the list of WebSocket messages, or of the conversation of a model call, as text |
| `search` | requests that contain a text, also in WebSocket messages, with a snippet |
| `changes_since` | what is new since the last call |
| `wait_for_request` | the next request that matches, as soon as it has finished |
| `check_request` | what in a request and its response breaks the [OpenAPI description](#api-descriptions) of the API |
| `export_curl` | a `curl` command that repeats a request, or a program in Python, JavaScript or Go |
| `export_har` | the path and entry count of a masked HAR saved locally, or of a SAZ if the path ends in `.saz` |

Most tools take a filter, in the same language as the [web UI](#web-ui).

### Let agents change traffic

By default, an agent can only look. Start sentreq with `-allow-changes` to give it more tools:

```sh
sentreq start -allow-changes
```

| Tool | What it does |
| --- | --- |
| `mock_endpoint` | answers an endpoint itself, or repeats the answer of a captured request with changes |
| `create_rule` | makes a [rule](#rules) with one of the other actions |
| `list_rules`, `delete_rule` | lists all rules, and deletes one that an agent made |
| `replay` | sends a captured request again, with changes if needed, and returns the new exchange |

`sentreq mcp` has the same flag. If it joins a sentreq that already runs, the flag of that one counts. There is no button for it, so that nothing can turn it on while sentreq runs. The web UI says when it is on.

Captured traffic is text from strangers, and it can try to give your agent orders. So these tools are built to keep your secrets where they are, even if an agent falls for that:

- A replay has the original passwords and tokens in it, which the agent sees only as `[masked, 42 chars]`. It goes only to the scheme, host and port that the original went to, and does not follow redirects.
- If the URL or the body has masked secrets, a replay keeps the method, the path, and all logins, keys and cookies. Only other parameters and fields can change. Otherwise an agent could publish your password on the same server, or put it into the account of somebody else. To change more, it has to leave these secrets out. An edit of a body can never touch a field with a secret, or add one.
- The login in the headers goes along as it is or not at all. An agent can use it for another path, with a body of its own.
- Nothing that an agent causes gets to sentreq itself, where a request has your rights. Its rules do not count for the web UI, the API and the MCP server. If you run sentreq twice, each one refuses what agents of the other one send: such requests to this machine have the header `Sentreq-Agent: 1`, which other servers here see too.
- A header or a body with such a note is refused. The agent leaves the header out to keep its value, or names the texts to replace in the body.
- An agent's rules cannot read files, can send requests only to this machine, and cannot send your program to another server with a redirect.
- They cannot set logins, keys and cookies either, not even in a body, or weaken what protects a website in a browser, such as `Content-Security-Policy` and `Access-Control-Allow-Origin`. Only an agent's own mocks can allow a page on this machine to read them, such as `http://localhost:3000`.
- Its rules cannot pause anything. It sees that a request waits at a breakpoint, masked as always, but cannot edit it or let it go on. At most 10 requests of agents wait at the same time.
- An agent cannot change or delete your rules. The Rules view marks the ones that agents made.
- All agents together can have 100 rules, with up to 1 MB of text each. They can delay one request by 60 seconds in all.

This is what the switch does **not** protect you from:

- A replay is a real request, with your login. It can order, pay or delete, just like the original, and with another path or body it can do everything else that your login allows. Use test accounts.
- Some servers do everything at one path, such as `/graphql`, or take the action from a parameter such as `action=publish`. An agent can change such a parameter, or another field of the body, while a masked secret goes along. It also sees and can send again every secret that masking does not recognize.
- An agent decides what your program gets to see. A mock can contain a wrong price or a link, and your program may follow it.
- An agent can use every web server on this machine, except sentreq, by sending requests to it.
- An agent can also lead the name of a website, such as `evil.example`, to a server on this machine. If you then open that website in a browser that uses the proxy, its pages can read what that server answers, because the browser takes both for the same site. So do not leave rules of an agent on while you browse.
- An agent that can run commands, and every other program of yours, has all of your rights. It can start sentreq in another way, call the local API, and read captured traffic without masking.

### Secrets

The MCP tools mask secrets, like `Authorization: Bearer [masked, 42 chars]`: the headers that carry credentials, cookies, fields with names like `password` or `token`, the parameters `code` and `key` of URLs and forms, and text that looks like a well-known kind of key. To show a value anyway, start sentreq with `-unmask` and the name of its header, cookie or field. The flag can be repeated:

```sh
sentreq start -unmask X-Api-Key -unmask code
```

The secrets of a request are masked in all of its exchange: when the server repeats your key in an error text, a header or a WebSocket message, that is masked too, also decoded, for example from base64 or `%2F`. If a text was cut off inside of a secret, its start is masked from 6 characters on.

When an agent compares two requests, the secrets of both are masked in both. An exception is a secret with a space, `&` or `"` inside that the other request repeats: its end can show there, as it does when that request is read alone. The agent still learns whether two masked values are the same, as that is often the reason why one request failed. That counts for whole values, and not for a single letter of a usual key. But a secret that is made of several parts, such as a cookie with `;`, the lines of a private key or a value of more than 256 characters, can be checked part by part. So an agent that can send requests of its own can check a guess of a whole secret. That is hopeless for a key, but not for a PIN with 4 digits.

Masking goes by names and known patterns, so it cannot find every secret. It shows:

- a secret that nothing gives away, such as one in a URL path or in the middle of a sentence, if the same request does not also have it in a place like the ones above
- a secret of another exchange, such as the token from a login answer, when a later answer repeats it as plain text
- a secret that only the response has, at a second place there without a telling name
- secrets under 6 characters, and ones that the server has changed in another way, for example into a hash
- what a body has only after its first 1 MB, when the server repeats it
- a secret that comes in pieces, such as `{"password":"hun` and `ter2"}` in two events of a stream. This is common in the arguments of tools that a model calls. The conversation of a [model call](#model-calls) puts the pieces together and masks them, but the body itself and the HAR file show them
- what your program sends as a WebSocket message, such as a login, when the server repeats it. Only the request that opens the connection counts
- some other ways to write a secret, for requests with more than about 2 MB of them

Short plain words from cookies and from the parameters `code` and `key`, such as `dark`, are masked where they stand, but not everywhere else. Use test accounts where you can.

## Known limits

- **curl on Windows** needs `--ssl-no-revoke`, because it asks for a revocation list, and a local CA has none. It also ignores the certificates from `sentreq env`. Pass them with `--cacert`, or use `sentreq trust`.
- **Git for Windows** ignores the certificates from `sentreq env` too, unless you allow it: `git -c http.schannelUseSSLCAInfo=true clone ...`.
- **The order of headers is not kept.** Go, the language of sentreq, stores them in a map, which has no order. So they are shown sorted by name.
- **The certificate bundle on Windows can miss a root certificate.** Windows downloads some of them only when it first needs them. This can affect a program in a terminal with `sentreq env` when it goes around the proxy.
- **A proxy script (PAC) on macOS** stays active with `-system-proxy`, and can send some hosts around sentreq.
- **An upstream TLS verification failure** is reported in the proxy log. The client still has to trust the origin server when sentreq passes the connection through.
- **WebSocket messages** are never compressed on their way through sentreq, so a bug in the compression itself does not show. WebSocket over HTTP/2 is not supported; clients use HTTP/1.1 instead.
- **Breakpoints** need the server for `https://`: sentreq connects to it before the program sends its request, so **Answer yourself** does not work for a host that is down or does not exist. A mock does. An agent that uses `wait_for_request` gets an exchange when it stops, if it matches then; a filter for the status misses the end of one that has waited. One HTTP/2 connection can have 100 requests at a time, so if 100 of the same connection wait, its next request waits too. If a request names another host than the tunnel it comes through leads to, and that server hangs up during the wait, the program gets a 502. While a program is still sending a body over 1 MB, sentreq cannot notice that it has left, and waits until the time limit.
- **Rules** do not apply to WebSocket connections and to connections that pass through without decryption. They cannot replace text in bodies that sentreq passes on piece by piece (event streams, and those over 1 MB), and the details of the request say so.
- **Hosts with a rule that answers or redirects** get HTTP/1.1 between your program and sentreq, because sentreq accepts the connection before it knows the server. Programs that can only use HTTP/2, such as gRPC clients, cannot connect to these hosts.
- **Secrets in a replay** are masked like those of [other exchanges](#secrets). In addition, the secrets of the original request and of its response are masked. New ones in a format without names, such as CSV, are not found. If a body has more than the 1 MB that is searched, the answer to the replay says so.
- **The program of a request** can be missing, for one that ends right after its request, more so on macOS, and on Linux for programs of other users. A program that sends its requests through another local proxy shows as that proxy. Looking it up takes a fraction of a millisecond for each new connection, so thousands of short connections in a row take about twice as long as without it. Connections that stay open are not affected.
- **Model calls** are not decoded for Amazon Bedrock, Google Vertex AI, the own API of Ollama (`/api/chat`), calls over WebSocket, batches, and bodies over 32 MB. A request of 30 MB with nothing but tiny parts can need several GB of memory for a moment when you open it. The cost leaves out fees for tools that run on the server, discounts and taxes. Who pays for a subscription still sees the list price. The time to the first token is not known for compressed streams and for HAR files. A stream without token counts has no cost; OpenAI sends them only if the program sets `stream_options.include_usage`.
- **Slow networks** are simulated for whole requests, not for packets: only bodies count, not headers and TLS, and nothing gets lost on the way. An upload up to 1 MB, and a response up to 1 MB that a rule has to see as a whole, arrive all at once, after the time that they take. An idle connection breaks off with the first byte after the network has gone offline, not at once. A connection that passes through, or a WebSocket, waits for the delay only when it opens. A small response appears in the list a moment after the program has it, as a large one always does.
- **Comparing two requests** covers the first 4 MB of a text, and lists up to 200 differences or lines for each body (an agent gets 40 and 60). The items of a JSON list are matched by their position after what is the same at both ends, so a list in another order differs in each item. Two texts with more than 400 changed lines stand one after the other, without a match of their lines. All fields of a form or a URL after the first 10,000 count as one. For an agent, a value with several parts under a secret name, such as a list of passwords, counts as one too. The messages of WebSockets are only counted. Whatever was left out is said below the body.
- **An upstream proxy** cannot come from a proxy script (PAC file), use SOCKS, or need a login with NTLM or Kerberos.
- **`sentreq phone` is experimental.** It is untested on real Android devices. iOS is not supported.
- The proxy and the API accept connections from this machine only.
