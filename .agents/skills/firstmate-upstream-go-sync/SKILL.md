---
name: firstmate-upstream-go-sync
description: Load before pulling the original project's new commits (upstream kunchenguid/firstmate) into this fork, when merging upstream/main, resolving the resulting conflicts, or carrying an upstream shell change into the fork's Go helpers and proving shell and Go still agree.
user-invocable: false
metadata:
  internal: true
---

# firstmate-upstream-go-sync

This fork keeps its own history, a Go port under `go/`, and local features that upstream lacks.
A sync is a pull only: `firstmate-self-repo` owns the publication boundary, and nothing here authorizes a push, issue, comment or pull request on upstream.
`docs/go-port.md` owns the Go inventory, the helper rule and the parity tables; do not restate them.
Run the work as a local-only ship: a merge commit on a task branch that lands by fast-forward on the captain's word.

## Procedure

1. Read-only fetch: `git fetch upstream` (the upstream push URL is disabled; keep it so).
   Never rebase, always `git merge upstream/main` so local history stays.
2. Branch from current local main and re-check main before landing: it moves while a sync runs (a local feature can be reverted or added mid-run).
   Merge main into the branch again at the end, rebuild the Go pilot binaries and rerun the affected tests.
3. Resolve every conflict keeping both intents: upstream fixes come in, local features stay.
   Where both changed the same behavior, take upstream's structure and re-apply the local behavior on top.
   A feature the captain reverted on main is not carried forward; take upstream's file and tests as they are.
4. Carry upstream's shell changes into Go, update the Go unit tests, `docs/go-port.md` and the parity table.
5. Prove it (below), record results and pre-existing failures in the task report, then report done.

## Conflict resolution that scales

The merge base is old when earlier syncs were squashes or cherry-picks, so a trial merge conflicts on 100+ files.
The base must be the upstream snapshot the last sync copied, never a local commit and never the closest blob.

- Find the snapshot: score candidate upstream commits (`git rev-list upstream/main`, first 100) by how many unmodified `bin/*.sh` blobs equal local main's blob at that commit; the peak is the snapshot (call it S).
- For every file run `git merge-file -p --diff-algorithm=histogram <main-blob> <S-blob> <upstream-blob>`.
  Most files merge clean; the rest leave a few hunks.
  A local commit as base (the previous sync commit) silently deletes every local feature upstream never had; a closest-blob base silently drops upstream lines.
- Measure instead of trusting the result: for each changed file, list lines of upstream absent from both main and the merge, and lines of main absent from upstream and the merge.
  Also check that every function defined on either side is still defined exactly once (duplicated blocks and lost brace closes both appear after hand resolution).
- Hand-resolve remaining hunks keeping both intents; run `bash -n` on every shell file, `jq .` on every JSON file, and `git grep -n '^<<<<<<< '` before committing.
- Local-only features must still have their tests passing after the merge; a test that fails on the merge but passes on local main is a lost feature, not noise.

Recurring areas and what they needed:

- Test files that carry a local assertion beside upstream's rewritten one: take upstream's test unless the local behavior is the point.
- Harness name detection (`fm-harness.sh`, `fm-session-lock-lib.sh`, `fm-agent-process-lib.sh`): take upstream's wording and keep the local `pig` entries.
- `fm-spawn.sh`: union of the local flags and upstream's (`--closes`), the meta key list, and the relaunch refusals; keep one agy model validation (the one with the account home).
- Lists of test names in `fm-test-run.sh` and per-task state files in `fm-teardown.sh`: union both sides.
- Pinned hashes: `bin/fm-remote-entrypoint.sh` pins the SHA-256 of `bin/fm-remote-doctor.sh`; recompute after any doctor difference.
- Generated files such as the agy rule files: regenerate with their script after `AGENTS.md` changes.
- A local default that upstream made opt-in (declared-wait supersession): keep the local default and opt upstream's test cases out with the config flag.

## Finding what must reach Go

Go touches the shell world in two ways: a ported helper replaces a script, and a Go package shells out to a script.
List both with `ls go/cmd` and `grep -rhoE 'fm-[a-z0-9-]+\.sh' --include='*.go' go`.

1. For every ported or Go-routed script, diff the merged file against local main and upstream's change since the merge base (`git diff <base> upstream/main -- bin/<name>.sh tests/<name>.test.sh`).
   An empty diff means no parity work.
2. A shell change in a sourced library that a Go port mirrors (for example `fm-env-lib.sh`) needs a read of the Go twin even if it is only a comment.
3. For a Go package that calls a script, check the called subcommands and their output contract in the merged script (for example pane-park calls `fm-park.sh lease|triggers|resume`).
4. Where behavior changed, change the Go code first, add a unit test in the same package, then run the shell suite with the Go pilot off and on (scratch `config/go-pilot`, per `docs/go-port.md`) so both paths are shown to agree.
5. Refresh the `docs/go-port.md` script inventory: new upstream scripts appear as shell, line counts move.

## Proof

- `cd go && go build ./... && go vet ./... && go test ./...`
- `bin/fm-lint.sh` (long, memory-fallback notices are disclosed, not failures) and `bin/fm-test-run.sh --check-coverage`.
- `bin/fm-test-run.sh --jobs 1` on every test file added or modified by the merge (`git diff --name-only --diff-filter=AM main HEAD -- 'tests/*.test.sh'`). `--changed` refuses a source path with no mapping (for example `.opencode/plugins/*`), so pass the list explicitly.
  Keep heavy runs serial; the touched set is about 60 suites and takes roughly two hours.
- Triage each failure against pristine copies of both upstream and local main (a failure on main too is pre-existing; one neither shares is a merge defect).
  Use `git archive <rev> | tar -x -C <scratch>` and run the test there: `git archive upstream/main | tar -x -C <scratch>` and run the same test there with `bash tests/<name>.test.sh` (many suites accept `FM_TEST_ONLY=<function>`).
  A failure upstream shares is pre-existing; one it does not share is a merge defect.
  Known host-only failures: suites needing Chrome (`FM_CHROME_BIN`) or a live codex/agy, and any test written for bash 4 or newer, since the host runs bash 3.2 (an empty array under `set -u` is unbound there; use `${arr[@]+"${arr[@]}"}`).
- Timing-sensitive watcher suites can flake under load; rerun the single case before calling it a defect.

## Disk care

Check `df -h /` before each heavy shard; internal free space must stay above 5 GB.
Go build caches, the upstream scratch copy and test temp directories are the large items: remove the scratch copy and run `go clean -cache` when finished.
Keep proof logs under the task's data directory, never in the worktree.

## Report

Write the result to the task report: merge commit, conflict counts by resolution method, Go parity findings (usually "none needed" with the evidence), every command run with its result, and each failing test classified as pre-existing upstream, host-only, or fixed.
