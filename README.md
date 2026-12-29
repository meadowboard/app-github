<p align="center">
  <a href="https://meadowboard.com">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/meadowboard/.github/main/profile/meadowboard-logo-dark.svg">
      <img src="https://raw.githubusercontent.com/meadowboard/.github/main/profile/meadowboard-logo-light.svg" alt="Meadowboard" width="300">
    </picture>
  </a>
</p>

<p align="center">
  <strong>The GitHub app for Meadowboard.</strong> Keeps items and GitHub issues in sync both ways,<br>
  and links pull requests, branches and commits to the items they name.
</p>

<p align="center">
  <a href="#readme"><img src="https://img.shields.io/badge/status-pre--release-c2410c" alt="Status: pre-release"></a>
  <a href="https://github.com/meadowboard/app-github/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/meadowboard/app-github/ci.yml?branch=main&label=CI" alt="CI"></a>
  <a href="https://github.com/meadowboard/app-github/pkgs/container/app-github"><img src="https://img.shields.io/badge/image-ghcr.io%2Fmeadowboard%2Fapp-github-2496ed" alt="Container image"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue" alt="License: Apache-2.0"></a>
  <a href="https://hosted.weblate.org/engage/meadowboard/"><img src="https://hosted.weblate.org/widget/meadowboard/app-github/svg-badge.svg" alt="Translation status"></a>
</p>

<p align="center">
  <a href="https://meadowboard.com">Website</a> ·
  <a href="#quick-start">Quick start</a> ·
  <a href="docs/running.md">Settings</a> ·
  <a href="#contributing">Contributing</a> ·
  <a href="#translations">Translate</a> ·
  <a href="SECURITY.md">Security</a>
</p>

> [!WARNING]
> **Meadowboard isn't stable yet.** There is no supported release, and the API, the data model and everything built on them can still change in breaking ways from one commit to the next. Please don't trust it with work you can't afford to lose. Trying it out and telling us what breaks is very welcome.

## What's in here

Meadowboard is an open-source project tracker built for teams where coding agents do much of the work. Agents and apps go through one public API and an MCP server, and people supervise in a local-first web client. This app connects it with GitHub.

Each route connects a Meadowboard project with a GitHub repository. It works with github.com or GitHub Enterprise Server.

- **Meadowboard to GitHub.** Title, description and status changes on a linked item are written to its issue right away, and new comments are copied. Done items close the issue as completed, cancelled items as not planned.
- **GitHub to Meadowboard.** Edits on a linked issue come back as **proposals**, so a person reviews them before anything changes. New open issues can be imported as proposed items too.
- **Pull requests, branches and commits** that mention an item, such as `MDW-12` in a branch name, show up in the app's panel on the item. When a pull request that says "Fixes MDW-12" is merged, the app proposes moving the item to done.
- **Tools for agents**: agents connected to Meadowboard over MCP can see what is linked to an item, and link an issue or a pull request that already exists.
- **Nothing confidential leaves.** The app never asks for `confidential:read`, so confidential items are invisible to it. New items get an issue only on routes where `create_issues` is on, so a public repository publishes nothing you didn't ask for.

It is an ordinary Meadowboard app with no privileges beyond the scopes an admin grants at install time, built on the [Go SDK](https://github.com/meadowboard/sdk-go)'s `extsync` and `devlinks` helpers. [docs/how-it-works.md](docs/how-it-works.md) covers conflicts, catch-up after missed webhooks and the rest.

## Quick start

You need a Meadowboard workspace, PostgreSQL 16 or newer, a GitHub token that can read and write the repositories' issues, and a public `https` address for the app.

```sh
docker run -p 8080:8080 -e MEADOWBOARD_GITHUB_BASE_URL=https://github-app.example.com \
  ghcr.io/meadowboard/app-github:main
```

1. With only the base URL set, the app serves its manifest at `<base URL>/manifest.json`. An owner or admin installs it from there in Meadowboard, which shows the app's credentials once.
2. On GitHub, add a webhook that sends **Issues**, **Issue comments**, **Pull requests**, **Pushes** and **Branch or tag creation** events to `<base URL>/hooks/github`, with a secret.
3. Restart the app with the credentials, `DATABASE_URL`, `GITHUB_TOKEN`, `GITHUB_WEBHOOK_SECRET` and the routes.

[docs/running.md](docs/running.md) lists every setting and how to build the image yourself.

## Development

You need Go 1.27 or newer and Docker for the database and end-to-end tests.

```sh
go test -short ./...   # unit tests
go test ./...          # and the store's tests against PostgreSQL
./scripts/e2e.sh       # end-to-end tests against a real Meadowboard server
golangci-lint run
```

The end-to-end tests build the server pinned in `e2e/SERVER_VERSION`, install the app from its manifest and drive a fake GitHub API with signed webhooks, then check the results through Meadowboard's public API, including that a confidential item never reaches GitHub. Set `MB_TEST_PG_IMAGE` (for example `postgres:16`) to test the store against another PostgreSQL version.

## Contributing

You don't need anyone's permission to start. Some good ways in:

- **Report something.** A bug, a GitHub event the app ignores, a step missing from this README: [open an issue](https://github.com/meadowboard/app-github/issues/new). Security problems go through [SECURITY.md](SECURITY.md) instead, never a public issue.
- **Fix something.** Small pull requests get reviewed fastest. For anything bigger, open an issue first so we can agree on the approach. Sync logic that isn't specific to GitHub belongs in the [SDK](https://github.com/meadowboard/sdk-go), so every tracker's app gets it.
- **Translate.** See below.

Before your first pull request, read [CONTRIBUTING.md](CONTRIBUTING.md). Two things matter from the start: every commit is signed off under the [DCO](https://developercertificate.org/) (`git commit -s`) and [signed](CONTRIBUTING.md#signed-commits) with a GPG or SSH key so GitHub shows it as Verified, and [AGENTS.md](AGENTS.md) holds the architecture rules, which apply to people and coding agents alike. Everyone taking part follows the [code of conduct](https://github.com/meadowboard/.github/blob/main/CODE_OF_CONDUCT.md).

## Translations

[![Translation status](https://hosted.weblate.org/widget/meadowboard/app-github/svg-badge.svg)](https://hosted.weblate.org/projects/meadowboard/app-github/)

Meadowboard is translated on [Hosted Weblate](https://hosted.weblate.org/engage/meadowboard/). English (`locales/en.json`) is the source language. Czech and German are translated in Weblate only, and Weblate sends the changes back as pull requests. To help, sign up on Weblate and pick a language. Please don't edit the translated catalogues here by hand: Weblate would overwrite the change.

## License

[Apache License 2.0](LICENSE). Every feature is open source; nothing is held back for a paid edition.

---

<sub>Meadowboard lives in several repositories: <a href="https://github.com/meadowboard/server">server</a> · <a href="https://github.com/meadowboard/web">web</a> · <a href="https://github.com/meadowboard/sdk-go">sdk-go</a> · <a href="https://github.com/meadowboard/sdk-js">sdk-js</a> · <b>app-github</b> · <a href="https://github.com/meadowboard/app-forgejo">app-forgejo</a> · <a href="https://github.com/meadowboard/app-triage">app-triage</a></sub>
