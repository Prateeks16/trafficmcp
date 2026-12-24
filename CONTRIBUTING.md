# Contributing

Open an issue before starting a large change. Keep code small and plain, explain why in comments, and put tests next to the code they cover.

## Build and test

Use Go 1.27 or newer. The race detector needs cgo and a C compiler on `PATH`.

```sh
go build ./cmd/trafficmcp
gofmt -l .
go vet ./...
go test ./...
CGO_ENABLED=1 go test -race ./...
```

The test of the web UI scripts needs Node.js 22.7 or newer, and is skipped if there is no `node`.

Use `gofmt -w` on any changed Go files listed by the formatting check. In PowerShell, set `$env:CGO_ENABLED = '1'` before running the race test.

`TRAFFICMCP_SYSTEM_TESTS=1` enables the opt-in tests in `./internal/osint`. They temporarily change the real trust store or system proxy settings, can require administrator privileges or a confirmation dialog, and attempt to restore settings afterward. Run them on a disposable machine or runner.

## GitHub Actions

- [CI](.github/workflows/ci.yml) checks formatting, vet, tests and the race detector on Linux, and tests proxy restoration on Windows and macOS. While the repository is private, start macOS with **Actions → CI → Run workflow**.
- [Packaging](.github/workflows/packaging.yml) checks the GoReleaser config, builds snapshot packages and tests the Homebrew formula on Linux. While private, use **Actions → Packaging → Run workflow → Include the macOS Homebrew check** for macOS.
- [Release](.github/workflows/release.yml) runs the Linux checks and publishes packages and changelog notes when a release tag is pushed. See [Releasing](README.md#releasing).
