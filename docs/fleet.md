# Fleet deployment

This fork runs Kylian's Fleet AI proxy. The machine-level architecture, routing,
account synchronization and installation live in the Fleet repository; see its
[`docs/proxy.md`](https://github.com/G33KM44N38/fleet/blob/main/docs/proxy.md)
(French). This page lists what Fleet expects from this engine, so that changes
here can be checked against the deployment.

## Where the binary runs

| Role | Machine | Listen | Config | Credentials |
| --- | --- | --- | --- | --- |
| Primary | HP | Tailscale IP `:8317` | `~/.config/cli-proxy-api/config.json` | real OAuth logins; the only machine that refreshes them |
| Fallback 1 | MSI | Tailscale IP `:8318` | `~/.config/fleet/msi-fallback/config.json` | access-only copies (no `refresh_token`) |
| Fallback 2 | Mac | `127.0.0.1:8318`, exposed to the tailnet with Tailscale Serve | `~/.config/fleet/fallback/proxy.json` | access-only copies |

HP runs a build of `main`, installed under
`~/.local/share/cli-proxy-api/releases/main-<short-sha>/cli-proxy-api` and selected by
the systemd drop-in `99-fork-release.conf`; the release directory holds a `COMMIT`
file. MSI still runs a copy of the previous HP binary, which only serves the v0
management API.

The HP management panel is built from `main` of
`G33KM44N38/Cli-Proxy-API-Management-Center` and calls `/v8/management`. Install it
only on an engine that answers `/v8/management/config` with 401 or 200, not 404. Clients never call these proxies directly from Claude Code:
a Fleet router on `127.0.0.1:8319` tries HP, then MSI, then the Mac.

## Behaviour Fleet relies on

- **Access-only credentials.** Fallbacks load auth files without `refresh_token`.
  They must serve requests with the copied `access_token` until it expires, and must
  not mark the account unusable or rewrite the file because refresh is impossible.
  Fleet replaces the files every minute with HP's latest tokens.
- **Auth directory hot reload.** New, changed and removed files in `auth-dir` must
  be picked up without a restart.
- **`claude-header-defaults`.** Claude Code requests are forwarded unchanged only
  when the client version equals this block; it is read at startup only, so Fleet
  restarts a fallback when it mirrors a new value from HP.
- **Account prefixes.** Codex auth files carry `prefix`; models are exposed as
  `<prefix>/<model>`. The Mac router pins conversations to these prefixes.
- **Failover signals.** The router fails over on connection errors, 5xx, 401, 403
  and 429 returned before the first byte. Errors that mean "this backend cannot
  serve" must use those statuses; client errors must stay 4xx (400, 404, 413).
- **API keys.** Each caller has its own key in `api-keys`; unauthenticated requests
  must get 401.

## Changing the engine

1. Build and test here (`go test ./...`, `gofmt`), then push to `main` as described
   in [`AGENTS.md`](../AGENTS.md).
2. Deployment needs the user's authorization. Install the new binary on HP first,
   verify one real Claude and Codex response, then copy it to MSI and the Mac.
3. If a change touches the behaviour listed above, update Fleet's
   [`docs/proxy.md`](https://github.com/G33KM44N38/fleet/blob/main/docs/proxy.md)
   and its router tests in the same delivery.
