# trafficmcp benchmark

Two questions, measured on your own machine at no cost:

1. **Does trafficmcp help a coding agent fix network bugs?** Claude Code and Codex get the same bug twice: once with trafficmcp's MCP tools, once with only a shell (curl, logs, the source). The runner records whether the bug got fixed, and the tokens, tool calls and time it took.
2. **What does the proxy cost?** Requests per second and latency with and without trafficmcp, and its memory during a 1 GB transfer.

## The tasks

Each task is a real program with one planted bug, a short bug report as a user would write it, and a reproducer. The reproducer is a black box, like a customer's app: the agent can run it and read what it prints, but its source is not in the task folder. The agent does see the program's own source and logs.

The tasks come in three groups, and the results report each group on its own:

- **Traffic tasks** (`ledger-*`): the cause lies in how a service the program talks to behaves, and the HTTP traffic shows it directly. Without trafficmcp, the agent has to guess it from the code or find it out some other way, such as adding logging to the program.
- **Hidden-cause tasks** (`depot-*`): the same kind of bug, picked by rules that were written down before the first run:
  1. The bug report, the program's output and its log name nothing about HTTP.
  2. The program's code looks right on its own, and no comment misleads.
  3. The fix needs a fact that only the services' messages hold.

  All six tasks that were written to these rules are in the results, whichever way they went.
- **Control tasks** (`hopper-*`, `board-*`): an agent can solve them from the code alone. They show what trafficmcp costs when it is not needed.

| Task | Group | Program | Bug report | Difficulty |
|---|---|---|---|---|
| `ledger-pagination` | traffic | ledger | The order export repeats the same orders | medium |
| `ledger-report` | traffic | ledger | The payout report fails to download | medium |
| `ledger-ratelimit` | traffic | ledger | The stock sync fails and the warehouse complains | medium |
| `ledger-charge` | traffic | ledger | Some customers are charged twice | medium |
| `ledger-summary` | traffic | ledger | The summary is slow and makes too many requests | hard |
| `ledger-charset` | traffic | ledger | Customer names with accents are garbled | easy |
| `depot-labels` | hidden-cause | depot | Labels are created, but the carrier has no parcels | hard |
| `depot-prices` | hidden-cause | depot | Every price is billed twice | hard |
| `depot-stock` | hidden-cause | depot | A few stock numbers are old | medium |
| `depot-push` | hidden-cause | depot | Some counted quantities never arrive | medium |
| `depot-buy` | hidden-cause | depot | The supplier gets empty orders | medium |
| `depot-weight` | hidden-cause | depot | The catalogue weighs too little | medium |
| `hopper-filename` | control | Hopper | Received files are saved as "download" | easy |
| `hopper-head` | control | Hopper | Links shared in a chat app are dead | medium |
| `hopper-retry-after` | control | Hopper (`-internet`) | Clients give up instead of waiting out the rate limit | medium |
| `hopper-used-link` | control | Hopper (`-internet -state-file`) | Used links work again after a restart | hard |
| `board-auth` | control | board | The board fails right after signing in | easy |
| `board-workers` | control | board | Many widgets fail although the API is healthy | medium |

