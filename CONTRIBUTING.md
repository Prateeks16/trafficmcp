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
- [Release](.github/workflows/release.yml) runs the Linux checks and publishes packages and changelog notes when a release tag is pushed. See [Releasing](#releasing).

## Releasing

Check a packaging snapshot in **Actions → Packaging**, or run `goreleaser check` and `goreleaser release --snapshot --clean` locally. Replace `Unreleased` in the changelog's version heading with the release date, and set the version in `server.json`. Tag the reviewed commit on `main` with a version such as `v0.1.0` and push the tag. The **Release** workflow runs the Linux checks, verifies the tag and changelog, and publishes the packages with the matching changelog notes.

Keep [private vulnerability reporting](https://docs.github.com/en/code-security/how-tos/report-and-fix-vulnerabilities/configure-vulnerability-reporting/configure-for-a-repository) enabled in the GitHub settings.

After the release is public, render the formula into `Formula/trafficmcp.rb` in a checkout of `Prateeks16/homebrew-tap`. Use the release tag and the full commit ID it points to.

```sh
tag=v0.1.2
sh packaging/homebrew/render-formula.sh "$tag" "$(git rev-parse "${tag}^{commit}")" ../homebrew-tap/Formula/trafficmcp.rb
```

Review the formula, then commit and push it in the tap repository.

For Scoop, download the `windows-manifests` artifact of the release run, copy `scoop/trafficmcp.json` into `bucket/` of `Prateeks16/scoop-bucket`, and push it. Each push to the tap and the bucket installs trafficmcp on GitHub's machines, with the commands from the README.

For npm, download the `npm-packages` artifact of the release run. It has one package for each system and the launcher, which goes last:

```sh
for file in prateeks16-trafficmcp-*.tgz trafficmcp-[0-9]*.tgz; do npm publish "$file" --access public; done
```

The `windows-manifests` artifact also has the Winget manifests. They can go to `microsoft/winget-pkgs` once the downloads are public.
