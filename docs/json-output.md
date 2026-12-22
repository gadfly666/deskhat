# deskhat's JSON output

`deskhat list --json` and `deskhat doctor --json` print one JSON object to
standard output. Token values never appear in either.

Each object has a `"version"` field, which is `1` for the shapes below. New
fields may be added without changing the version. Any other change to these
shapes increases the version.

## `deskhat list --json`

```json
{
  "version": 1,
  "workspaces": [
    {
      "path": "/home/me/work/client",
      "accounts": [
        {
          "account": "gitlab:gitlab.com:alice",
          "service": "gitlab",
          "host": "gitlab.com",
          "url": "https://gitlab.com",
          "username": "alice",
          "store": "keychain"
        }
      ]
    }
  ]
}
```

- `workspaces`: every workspace, in the order of the global git config. It is `[]` when there are none.
- `path`: the workspace folder.
- `accounts`: one entry per service the workspace has an account on.
- `account`: the account's name, `<service>:<host>:<username>`.
- `service`: `gitlab` or `github`.
- `host`: the host, lowercase, with `:port` only for a non-default port.
- `url`: the base URL, with its scheme.
- `username`: the username on the service.
- `store`: where the account's token lives.
  - `keychain`: the macOS Keychain.
  - `secret-service`: the Linux Secret Service.
  - `file`: a file readable only by you.
  - `none`: there is no token file, and this system has no OS store.

  `list` doesn't read the token, so `store` says where the token should be, not that it is there. `doctor` checks that.

## `deskhat doctor --json`

```json
{
  "version": 1,
  "ok": false,
  "problems": 1,
  "checks": [
    {
      "workspace": "/home/me/work/client",
      "account": "gitlab:gitlab.com:alice",
      "check": "login",
      "status": "fail",
      "message": "gitlab.com rejected the token; run deskhat setup in /home/me/work/client to log in again"
    }
  ]
}
```

- `ok`: `true` when no check failed. `doctor` exits 0 when `ok` is `true` and 1 otherwise.
- `problems`: the number of checks with status `fail`.
- `checks`: every finding.
- `workspace`: the workspace folder. It is empty (`""`) for checks of the machine, such as `shim`.
- `account`: the account the check is about. It is empty for checks of the whole workspace, such as `identity` and `remotes`.
- `check`: what was checked. It is one of the names in the table below.
- `status`:
  - `ok`: the check passed.
  - `info`: for information only, such as a CLI that isn't installed.
  - `warn`: worth fixing, but not a problem.
  - `fail`: a problem.
- `message`: what was found and how to fix it, in English. Don't parse it.

| `check` | Scope | What it checks |
| --- | --- | --- |
| `config` | workspace | The workspace config can be read. |
| `identity` | workspace | `user.name` and `user.email` are set in the workspace config. |
| `remotes` | workspace | No remote of a repo in the workspace still uses SSH for one of the workspace's hosts. |
| `store` | account | The token store holding the account's token is reachable. A file-stored token gives `warn`, with the command to move it to the OS store. |
| `token` | account | The account's token is stored and readable, and is renewed if it is about to expire. |
| `login` | account | The host accepts the token. |
| `username` | account | The token still belongs to the account's username. A different username means the account was renamed on the service. |
| `cli` | account | The service's CLI (`glab` or `gh`) and, for `glab`, its version. A browser-login account needs glab 1.111 or later. A CLI that isn't installed gives `info`. |
| `shim` | machine | For each installed CLI that a workspace uses, deskhat's shim exists and comes first on PATH. |

When an earlier check fails, the checks that depend on it are skipped. For example, `login` isn't run without a token.