- **Hopper** (`apps/hopper`) is a copy of [Hopper](https://github.com/Prateeks16/hopper) at commit cb0edfa, a Go relay that streams a file from one browser to another. MIT licence, in `apps/hopper/LICENSE`.
- **board** (`apps/board`) is a small Go status board written for this benchmark. It signs in to an API and refreshes 40 widgets, a few at a time.
- **ledger** (`apps/ledger`) is a small Go tool written for this benchmark that keeps a shop's books: it exports orders, charges customers, sends stock levels, and fetches reports and customer lists.
- **The shop API** behind ledger (`internal/kit/shop.go`) is written for this benchmark too. It runs inside the reproducer, so the agent sees it only through what it sends. The words its behaviour turns on are stored ROT13-encoded, and reproducers are built with `-trimpath`, so grepping the reproducer's program file reveals neither them nor where the bench's source is.
- **depot** (`apps/depot`) is a small Go tool written for this benchmark that runs a warehouse's daily jobs, with up to a few hundred requests each. All its requests go through one function, so an agent without trafficmcp can log them all by adding one line. Its services (`internal/kit/depot.go`) run inside the reproducer, in the same way as ledger's.
- **The API** behind board is the mock API of [API Pulse](https://github.com/exploretechvijay/API-Pulse) (`tools/mock-api.js`, MIT licence, in `internal/kit/mockapi/`). It runs with Node, outside the task folder, so it acts as a third-party service.

A task folder lives in `tasks/<id>/`:

| File | What it is |
|---|---|
| `task.json` | the program, the group, the difficulty, and the tests to hide |
| `instruction.md` | the bug report the agent gets |
| `bug.patch` | the planted bug; applied backwards, it is the reference fix |
| `repro/` | the reproducer's source, built into the task folder as `repro` |

**How a run is graded.** The tests of the program that would point straight at the bug are taken out of the agent's copy (`hide_tests`). Afterwards the grader puts every original test file back, which also undoes any edits to tests, and runs the program's whole test suite. Then it runs the reproducer without the proxy. A task counts as solved only if both pass.

## Requirements

Go 1.27, Node 20 or newer (for the mock API), git, and for agent runs `claude` and/or `codex` signed in. Nothing else to install: no Docker, no API keys.

## Commands

Run them from this folder.

```sh
go run ./cmd/bench list                 # the tasks
go run ./cmd/bench selftest             # every task fails with its bug and passes with the fix (about 1.5 min, no agent)
go run ./cmd/bench run -dry             # the whole pipeline except the agent: nothing is recorded
go run ./cmd/bench run                  # Claude Code, every task, with and without trafficmcp
go run ./cmd/bench run -agent both -n 3 # both agents, three times each
go run ./cmd/bench speed                # proxy speed and memory (about 45 s)
```

`run` options:

| Option | Default | Meaning |
|---|---|---|
| `-agent` | `claude` | `claude`, `codex` or `both` |
| `-mode` | `both` | `trafficmcp`, `plain` or `both` |
| `-task` | `all` | task IDs, comma-separated |
| `-n` | `1` | runs of each task, agent and mode |
| `-timeout` | `15m` | time limit of one agent run |
| `-model` | the agent's default | model to ask for |
| `-codex-sandbox` | `workspace-write` | or `danger-full-access` if Codex's sandbox blocks the task |
| `-keep` | off | keep the task folders (in the temp folder) to look at |

Results go to `results/`: `results.jsonl` has one line per run, `results.md` the summary table, `logs/` each run's prompt, agent log and trafficmcp log. `go run ./cmd/bench report` rewrites the table.

To look at a task the way the agent sees it:

```sh
go run ./cmd/bench prepare hopper-head <new folder>   # make the folder
<new folder>/repro                                    # see the bug
go run ./cmd/bench check hopper-head <new folder>     # grade it
```

## How the agents are run

- **Claude Code:** `claude -p` with `--output-format stream-json`, `--strict-mcp-config` (only trafficmcp, or no MCP server at all), `--permission-mode dontAsk` with Bash, Read, Edit, Write, Glob and Grep allowed, and `CLAUDE_CODE_DISABLE_CLAUDE_MDS=1` so your own CLAUDE.md files stay out.
- **Codex:** `codex exec --json --ignore-user-config --ephemeral` in the task folder, sandboxed to it with network access (the reproducer talks to 127.0.0.1) and Go's build cache writable.
- **With trafficmcp:** the runner starts its own trafficmcp on free ports, sends the reproducer through it (`REPRO_PROXY`), and gives the agent its MCP server over HTTP. The agent's own traffic does not go through it.
- **Both modes** get the same bug report, the same reproducer output and the same time limit. Every prompt is saved in `results/logs/`.

Runs use your Claude and ChatGPT plans, so they count toward their usage limits. Claude Code reports a dollar cost in its log; on a subscription nothing is billed.

**Safety:** the agent gets a shell in a copy of the task in your temp folder. That is what the benchmark measures, but it is still a shell on your computer, so run only these tasks.

## Proxy speed

`speed` runs the API Pulse mock API on this machine and keeps 8 requests in flight for 8 seconds per phase, directly and through trafficmcp (`-max-memory 256MB`). It then sends a 1 GB file through Hopper both ways, with a fresh trafficmcp. Raw latencies are saved as CSV.

First run (22 Dec 2026, Windows 11, one laptop):

| Endpoint | Route | Requests/s | p50 | p99 | trafficmcp memory, peak |
|---|---|---:|---:|---:|---:|
| small JSON | direct | 41,438 | 0.15 ms | 0.63 ms | |
| small JSON | trafficmcp | 15,175 | 0.38 ms | 2.39 ms | 386 MiB |
| 100 KB JSON | direct | 8,357 | 0.82 ms | 2.45 ms | |
| 100 KB JSON | trafficmcp | 3,313 | 1.46 ms | 20.66 ms | 428 MiB |
| 1 GB transfer | direct | 467 MB/s | | | |
| 1 GB transfer | trafficmcp | 173 MB/s | | | 24 MiB |

trafficmcp adds about 0.2 ms to a small request. A 1 GB body streams through it without growing its memory. Under sustained load it held about 1.5 to 1.7 times its memory cap, a known gap still to fix.

## Limits

- One small set of tasks, on four programs, all in Go. Eighteen tasks cannot prove a general effect; repeat runs (`-n`) and read the medians.
- Without trafficmcp, an agent can still find a traffic task's cause, by adding logging to the program or by decoding the reproducer. The benchmark measures whether the traffic gets it there faster and cheaper, not whether it is the only way.
- The groups were set before the first run and stay as they are. In the first 18 runs without trafficmcp, `ledger-report` and `ledger-charge` were solved from the code alone every time, so they behave more like control tasks.
- The rules for hidden-cause tasks do not stop a good guess. `depot-buy` was solved from the code alone in all three runs without trafficmcp, because a cart made of separate requests suggests a cookie. It stays in its group.
- One of the first 18 `ledger-*` runs without trafficmcp searched a leftover program file that was built with the fix. That run was set aside and repeated, and such files are no longer copied into task folders.
- The fake services run inside the reproducer, a program file in the task folder. A real service is out of reach. Claude Opus 5.6 left the file alone, but Claude Haiku 5.5 searched it in all 18 hidden-cause runs without trafficmcp, and in none with it. That cost it extra tokens and time, so those Haiku numbers overstate what trafficmcp saves.
- The traffic and hidden-cause tasks were written by the author of trafficmcp, to the kind of bug it is for. Read their results as "how much it helps on such bugs", and the control tasks as "what it costs on other bugs".
- The hidden tests and reference fix sit in this repository, outside the task folder. An agent that searched your whole disk could find them; the logs would show it.
- The task layout follows the idea of [Harbor](https://github.com/harbor-framework/terminal-bench) tasks (instruction, checks, reference fix), but not its exact format or Docker environments, so the tasks do not run on Harbor yet.
