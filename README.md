# meadowboard/app-github

The GitHub app for [Meadowboard](https://meadowboard.com): it keeps Meadowboard items and GitHub issues in sync in both directions, and links pull requests, branches and commits to the items they name.

Meadowboard is an open-source, agent-native project tracker: agents and apps work through one public API and MCP, and people supervise in a fast, accessible, local-first web client.

> **Pre-alpha.** Work in progress. Not for production.

## How it works

The app is an ordinary Meadowboard app. It uses only the public API through the [Go SDK](https://github.com/meadowboard/sdk-go) and has no privileges beyond the scopes an admin grants it at install time:

- Changes made on GitHub come back into Meadowboard as proposals, so a person reviews them before they apply.
- Each linked item shows its GitHub issue in the app's own custom fields.
- The app keeps its own state (which item is linked to which issue) in its own storage.

## Run it

```sh
MEADOWBOARD_GITHUB_BASE_URL=https://github-app.example.com go run ./cmd/meadowboard-github
```

Meadowboard fetches the manifest from `<base URL>/manifest.json`. An admin installs the app by pasting that URL into the workspace's app settings.

| Variable | |
|---|---|
| `MEADOWBOARD_GITHUB_BASE_URL` | The `https` URL Meadowboard reaches the app at. Required. |
| `MEADOWBOARD_GITHUB_ADDR` | The address to listen on. Default `:8080`. |

## Develop

```sh
go test ./...
golangci-lint run
```

Read [`AGENTS.md`](AGENTS.md) and [`CONTRIBUTING.md`](CONTRIBUTING.md) first.

## License

Apache License 2.0.
