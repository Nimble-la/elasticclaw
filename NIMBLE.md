# Nimble fork of ElasticClaw

This repository is Nimble's fork of [elasticclaw/elasticclaw](https://github.com/elasticclaw/elasticclaw). We use it to run faster internal loops on the Nimble Factory. Changes may be offered upstream later; that is our decision.

- Product lead and project manager: Matias Boselli.
- Technical reference and reviewer: Ana Berg (`@AnaBerg`).
- Board: Linear team AIEDEV.

## Branches

| Branch | Role |
|---|---|
| `main` | Mirror of upstream `main`. Never commit Nimble work here. Updated by fast-forward only. |
| `development` | Nimble's main branch and the repository default. Every feature and fix branches from here and merges back here. |

Upstream tags are mirrored too. Nimble releases need their own tag scheme so they never clash with upstream tags (being defined).

## Pull request rules

These rules are enforced by GitHub on `development`.

1. **Every PR has a Linear issue.** The issue ID (for example `AIEDEV-123`) must appear in the PR title or the branch name. The `Linear ticket` check blocks the PR otherwise. Small fixes also need an issue: Linear is our record of what changed and why.
2. **Every PR has a reviewer.** At least 1 approval is required.
3. **Ana reviews every PR.** `.github/CODEOWNERS` assigns her to all files and her approval is required. For her own PRs, Ana merges through the bypass of her maintain role (still through a PR, never a direct push).
4. **Squash merge for feature PRs.** One commit per PR keeps history clean and makes cherry-picking upstream easy. Exception: the upstream sync PR uses a merge commit (see below).
5. **New commits dismiss approvals.** Pushing after an approval requires a new review.
6. **Checks must pass:** `Linear ticket`, `Unit tests`, `Build`, `Web UI build`.
7. **No force pushes or deletion** of `development` or `main`.
8. **Use the PR template:** Linear issue, what changes, how it was tested.
9. **Keep process and product apart.** A feature PR does not touch `NIMBLE.md` or `.github/`. Process changes go in their own PR, so a feature can be sent upstream without carrying Nimble files.

Branch names: `<type>/<LINEAR-ID>-<short-description>`, for example `feat/AIEDEV-45-project-selector`. Linear's "copy git branch name" also works.

## Upstream sync

Upstream keeps moving (often several merges a day). Two steps keep us close to it:

1. **Daily, automatic:** the `Upstream sync` workflow fast-forwards `main` to upstream `main` at 06:00 Buenos Aires. If it fails, someone committed to `main`: fix that first.
2. **Weekly, human-reviewed:** before the weekly Factory call, open a PR from `main` into `development`:

   ```bash
   gh pr create --base development --head main --title "Sync upstream into development (YYYY-MM-DD)"
   ```

   Ana reviews it and resolves conflicts with our changes. **Merge it with "Create a merge commit", never squash.** Squashing drops upstream history, and every later sync would conflict on the same commits again.

Manual sync, if needed:

```bash
git fetch upstream
git switch main && git merge --ff-only upstream/main && git push origin main
```

## Sending changes upstream

Most work stays in `development`. When a change is worth offering to elasticclaw/elasticclaw, send it from a temporary branch based on `main`. **Never merge `development` into `main`**: `main` must stay identical to upstream, or the daily sync breaks and a PR from `main` would carry every Nimble change and file.

```
upstream/main ──daily sync──► main (mirror) ──weekly PR──► development
      ▲                         │                          │  ▲
      │                         │                          │  │ PR (squash)
      │                         ▼                          ▼  │
      └──── PR ──── upstream/<feature>  ◄── cherry-pick ── feat/AIEDEV-45-x
               (temporary branch from main)
```

1. Build and merge the feature in `development` as usual. Squash merge leaves it as one commit.
2. Create a temporary branch from upstream `main` and cherry-pick that commit:

   ```bash
   git fetch upstream
   git fetch origin   # the squash commit must exist locally
   git switch -c upstream/AIEDEV-45-x upstream/main
   git cherry-pick <squash-commit-sha>
   git push origin upstream/AIEDEV-45-x
   ```

3. Open the PR from that branch straight to upstream. It does not go through our `main`:

   ```bash
   gh pr create --repo elasticclaw/elasticclaw --base main --head Nimble-la:upstream/AIEDEV-45-x
   ```

4. If upstream merges it, the daily sync brings it into our `main` and the weekly sync PR brings it into `development`. The change is already there, so git usually resolves it without conflicts.

Our own changes never reach `main` directly. `main` only receives what upstream has accepted.

## Releases

Being defined: version scheme, release notes, Slack notifications, and the test environment before deploying to client factories. Upstream's release workflows in `.depot/workflows/` are not active on this fork.

## Keeping merges clean

Avoid editing upstream files only to document Nimble process; put it here or under `.github/`. Every edit to an upstream file becomes a possible conflict in the weekly sync.
