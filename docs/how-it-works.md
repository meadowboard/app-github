# How the GitHub app works

The app is an ordinary Meadowboard app. It uses only the public API through the [Go SDK](https://github.com/meadowboard/sdk-go) and its two-way sync helper, `extsync`, and has no privileges beyond the scopes an admin grants it at install time.

Each route connects a Meadowboard project with a GitHub repository:

- **Meadowboard to GitHub.** Changes to a linked item's title, description and status are written to its issue right away. Done items close the issue as completed, cancelled items as not planned. New comments are copied to the issue. With `create_issues`, every new item of the project gets an issue too. Leave it off for a public repository unless everything in the project may be published.
- **GitHub to Meadowboard.** Edits to a linked issue's title, description and open or closed state come back as proposals, so a person reviews them before they apply. With `import_issues`, every new open issue becomes a proposed new item. Comments on linked issues are copied to the item.
- **Both sides changed the same thing?** The newer change wins. A rejected proposal keeps Meadowboard's version, and the app writes it back to the issue.
- Each linked item shows its issue in the app's own custom fields. The app keeps its own state (which item is linked to which issue) in its own PostgreSQL database, and never echoes its own changes back.
- **Pull requests, branches and commits** that name an item by its reference, such as `MDW-12` in a branch name, a commit message or a pull request title, show up in the app's panel on the item. When a pull request that says it closes an item ("Fixes MDW-12", "closes", "resolves") is merged, the app proposes moving the item to done, with the pull request as evidence.
- GitHub reports changes by webhook. If deliveries are missed, for example while the app is down, the app catches up by asking GitHub for recently updated issues every 10 minutes.

Confidential items are never synced: the app doesn't ask for `confidential:read`, so it can't see them.

