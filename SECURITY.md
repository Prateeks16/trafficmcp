# Security policy

## Supported versions

Security fixes apply to the latest release only.

## Report a vulnerability

Use [GitHub private vulnerability reporting](https://github.com/Prateeks16/trafficmcp/security/advisories/new). Include the affected version, platform, steps to reproduce and impact. Keep vulnerability details out of public issues and remove credentials and private traffic from examples.

Reports about the proxy, CA and trust handling, local API and web UI, MCP, HAR handling and packaged builds are in scope.

## CA key and captures

Keep `trafficmcp-ca.key` private. Anyone with the key can impersonate sites and read or change HTTPS traffic they intercept from a client that trusts this CA. The default path is:

| System | CA private key |
| --- | --- |
| Windows | `%APPDATA%\trafficmcp\trafficmcp-ca.key` |
| macOS | `~/Library/Application Support/trafficmcp/trafficmcp-ca.key` |
| Linux | `$XDG_CONFIG_HOME/trafficmcp/trafficmcp-ca.key` or `~/.config/trafficmcp/trafficmcp-ca.key` when unset |

Run `trafficmcp untrust` when you finish. Remove the CA from any separate trust stores where you installed it, such as Firefox or Android. See [browser setup](README.md#browsers-trafficmcp-trust-and--system-proxy) and [Android setup](README.md#phones-android).

The API and web UI listen on loopback only and check `Host` and any supplied `Origin` for a loopback address or `localhost`. Captures can contain passwords, cookies and tokens. MCP tools and HAR exports mask recognized secrets by default. The UI and request-detail API show original values.
