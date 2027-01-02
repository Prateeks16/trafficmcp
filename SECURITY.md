# Security policy

## Supported versions

Security fixes apply to the latest release only.

## Report a vulnerability

Use [GitHub private vulnerability reporting](https://github.com/Prateeks16/sentreq/security/advisories/new). Include the affected version, platform, steps to reproduce and impact. Keep vulnerability details out of public issues and remove credentials and private traffic from examples.

Reports about the proxy, CA and trust handling, local API and web UI, MCP, HAR handling and packaged builds are in scope.

## CA key and captures

Keep `sentreq-ca.key` private. Anyone with the key can impersonate sites and read or change HTTPS traffic they intercept from a client that trusts this CA. The default path is:

| System | CA private key |
| --- | --- |
| Windows | `%APPDATA%\sentreq\sentreq-ca.key` |
| macOS | `~/Library/Application Support/sentreq/sentreq-ca.key` |
| Linux | `$XDG_CONFIG_HOME/sentreq/sentreq-ca.key` or `~/.config/sentreq/sentreq-ca.key` when unset |

Run `sentreq untrust` when you finish. Remove the CA from any separate trust stores where you installed it, such as Firefox or Android. See [browser setup](GUIDE.md#browsers-sentreq-trust-and--system-proxy) and [Android setup](GUIDE.md#phones-android).

The API and web UI listen on loopback only and check `Host` and any supplied `Origin` for a loopback address or `localhost`. Captures can contain passwords, cookies and tokens. MCP tools and HAR exports mask recognized secrets by default. The UI and request-detail API show original values.
