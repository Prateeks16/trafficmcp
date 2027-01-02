# sentreq

See what your program really sent, and let your coding agent see it too.

sentreq is a free HTTP and HTTPS debugging proxy. It runs on your own machine and records the requests that programs send through it. You read them in a web UI. Claude Code, Codex and other agents read them through [MCP](https://modelcontextprotocol.io), with recognized secrets masked. It is one program with nothing else to install, and it needs no account.

![The web UI: an overview of the traffic, a failed order, its differences from one that worked, and a call to a language model](.github/images/demo.gif)

[Website and guide](https://prateeks16.github.io/sentreq/) · [Watch the launch video](https://github.com/Prateeks16/sentreq/releases/download/v0.2.0/sentreq-launch.mp4) (21 seconds, with sound).

## What an agent sees

An order failed with status 422, and the next one worked. The agent asks sentreq to compare the two, and the cause is one line: `quantity` was sent as text.

```
Status: 422 Unprocessable Entity -> 201 Created
Request body: 78B, application/json -> 76B, application/json
  quantity: "2" -> 2
Masked, and the same in both: Request header Authorization
```

This is a part of the real answer. You see the same in the web UI:

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/images/compare-dark.png">
  <img alt="Two requests side by side, with only their differences" src=".github/images/compare-light.png">
</picture>

## Features

**See**

- HTTP, HTTPS and WebSocket traffic, live, with the program that sent each request
- [Calls to language models](GUIDE.md#model-calls) as a conversation, with tokens, time to the first token and estimated cost
- An overview of failures, slow hosts and traffic over time
- Two requests side by side, with only their differences
- What in a request [breaks the OpenAPI description](GUIDE.md#api-descriptions) of the API

**Change**

- [Rules](GUIDE.md#rules) that mock, block, delay, rewrite or redirect requests
- [Breakpoints](GUIDE.md#breakpoints) that hold a request until you have edited it
- Edit a captured request and send it again
- [Slow networks](GUIDE.md#slow-networks), such as 3G

**Work with agents and scripts**

- [MCP tools](GUIDE.md#tools) to list, search, read, compare, check and wait for requests
- [Secrets](GUIDE.md#secrets) masked for agents and in exported files
- Agents can change traffic only if you [allow it](GUIDE.md#let-agents-change-traffic)
- [`sentreq record`](GUIDE.md#one-command-sentreq-record) saves the requests of one command, also [in GitHub Actions](GUIDE.md#in-github-actions)
- Copy a request as curl, Python, JavaScript or Go
- [HAR and SAZ files](GUIDE.md#har-and-saz-files), to share captures with browsers and Fiddler

It runs on Windows, macOS and Linux. Support for Android phones is experimental. It is still new, so read the [known limits](GUIDE.md#known-limits), and please [report](https://github.com/Prateeks16/sentreq/issues) what does not work.

## Install

| System | Command |
| --- | --- |
| macOS, Linux | `brew install prateeks16/tap/sentreq` |
| Windows | `scoop bucket add prateeks16 https://github.com/Prateeks16/scoop-bucket`<br>`scoop install prateeks16/sentreq` |
| Any, with Node.js 18 or newer | `npx sentreq example` to try it, or `npm install -g sentreq` to keep it |
| Any, with Go 1.27 or newer | `go install github.com/Prateeks16/sentreq/cmd/sentreq@latest` |

They need [Homebrew](https://brew.sh), [Scoop](https://scoop.sh), [Node.js](https://nodejs.org) or [Go](https://go.dev/dl/). Homebrew and Go build the program on your machine, which can take a few minutes the first time.

**Or download it:** get the file for your system from [Releases](https://github.com/Prateeks16/sentreq/releases), unpack it, and put `sentreq` into a folder of your `PATH`. For Debian and Fedora there are `.deb` and `.rpm` packages.

<details>
<summary>Your system warns about the download?</summary>

The downloads are not signed by a registered publisher. You can [check where a file comes from](#is-it-safe) first. If you trust it:

- macOS may say it can't verify the developer. After trying to open the binary, choose **Open Anyway** under **System Settings → Privacy & Security**. [Apple Support](https://support.apple.com/en-us/102445)
- Microsoft Defender SmartScreen may show **Windows protected your PC**. Choose **More info → Run anyway** if that option is available. [Microsoft Learn](https://learn.microsoft.com/windows/apps/package-and-deploy/smartscreen-reputation)

</details>

## Try it

This works without a trusted certificate, and does not change your system's settings:

```sh
sentreq example
```

A small program sends two orders to a made-up shop on your machine. One works, and the other fails with nothing but "invalid order". The command tells you how to find the cause in the web UI, or what to ask your agent.

To connect Claude Code, Codex, Cursor and VS Code, as far as you have them, run this once and restart them:

```sh
sentreq mcp install
```

`sentreq mcp uninstall` removes it again. For other agents, see [Connect a coding agent](GUIDE.md#connect-a-coding-agent).

## Use it with your program

Run `sentreq start`, and leave it open. In another terminal, turn the proxy on for that terminal only, and start your program there:

| Shell | Use the proxy |
| --- | --- |
| PowerShell | `sentreq env \| Invoke-Expression` |
| bash, zsh | `eval "$(sentreq env)"` |

Then open `http://127.0.0.1:8889/`, or ask your agent about the requests. Node.js, Python and most other programs need nothing else for HTTPS. curl and Git on Windows need [a bit more](GUIDE.md#known-limits).

If your program does not show up, or for browsers, phones, CI and other shells, see [Get your traffic into the proxy](GUIDE.md#get-your-traffic-into-the-proxy).

## Is it safe?

A proxy that reads HTTPS needs a lot of trust. This is what it does:

- **Nothing is sent to us or anybody else.** No account, no telemetry, no search for updates. Your requests go where your program sends them. An agent that you connect does pass on what it reads to the model that it uses.
- **Only programs that use the proxy are recorded,** and the proxy, the web UI and the API accept connections from your machine only.
- **Your system does not have to trust the certificate.** `sentreq env` tells only the programs in that terminal about it. Only `sentreq trust` adds it to your system, for browsers for example, and `sentreq untrust` takes it away. In the same way, only `-system-proxy` changes the proxy settings of your system, until sentreq ends.
- **The key of the certificate is made on your machine** and stays there. Never share `sentreq-ca.key`: whoever has it can read the traffic of a computer that trusts the certificate.
- **Captures are gone when sentreq ends.** Until then they are in memory and in a private temporary folder. After a crash, the next start removes that folder. Files that you export stay.
- **Agents get recognized secrets masked,** but masking [cannot find every secret](GUIDE.md#secrets). The web UI and `sentreq changes` show the original values. Use test accounts where you can.
- **The MCP tools cannot change traffic,** unless you start sentreq with `-allow-changes`.
- **An agent that can run commands has your rights.** It can go around the MCP tools, and then see original values and change traffic through the local API. The masking keeps secrets out of its normal work, but it is no lock.

**To check a download:** from version 0.1.2 on, GitHub confirms that a file was built from the code in this repository. With the [GitHub CLI](https://cli.github.com), after `gh auth login`:

```sh
gh attestation verify <the file> --repo Prateeks16/sentreq
```

With `--format json`, it also names the commit. It does not say that the code has no mistakes. For that, read it, or [report a problem in private](SECURITY.md).

**To remove everything:** run `sentreq untrust` and `sentreq mcp uninstall`, then delete the program and its [settings folder](SECURITY.md#ca-key-and-captures). If you added the certificate to Firefox, a phone or a Linux system yourself, remove it there too.

## Guide

[GUIDE.md](GUIDE.md) explains every part: the [web UI](GUIDE.md#web-ui), [model calls](GUIDE.md#model-calls), [rules](GUIDE.md#rules), [HAR files](GUIDE.md#har-and-saz-files), the [tools for agents](GUIDE.md#tools) and the [known limits](GUIDE.md#known-limits).

## Benchmark

[bench/](bench/README.md) measures whether sentreq helps Claude Code and Codex fix network bugs (tasks with planted bugs, each run with and without sentreq), and what the proxy costs in speed and memory. It runs locally with your own agent plans.

## Development

See [Contributing](CONTRIBUTING.md) for build, test and CI commands.

The web UI is plain HTML, CSS and JavaScript in `web/ui`, with no build step. The files become part of the program, so restart it after a change. To try the UI with a lot of traffic, let sentreq make some up:

```sh
go run ./cmd/sentreq start -demo 10000
```

It starts with that many requests, and adds another one every 200 ms. The flag is not in the help text, as it is of no use otherwise.

## License

MIT. The web UI includes the [Geist](https://github.com/vercel/geist-font) fonts, under the [SIL Open Font License](web/ui/fonts/OFL.txt). Release archives, Linux packages and the Homebrew formula include [third-party notices](THIRD_PARTY_NOTICES.txt).
