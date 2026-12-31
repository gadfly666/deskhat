<p align="center">
  <img src="assets/logo.svg" alt="deskhat logo: a pineapple character wearing a blue hat" width="160">
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/wordmark-dark.svg">
    <img src="assets/wordmark-light.svg" alt="deskhat" width="220">
  </picture>
</p>

<p align="center">
  <em>A different hat at each desk.</em>
</p>

<p align="center">
  <a href="#features">Features</a> ·
  <a href="#install">Install</a> ·
  <a href="#quick-start">Quick start</a> ·
  <a href="#commands">Commands</a> ·
  <a href="#how-it-works">How it works</a>
</p>

---

deskhat gives each workspace folder its own account on a git hosting service, such as GitLab or GitHub. Once a folder is set up, every repo under it uses that account, for git over HTTPS and for the service's CLI (`glab` or `gh`). That holds whoever runs them: you in a shell, a coding agent, an IDE or a script.

- **No SSH keys or host aliases.** A pasted `git@host:` URL goes over HTTPS with the workspace's account.
- **No switching accounts.** The account comes from the folder you're in, not from a global setting.
- **Tokens in the OS secret store.** They're kept in the macOS Keychain or the Linux Secret Service, in deskhat's own entries, and given to git or the CLI only for the command that needs them. GitLab browser-login tokens are renewed for you.
- **Wrong-account actions fail clearly.** Outside any workspace, deskhat answers for no host, so the command fails instead of quietly using the wrong account.

## Features

| Area | What's supported |
| --- | --- |
| **Services** | GitLab (gitlab.com and self-hosted) and GitHub (github.com and GitHub Enterprise). |
| **Workspaces** | One account per service in each folder, applied to every repo under it. Several workspaces can share an account. Workspaces don't nest. |
| **Git** | Credentials over HTTPS, SSH URLs rewritten to HTTPS, and the account's name and email on commits. |
| **CLIs** | `glab` and `gh` act as the workspace's account, through shims. |
| **Login** | Browser login with your own OAuth app, which also works over SSH and on headless machines, or a personal access token. |
| **Token storage** | macOS Keychain or Linux Secret Service, or a file only you can read (`--store file`, and the fallback on Linux without a Secret Service). |
| **Token renewal** | GitLab browser-login tokens are renewed before they expire, once even when several commands run in parallel. |
| **Checks** | `deskhat doctor` checks the commit identity, remotes, token, login, CLI version and shims, and says how to fix what's wrong. |
| **Scripting** | `list` and `doctor` have a documented `--json` output. |
| **Undo** | `deskhat clean` removes a workspace, and can restore the original remotes. |
| **Systems** | macOS (Apple Silicon and Intel) and Linux (amd64 and arm64). |

## Install

**macOS** (Homebrew):

```sh
brew install gadfly666/tap/deskhat
deskhat shim install
```

This installs the prebuilt binary for Apple Silicon or Intel from the GitHub release, so Xcode isn't needed.

**Linux** (amd64 or arm64; tested on Fedora):

```sh
curl -o- https://raw.githubusercontent.com/gadfly666/deskhat/v0.2.0/install.sh | bash
```

On Linux, the script:

- downloads the release binary and checks it against the release's checksums;
- installs it to `~/.local/bin`;
- runs `deskhat shim install`.

Install `libsecret` (`sudo dnf install libsecret`) so tokens go to the Secret Service and not to files. To update, run the script again. `DESKHAT_VERSION=v1.2.3` picks a version.

`deskhat shim install` puts the `gh` and `glab` shims first on PATH by adding a marked block to `~/.zshrc` or `~/.bashrc`. Set `PROFILE=/dev/null` to skip that edit. git is the only other requirement; gh and glab are optional.

## Quick start

gitlab.com and github.com work right away. A self-hosted host needs [an OAuth app of your own](#your-own-oauth-app) first.

```sh
mkdir -p ~/work/client && cd ~/work/client
deskhat setup --gitlab                  # opens the browser to log in
git clone git@gitlab.com:client/app.git # goes over HTTPS as that account
cd app && glab mr list                  # glab acts as the same account
```

More examples:

- **GitHub:** `deskhat setup --github` in another folder.
- **A self-hosted host:** `deskhat setup --gitlab -H gitlab.example.com --client-id <id>`, with an app registered on that host. The next workspace on that host needs no `--client-id`.
- **A personal access token instead of a browser login:** `deskhat setup --gitlab --token-stdin < token.txt`.

Repos already in the folder have their SSH remotes switched to HTTPS. The original URLs are recorded, so `deskhat clean` can restore them.

## Your own OAuth app

On gitlab.com and github.com, deskhat logs in with the public client IDs built into `glab` and `gh`, so there is nothing to register. The approval page names that CLI's app, and revoking the app logs out both deskhat and the CLI.

Every other host needs an OAuth app you register there. It needs no client secret, and only you authorize it. You can also use your own app on gitlab.com or github.com, so that the approval page names it instead.

- **GitHub** (github.com or GitHub Enterprise): open `https://<host>/settings/applications/new`. Any homepage and callback URL will do, since neither is used. After creating it, tick **Enable Device Flow** and copy the **Client ID**.
- **GitLab** (gitlab.com or self-hosted): open `https://<host>/-/user_settings/applications`. Untick **Confidential**, tick the scopes `api`, `read_user` and `write_repository`, and give any redirect URI (for example `http://localhost`), since it isn't used. Copy the **Application ID**.

Run `deskhat setup --client-id <id>` once per host. deskhat keeps the ID in your global git config as `deskhat.<base URL>.clientId`, and each token remembers the app it came from, so renewal keeps working if you later switch apps. Your own app is used over the built-in one; to go back to the built-in one, run `git config --global --unset deskhat.https://gitlab.com.clientId` (or `github.com`). A personal access token with `--token-stdin` needs no app.

## Commands

| Command | What it does |
| --- | --- |
| `deskhat setup [--gitlab \| --github] [-H host-or-url] [--token-stdin] [--client-id id] [--store os\|file] [-b browser]` | Assigns an account to the current folder. Run it again to log in again or to move the token between stores. |
| `deskhat list [--json]` | Shows every workspace, with its service, host, account and token store. |
| `deskhat doctor [--json]` | Checks every workspace and exits non-zero if something is wrong. |
| `deskhat clean [--restore-remotes]` | Removes the current workspace. The account's token is deleted once no other workspace uses it. |
| `deskhat shim install` | Creates the `gh` and `glab` shims and puts them first on PATH. |

`deskhat <command> --help` gives the details. The `--json` output is described in [docs/json-output.md](docs/json-output.md).

## How it works

- **The workspace link.** `setup` adds a conditional include (`includeIf "gitdir:<folder>/"`) to your global git config. It points to a `.gitconfig` in the workspace folder.
- **The workspace config.** That `.gitconfig` holds:
  - the commit identity;
  - deskhat as the credential helper for the host;
  - rewrites that send the host's SSH URLs over HTTPS.
- **The shims.** They are small links named `gh` and `glab`. In a workspace, a shim puts the account's token in the CLI's environment, then runs the real CLI with your own CLI config.

## License

MIT
