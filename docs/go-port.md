# Go port status and helper inventory

This document owns the Go port inventory for `bin/` scripts and the helper-phase parity record.
Shell remains the default execution path for every ported helper until a home explicitly opts in via `config/go-pilot`.

## Helper phase selection

The helper phase targets standalone executed helper scripts with existing `tests/` suites, excluding sourced `*-lib.sh` libraries and lifecycle-core scripts (`spawn`, `watch`, `teardown`, `wake`, `classify`, `control`, `send`, `brief`, `backends`, `afk`).

Picked helper set (all at full parity):

- `forge-detect` (`bin/fm-forge-detect.sh` -> `go/cmd/fm-forge-detect`)
- `env-cause` (`bin/fm-env-cause.sh` -> `go/cmd/fm-env-cause`)
- `storage-policy` (`bin/fm-storage-policy.sh` -> `go/cmd/fm-storage-policy`)
- `test-tap-verify` (`bin/fm-test-tap-verify.sh` -> `go/cmd/fm-test-tap-verify`)
- `lint-workflows` (`bin/fm-lint-workflows.sh` -> `go/cmd/fm-lint-workflows`)

Phase 3 batch 1 (all at full parity):

- `branch-prompt` (`bin/fm-branch-prompt.sh` -> `go/cmd/fm-branch-prompt`)
- `ci-budget-warn` (`bin/fm-ci-budget-warn.sh` -> `go/cmd/fm-ci-budget-warn`)
- `ensure-agents-md` (`bin/fm-ensure-agents-md.sh` -> `go/cmd/fm-ensure-agents-md`)
- `housekeeping` (`bin/fm-housekeeping.sh` -> `go/cmd/fm-housekeeping`)
- `devin-config` (`bin/fm-devin-config.sh` -> `go/cmd/fm-devin-config`)

Phase 3 batch 2 (all at full parity):

- `agy-rules` (`bin/fm-agy-rules.sh` -> `go/cmd/fm-agy-rules`)
- `decision-hold` (`bin/fm-decision-hold.sh` -> `go/cmd/fm-decision-hold`)
- `install-actionlint`, `install-shellcheck`, `install-hc`, `install-herdr` (`bin/fm-install-<tool>.sh` -> `go/cmd/fm-install-<tool>`, shared logic in `go/internal/toolinstall`)

Pre-existing non-helper or direct-Go binaries in `go/cmd/`:

- `fm-image-gen` (`bin/fm-image-gen.sh`), `fm-discord-relay`, and `fm-discord-pump` already invoke Go directly.
- `fm-colab-gpu` (`bin/fm-colab-gpu.sh`) is a direct Go tool: its shell entry point runs `bin/go-pilot/colab-gpu`, built by `bin/fm-go-pilot-build.sh`.
- `fm-calls` is a direct Go tool with no shell counterpart: `bin/go-pilot/calls` lists the open captain calls Bearings reports, and its package comment owns the usage and output format.
- `fm-claude-account-choice` is a direct Go tool with no shell counterpart: `bin/fm-spawn.sh` runs `bin/go-pilot/claude-account-choice` under `config/claude-account-policy`, and its package comment owns the usage.
- `fm-hygiene` is a direct Go tool with no shell counterpart: callers (`bin/fm-watch.sh`'s disk warning, operators) run `bin/go-pilot/hygiene`, built by `bin/fm-go-pilot-build.sh`, and its package comment owns the usage; it asks `bin/fm-disk-limits-lib.sh` for the alarm default.
- `fm-pane-park` (`bin/fm-pane-park.sh`) is new Go logic behind a shell entry point that builds it and exposes the shell owners it calls.
- `fm-path` (`bin/fm-path-lib.sh`), `fm-line-cap` (`bin/fm-line-cap-lib.sh`), `fm-env-get` (`bin/fm-env-lib.sh`), and `fm-tangle-check` (`bin/fm-tangle-lib.sh`) are sourced libraries whose Go binaries cannot replace shell sourcing, so they remain unlisted for `config/go-pilot` routing.

## Phase-2 batch selection

Phase 2 applies the helper phase rule above, and within it prefers helpers that source no shell library, are small, have a suite that exercises them directly, and run often.

| pick | lines | why |
| --- | --- | --- |
| `project-mode` | 315 | read on dispatch, promotion, fleet sync, and home seeding |
| `model-preflight` | 141 | gates every spawn |
| `lavish-health` | 24 | runs at session start |
| `lavish-capture` | 21 | shares the Lavish suite, so both land under one proof |
| `discord-front-desk-gate` | 20 | smallest self-contained gate |
| `update-go-check` | 114 | runs on every self-update and guards the Go pilot itself |

Next candidates, with the reason each waits:

- `git-push-guard`: next. It guards every push, so it gets its own task and review.
- `jev-mem-guard`: a shell wrapper over Python, so porting it means porting the whole Python tool.
- `lavish-url`: depends on `bin/fm-lavish-url.py`, which ports with it.
- `operational-input`: runs constantly, but it is also a sourced library, so it is out of the helper rule.

## Phase-3 selection

Phase 3 ports one script per task when it sits on a safety path.
`git-strip-ai-trailers` (`bin/fm-git-strip-ai-trailers.sh` -> `go/cmd/fm-git-strip-ai-trailers`, logic in `go/internal/gitstrip`) runs on every task commit through the commit-msg hook and installs the per-launch hooks directory, so it had its own task and review.
Its three subcommands (message strip, `install`, `env-file`) are ported together, since the installer is the part that writes git hook configuration.
Installed hooks keep working across the switch because the Go installer writes byte-identical hook files that still call the shell entry point `bin/fm-git-strip-ai-trailers.sh`, never the Go binary.
That entry point routes to Go only when `config/go-pilot` lists the tool, and otherwise runs the shell fallback, which stays in place.
The Go binary derives that entry point path from its own location (`bin/go-pilot/<tool>` -> `bin/fm-git-strip-ai-trailers.sh`).

## Helper parity results

Each picked helper passed its `tests/` suites in both default shell mode and scratch `config/go-pilot` Go mode, plus Go unit tests (`go test ./...`).

| Tool | Test suite | Shell passes | Go-pilot passes | Go unit tests | Status |
| --- | --- | --- | --- | --- | --- |
| forge-detect | `tests/fm-forge-detect.test.sh` | 5 | 5 | 5 | full parity |
| env-cause | `tests/fm-env-cause.test.sh` | 10 | 10 | 3 | full parity |
| storage-policy | `tests/fm-storage-policy.test.sh` | 7 | 7 | 3 | full parity |
| test-tap-verify | `tests/fm-test-tap-verify.test.sh` | 8 | 8 | 4 | full parity |
| lint-workflows | `tests/fm-lint-workflows.test.sh` | 16 | 16 | 3 | full parity |

### Phase 2

Counts are passing cases per suite, so a suite that covers two tools repeats under each.
`tests/fm-session-start.test.sh` skips the same 2 host-gated cases in both modes.
`tests/fm-go-pilot.test.sh` (6) and `tests/fm-secondmate-restart.test.sh` (24) also pass in both modes.

| Tool | Test suite | Shell passes | Go-pilot passes | Go unit tests | Status |
| --- | --- | --- | --- | --- | --- |
| project-mode | `tests/fm-project-mode.test.sh` | 12 | 12 | 2 | full parity |
| project-mode | `tests/fm-task-delivery.test.sh` | 34 | 34 | 2 | full parity |
| project-mode | `tests/fm-secondmate-safety.test.sh` | 81 | 81 | 2 | full parity |
| project-mode | `tests/fm-secondmate-lifecycle-e2e.test.sh` | 6 | 6 | 2 | full parity |
| project-mode | `tests/fm-spawn-manual-pr-text.test.sh` | 2 | 2 | 2 | full parity |
| project-mode | `tests/fm-brief.test.sh` | 43 | 43 | 2 | full parity |
| project-mode | `tests/fm-backend.test.sh` | 40 | 40 | 2 | full parity |
| model-preflight | `tests/fm-model-preflight.test.sh` | 9 | 9 | 2 | full parity |
| lavish-health | `tests/fm-lavish-tools.test.sh` | 3 | 3 | 2 | full parity |
| lavish-health | `tests/fm-session-start.test.sh` | 66 | 66 | 2 | full parity |
| lavish-capture | `tests/fm-lavish-tools.test.sh` | 3 | 3 | 3 | full parity |
| discord-front-desk-gate | `tests/fm-pending-reply.test.sh` | 52 | 52 | 2 | full parity |
| update-go-check | `tests/fm-update-go-check.test.sh` | 2 | 2 | 2 | full parity |
| update-go-check | `tests/fm-update.test.sh` | 20 | 20 | 2 | full parity |

A differential run of each entry point without and with `config/go-pilot`, comparing exit status, stdout, stderr, and written files, matched on all 843 cases, and each Go binary received the caller's stdin (6 checks).

### Phase 3

| Tool | Test suite | Shell passes | Go-pilot passes | Go unit tests | Status |
| --- | --- | --- | --- | --- | --- |
| git-strip-ai-trailers | `tests/fm-git-strip-ai-trailers.test.sh` | 22 | 22 | 7 | full parity |
| git-strip-ai-trailers | `tests/fm-git-push-guard.test.sh` | 5 | 5 | 7 | full parity |

The differential run drove `bin/fm-git-strip-ai-trailers.sh` without and with `config/go-pilot` on the same inputs and compared exit status, stdout, stderr, and every file written (path, mode, content hash, and content): 1153 cases in the default UTF-8 locale and 303 in the C locale, covering 1000 and 150 randomised multi-line messages, 65 hand-written message edge cases (every matched name and address, case and whitespace variants, CRLF, unterminated last line, NUL bytes, non-ASCII spaces), 14 usage, refusal and file-permission paths, 37 install layouts (flags, guard file variants, refused worktrees, symlinked and relative hooks directories, quoting, umask, reinstall over a read-only install, linked worktrees), and 37 env-file cases (every `GIT_CONFIG_COUNT` boundary, symlinked directory, overwrite).
All cases matched except 6 that differ only in the wording of a failing OS tool's stderr (see below); their exit codes and written files matched.
A real-commit proof in a scratch repository ran all four install-by-route and commit-by-route combinations (shell or Go installs the hooks, shell or Go handles the commit): in each, the Cursor and Claude co-author trailers were stripped, a human `Co-authored-by` and a `Reviewed-by` trailer were kept, and the author identity was unchanged.
The hook files the two installers write are identical.

Known differences from the shell path:

- `project-mode` words its missing-argument usage line without bash's script path and line number.
- `lavish-capture` words a missing board directory error differently.
- `discord-front-desk-gate` ends the header at a NUL byte as macOS bash does, while bash 5 drops the NUL and reads on.
- `git-strip-ai-trailers` words OS-level failures differently on stderr (unreadable message file, unwritable hooks or env-file directory, a failed temp-file move), because the shell prints the text of `mktemp`, `mv`, `mkdir` or its own redirection error with a script line number or random temp suffix; exit codes and written files match.
- `git-strip-ai-trailers` ends a message line at its first NUL byte, as macOS bash 3.2 does, and treats the same Unicode spaces as white space that bash does in a UTF-8 locale (and only ASCII in the C locale).

### Phase 3 batch 1

The five helpers are the small self-contained ones that remained after phase 2.
`git-strip-ai-trailers` and `agy-trust` stay out of this batch because they sit on every commit and every Gemini launch and each gets its own review.
The proof is a side-by-side run of the shell script and the Go binary, through the same shell entry point without and with `config/go-pilot`, on identical sandboxes.
A case passes only when exit status, stdout, and every file written or removed under the sandbox are byte-identical.
Cases cover the help and usage paths, refusals, hostile inputs, and the bash quirks the shell shows.

| Tool | Differential cases | Identical in exit, stdout, files | Stderr wording differs | Go unit tests | Status |
| --- | --- | --- | --- | --- | --- |
| devin-config | 112 | 112 | 11 | 5 | full parity |
| ensure-agents-md | 187 | 187 | 3 | 4 | full parity |
| ci-budget-warn | 109 | 109 | 30 | 5 | full parity |
| branch-prompt | 43 | 42 | 0 | 3 | full parity |
| housekeeping | 103 | 103 | 0 | 4 | full parity |

The branch-prompt case that differs is a closed stdout, listed below.
The housekeeping cases are 34 `scan`, 45 `apply` and 24 `check`, `arm`, usage and record cases, run against stub `gh-axi`, `lsof`, `du`, `df`, `ps`, and a copied code root; the ids of the process rows hash a live pid and the branch deletion message prints a commit id, so the differential normalizes those two values.

Existing suites that exercise these scripts, all passing in default shell mode:

| Suite | Shell passes |
| --- | --- |
| `tests/fm-ensure-agents-md.test.sh` | 18 |
| `tests/fm-housekeeping.test.sh` | 1 (PASS summary) |
| `tests/fm-devin-harness.test.sh` | 7 |
| `tests/fm-branch-supervision.test.sh` | 39 |
| `tests/fm-pi-branch-extension.test.sh` | 52 |
| `tests/fm-ci-workflow.test.sh` | 19 |
| `tests/fm-brief.test.sh` | 48 |
| `tests/fm-go-pilot.test.sh` | 7 |
| `tests/fm-update-go-check.test.sh` | 2 |
| `tests/fm-update.test.sh` | 20 |

These suites also pass with a scratch `config/go-pilot` listing the five tools, but most of them set their own `FM_HOME` or config override, so only `tests/fm-housekeeping.test.sh` was observed reaching the Go binary (12 invocations); the differential above is the proof for the rest.
`tests/fm-go-pilot.test.sh` now also checks that each of the five shell entry points hands off to Go and passes the caller's stdin through.
`go/internal/branchprompt` additionally has a unit test that compares the Go output with the shell output byte for byte.

Known differences from the shell path:

- Missing-argument usage lines in `devin-config` and `ensure-agents-md` omit bash's script path and line number.
- `devin-config` words jq's parse errors for malformed JSON in its own way (6 inputs) and keeps jq's exit status 5; valid input is rendered exactly as jq 1.7.1 does, including number canonicalization, key order, and escapes.
- `ci-budget-warn` needs no python3: where the embedded Python crashed with a traceback before the script printed `failed to parse`, Go prints only the `failed to parse` line, with the same exit status.
- Operating system error text for permission failures (`grep`, `head`, `tail`, `mktemp`) differs between the shell tools and Go.
- `branch-prompt` with a closed stdout exits 0 where bash exits 1, because the Go runtime reopens closed standard descriptors.
- `branch-prompt` judges a whitespace-only include with Go's Unicode whitespace, which matches bash `tr` on macOS but can differ under another locale.
- Quirks kept as they are, not fixed: `housekeeping` skips process lines with a padded pid and its `apply` branch path keeps the doubled backslashes that make the `.git` check and the dry-run line differ from what the source intends; a fix belongs in a follow-up for both paths together.

### Phase 3: agy-trust

`agy-trust` (`bin/fm-agy-trust.sh` -> `go/cmd/fm-agy-trust`) is ported alone and reviewed against one question: does the Go version trust exactly the same scope and refuse exactly the same inputs.
It runs on every Antigravity spawn, so the proof is a side-by-side run of the original shell script and the Go version on one case list, over a throwaway `HOME` and throwaway repositories (never the real Antigravity config).

| Tool | Test suite | Shell passes | Go-pilot passes | Go unit tests | Status |
| --- | --- | --- | --- | --- | --- |
| agy-trust | `tests/fm-agy-harness.test.sh` (3 trust cases, 9 spawn cases that pre-register through it) | 12 | 12 | 15 | full parity |

`tests/fm-agy-harness.test.sh` aborts at its second case on the porting host in default shell mode too (a copied `bash` under a path with a space does not run), so the 12 cases ran from a copy of the suite whose call list names only the trust-related cases.

The side-by-side run covered 231 cases (usage, linked worktrees spelled through symlinks, relative, `..`, `.`, trailing and doubled slashes, primary checkouts, subdirectories, plain directories, other repositories, bare repositories, a project that is not the worktree's, `HOME` unset, empty, missing, relative, a file, a symlink, or the worktree itself, every store kind and mode, about 60 store contents, git environment variables, `CDPATH`, a stale `PWD`, and secondmate homes with every marker and directory-link shape) on three routes: the Go binary directly, `bin/fm-agy-trust.sh` routed to Go through `config/go-pilot`, and `bin/fm-agy-trust.sh` with no pilot config.
Exit status, stdout, and the resulting `HOME` tree including the `settings.json` bytes matched on all 693 runs.
Stderr is byte-identical on 213 of the 231 cases; see the first difference below for the rest.

Known differences from the shell path:

- The 17 cases with a malformed or oddly encoded `settings.json` print the same refusal line and exit status, but the one diagnostic line above it words the parse error itself in Go instead of Node's `JSON.parse` wording; the 18th differs only in the random temporary file name that its permission error quotes.
- The Go version does not need `node`: the shell version refused with "node is required" when it was missing from `PATH`, and the store is now rewritten by Go code that reproduces `JSON.parse` then `JSON.stringify(value, null, 2)` (key order, number and string spelling, duplicate keys, lone surrogates), checked against Node's own output in the unit tests.
- When writing the temporary replacement file fails part way, the Go version removes it; the shell version left it behind.

### Phase 3 batch 2

The last six small standalone helpers that load no other shell code and have suites that run them.
The four installers share one Go package and keep their own shell entry points.
The proof is the batch 1 method: each case runs through the same shell entry point without and with `config/go-pilot` on identical sandboxes, and passes only when exit status, stdout, the calls made to stubbed commands, and every file written or removed under the sandbox are identical.
Every Go-mode case was confirmed to reach the Go binary.
The installers ran only against stubbed `uname`, `curl`, `sha256sum`, and `sleep`, with a throwaway `HOME` and destination, so nothing was downloaded or installed on the machine.

| Tool | Differential cases | Identical in exit, stdout, files | Stderr wording differs | Go unit tests | Status |
| --- | --- | --- | --- | --- | --- |
| agy-rules | 78 | 78 | 8 | 0 | full parity |
| decision-hold | 147 | 147 | 2 | 0 | full parity |
| install-actionlint | 48 | 48 | 3 | 3 (shared) | full parity |
| install-shellcheck | 48 | 48 | 3 | 3 (shared) | full parity |
| install-hc | 28 | 28 | 2 | 3 (shared) | full parity |
| install-herdr | 35 | 35 | 2 | 3 (shared) | full parity |

The shared installer unit test runs each shell installer and the Go installer with stubbed `uname`, `curl`, `sha256sum`, `tar`, and `install` on every supported platform and one unsupported platform, and fails when their exit status, stderr (including the expected checksum), or download, extract, and install calls differ.
A second test requires both twins to exit with the status bash gives a freshly installed binary that cannot run on the host.
A third test sends `SIGINT` to each installer's process group mid-download and requires exit status 130 from both, the Go side 15 times per installer.

Existing suites that exercise these scripts, with the same result in default shell mode and with a scratch `config/go-pilot` listing the six tools:

| Suite | Passes |
| --- | --- |
| `tests/fm-agy-rules.test.sh` | 6 |
| `tests/fm-bearings-board.test.sh` | 18 |
| `tests/fm-install-herdr.test.sh` | 1 |
| `tests/fm-lint-workflows.test.sh` | 16 |
| `tests/fm-lint.test.sh` | 63 |
| `tests/fm-ci-workflow.test.sh` | 19 |
| `tests/fm-backend-hc-smoke.test.sh` | 6 |
| `tests/fm-go-pilot.test.sh` | 7 |

In the scratch Go mode these suites reached the Go binaries of `agy-rules`, `install-actionlint`, `install-shellcheck`, and `install-herdr`; the differential above is the proof for `decision-hold` and `install-hc`.
`tests/fm-backend-hc-appdetect-smoke.test.sh` stops at its fifth case in both modes with a worker-launch refusal from `bin/fm-spawn.sh`, which this batch does not change.
`tests/fm-captain-hold-lifecycle.test.sh` was not run on the porting host, because the host's process-kill guard refuses a suite that uses `pkill`.
`tests/fm-go-pilot.test.sh` checks that each of the six shell entry points hands off to Go and passes the caller's stdin through.

Known differences from the shell path, all on stderr with matching exit status and files:

- The installers' missing-destination usage line omits bash's script path and line number.
- When a freshly installed actionlint or ShellCheck cannot run on the host, bash's refusal line names no script path or line number.
- When the destination binary path is a directory, the installers name the failed launch as `permission denied` where bash says `is a directory`.
- A missing or unreadable `AGENTS.md` makes `agy-rules` report a different `awk` source line number.
- `decision-hold` words an unreadable decision file and a missing temporary directory with Go's operating system error text instead of `cat`'s and `mktemp`'s.

## Upstream sync check

The 2026-12-04 merge of upstream/main changed no shell script that has a Go port: of the ported and Go-routed scripts, only the comment in `bin/fm-env-lib.sh` differs from upstream, and `go/internal/envx` has no key list to update. The pane-park Go code calls `bin/fm-park.sh` only through `lease`, `triggers` and `resume`, whose contracts are unchanged. Scripts added by upstream appear below as shell.
The 2026-12-10 merge of upstream/main changed `bin/fm-control.sh`, `bin/fm-spawn.sh`, `bin/fm-watch.sh` and `bin/fm-wake-lib.sh`, the only changed scripts a Go package touches, and none of the entry points Go uses changed: `go/internal/hygiene` still calls only `fm_wake_append check disk-low`, `go/internal/panepark` still calls only `fm-control.sh <id> relaunch --note-file`, and `fm-claude-account-choice` is still invoked from `fm-spawn.sh` with the same arguments, so no Go change was needed.
Upstream's new harness (`abacusai`) and `bin/fm-progress-sweep.sh` have no Go twin; the local `pig` harness entries were kept alongside it in every harness list.

## `bin/` script inventory

| script | lines | executed or sourced | phase | Go status |
| --- | --- | --- | --- | --- |
| bin/fm-abacusai-exec.sh | 47 | executed | helper | shell |
| bin/fm-abacusai-lib.sh | 239 | sourced | library | shell |
| bin/fm-account-quota-lib.sh | 120 | sourced | library | shell |
| bin/fm-afk-contract.sh | 710 | executed | core-lifecycle | shell |
| bin/fm-afk-launch.sh | 1020 | executed | core-lifecycle | shell |
| bin/fm-afk-return.sh | 936 | executed | core-lifecycle | shell |
| bin/fm-afk-start.sh | 181 | executed | core-lifecycle | shell |
| bin/fm-agent-process-lib.sh | 138 | sourced | library | shell |
| bin/fm-agy-account-quota.sh | 68 | executed | helper | shell |
| bin/fm-agy-process-lib.sh | 32 | sourced | library | shell |
| bin/fm-agy-rewake.sh | 393 | executed | helper | shell |
| bin/fm-agy-rules.sh | 91 | executed | helper | ported (full parity) |
| bin/fm-agy-trust.sh | 259 | executed | helper | ported (full parity) |
| bin/fm-approval-failover.sh | 95 | executed | helper | shell |
| bin/fm-arm-pretool-check.sh | 219 | executed | helper | shell |
| bin/fm-ask-freshness.sh | 319 | executed | helper | shell |
| bin/fm-backend-hometag-lib.sh | 53 | sourced | library | shell |
| bin/fm-backend.sh | 1984 | executed | core-lifecycle | shell |
| bin/fm-backlog-handoff.sh | 1100 | executed | helper | shell |
| bin/fm-backlog-receive.sh | 188 | executed | helper | shell |
| bin/fm-backlog-transition-lib.sh | 1239 | sourced | library | shell |
| bin/fm-bearings-board.sh | 466 | executed | helper | shell |
| bin/fm-bearings-snapshot.sh | 770 | executed | later-ops | shell |
| bin/fm-bootstrap.sh | 1927 | executed | later-ops | shell |
| bin/fm-branch-outcome.sh | 907 | executed | helper | shell |
| bin/fm-branch-prompt.sh | 219 | executed | helper | ported (full parity) |
| bin/fm-branch-report.sh | 160 | executed | helper | shell |
| bin/fm-brief-heading-lib.sh | 95 | sourced | library | shell |
| bin/fm-brief.sh | 933 | executed | core-lifecycle | shell |
| bin/fm-browser-booking.sh | 271 | executed | helper | shell |
| bin/fm-busy-event.sh | 438 | executed | helper | shell |
| bin/fm-busy-lib.sh | 1383 | sourced | library | shell |
| bin/fm-capacity.sh | 1412 | executed | helper | shell |
| bin/fm-captain-hold.sh | 2493 | executed | later-ops | shell |
| bin/fm-cd-pretool-check.sh | 236 | executed | helper | shell |
| bin/fm-check-lib.sh | 74 | sourced | library | shell |
| bin/fm-check-register.sh | 42 | executed | helper | shell |
| bin/fm-check-unregister.sh | 52 | executed | helper | shell |
| bin/fm-ci-budget-warn.sh | 158 | executed | helper | ported (full parity) |
| bin/fm-classify-lib.sh | 3312 | sourced | library | shell |
| bin/fm-claude-account-quota.sh | 52 | executed | helper | shell |
| bin/fm-claude-stop-autoarm.sh | 822 | executed | later-ops | shell |
| bin/fm-claude-trust.sh | 638 | executed | helper | shell |
| bin/fm-colab-gpu.sh | 7 | executed | helper | direct-go |
| bin/fm-codex-account-quota.sh | 51 | executed | helper | shell |
| bin/fm-codex-stop-park.sh | 347 | executed | later-ops | shell |
| bin/fm-composer-lib.sh | 2714 | sourced | library | shell |
| bin/fm-config-inherit-lib.sh | 1468 | sourced | library | shell |
| bin/fm-config-push.sh | 264 | executed | helper | shell |
| bin/fm-contributions.sh | 1050 | executed | helper | shell |
| bin/fm-control-lib.sh | 705 | sourced | library | shell |
| bin/fm-control.sh | 1454 | executed | core-lifecycle | shell |
| bin/fm-cortex-plugin.sh | 66 | executed | later-ops | shell |
| bin/fm-credential-source-lib.sh | 139 | sourced | library | shell |
| bin/fm-crew-state.sh | 1715 | executed | later-ops | shell |
| bin/fm-cursor-lib.sh | 293 | sourced | library | shell |
| bin/fm-decision-api.sh | 216 | executed | helper | shell |
| bin/fm-decision-hold.sh | 250 | executed | helper | ported (full parity) |
| bin/fm-devin-config.sh | 77 | executed | helper | ported (full parity) |
| bin/fm-discord-front-desk-gate.sh | 38 | executed | helper | ported (full parity) |
| bin/fm-discord-poll.sh | 38 | executed | helper | shell |
| bin/fm-disk-limits-lib.sh | 32 | sourced | library | shell |
| bin/fm-deskpad-guard.sh | 109 | executed | helper | shell wrapper over Go core `go/cmd/fm-deskpad-guard` |
| bin/fm-dispatch-resolve.sh | 799 | executed | helper | shell |
| bin/fm-doc-audience-check.sh | 269 | executed | helper | shell |
| bin/fm-dod-lib.sh | 1292 | sourced | library | shell |
| bin/fm-ensure-agents-md.sh | 287 | executed | helper | ported (full parity) |
| bin/fm-env-cause.sh | 107 | executed | helper | ported (full parity) |
| bin/fm-env-lib.sh | 33 | sourced | library | pilot-only (sourced lib, not routed) |
| bin/fm-exclude-tools-lib.sh | 64 | sourced | library | shell |
| bin/fm-extension.sh | 16 | executed | helper | shell |
| bin/fm-external-review-lib.sh | 201 | sourced | library | shell |
| bin/fm-ff-lib.sh | 594 | sourced | library | shell |
| bin/fm-fleet-ledger.sh | 234 | executed | later-ops | shell |
| bin/fm-fleet-snapshot.sh | 2119 | executed | later-ops | shell |
| bin/fm-fleet-sync.sh | 585 | executed | later-ops | shell |
| bin/fm-fleet-ui.sh | 2424 | executed | later-ops | shell |
| bin/fm-fleet-view.sh | 96 | executed | later-ops | shell |
| bin/fm-forge-detect.sh | 83 | executed | helper | ported (full parity) |
| bin/fm-gate-refuse-lib.sh | 175 | sourced | library | shell |
| bin/fm-gemini-lib.sh | 107 | sourced | library | shell |
| bin/fm-git-push-guard.sh | 163 | executed | helper | shell |
| bin/fm-git-strip-ai-trailers.sh | 406 | executed | helper | ported (full parity) |
| bin/fm-go-pilot-build.sh | 14 | executed | helper | shell |
| bin/fm-go-pilot.sh | 51 | executed | helper | shell |
| bin/fm-guard.sh | 327 | executed | helper | shell |
| bin/fm-harness.sh | 747 | executed | helper | shell |
| bin/fm-hc-ci-cleanup.sh | 178 | executed | helper | shell |
| bin/fm-hc-lab.sh | 552 | executed | helper | shell |
| bin/fm-herdr-ci-cleanup.sh | 115 | executed | helper | shell |
| bin/fm-herdr-groups.sh | 540 | executed | helper | shell |
| bin/fm-herdr-lab.sh | 689 | executed | helper | shell |
| bin/fm-herdr-session-cleanup.sh | 337 | executed | later-ops | shell |
| bin/fm-hermes-hook.sh | 26 | executed | helper | shell |
| bin/fm-hermes-lib.sh | 207 | sourced | library | shell |
| bin/fm-hermes-process-lib.sh | 41 | sourced | library | shell |
| bin/fm-hold-reason-lib.sh | 78 | sourced | library | shell |
| bin/fm-home-seed.sh | 1023 | executed | helper | shell |
| bin/fm-home-summary-refresh.sh | 257 | executed | helper | shell |
| bin/fm-hook-host-lib.sh | 36 | sourced | library | shell |
| bin/fm-host-mirror.sh | 334 | executed | helper | shell |
| bin/fm-housekeeping.sh | 265 | executed | helper | ported (full parity) |
| bin/fm-heavy-slot.sh | 41 | executed | helper | direct-go (new, builds bin/go-pilot/heavy-slot on first use) |
| bin/fm-kill-guard.sh | 41 | executed | helper | direct-go (new, builds bin/go-pilot/kill-guard on first use) |
| bin/fm-image-gen.sh | 5 | executed | helper | direct-go (pre-existing) |
| bin/fm-inactive-reconcile.sh | 871 | executed | helper | shell |
| bin/fm-inbox.sh | 1197 | executed | later-ops | shell |
| bin/fm-install-actionlint.sh | 114 | executed | helper | ported (full parity) |
| bin/fm-install-hc.sh | 109 | executed | helper | ported (full parity) |
| bin/fm-install-herdr.sh | 117 | executed | helper | ported (full parity) |
| bin/fm-install-shellcheck.sh | 113 | executed | helper | ported (full parity) |
| bin/fm-install-treehouse.sh | 95 | executed | helper | shell |
| bin/fm-jev-mem-guard.sh | 7 | executed | helper | shell |
| bin/fm-jev-monitor-lib.sh | 565 | sourced | library | shell |
| bin/fm-jev-report.sh | 85 | executed | helper | shell |
| bin/fm-kimi-trust-lib.sh | 89 | sourced | library | shell |
| bin/fm-kimi-turnend-hook.sh | 276 | executed | later-ops | shell |
| bin/fm-lab-home.sh | 110 | executed | helper | shell |
| bin/fm-landed-lib.sh | 79 | sourced | library | shell |
| bin/fm-lane-vitals-lib.sh | 321 | sourced | library | shell |
| bin/fm-lavish-capture.sh | 42 | executed | helper | ported (full parity) |
| bin/fm-lavish-env-lib.sh | 60 | sourced | library | shell |
| bin/fm-lavish-health.sh | 42 | executed | helper | ported (full parity) |
| bin/fm-lavish-url.sh | 484 | executed | helper | shell |
| bin/fm-lean-launch-lib.sh | 79 | sourced | library | shell |
| bin/fm-lease-lib.sh | 333 | sourced | library | shell |
| bin/fm-lease.sh | 211 | executed | helper | shell |
| bin/fm-line-cap-lib.sh | 51 | sourced | library | pilot-only (sourced lib, not routed) |
| bin/fm-lint-workflows.sh | 158 | executed | helper | ported (full parity) |
| bin/fm-lint.sh | 1697 | executed | helper | shell |
| bin/fm-live-lab.sh | 897 | executed | helper | shell |
| bin/fm-lock-lib.sh | 104 | sourced | library | shell |
| bin/fm-lock.sh | 363 | executed | helper | shell |
| bin/fm-mail-check.sh | 432 | executed | later-ops | shell |
| bin/fm-mail.sh | 650 | executed | later-ops | shell |
| bin/fm-marker-lib.sh | 12 | sourced | library | shell |
| bin/fm-merge-authority-lib.sh | 192 | sourced | library | shell |
| bin/fm-merge-local.sh | 237 | executed | helper | shell |
| bin/fm-merge-outcome-lib.sh | 115 | sourced | library | shell |
| bin/fm-model-preflight.sh | 158 | executed | helper | ported (full parity) |
| bin/fm-nm-run-lib.sh | 716 | sourced | library | shell |
| bin/fm-omp-process-lib.sh | 36 | sourced | library | shell |
| bin/fm-omp-profile-lib.sh | 81 | sourced | library | shell |
| bin/fm-on.sh | 133 | executed | helper | shell |
| bin/fm-operational-input.sh | 435 | executed | helper | shell |
| bin/fm-osc7501.sh | 640 | executed | helper | shell |
| bin/fm-pane-park.sh | 125 | executed | later-ops | direct-go (glue only) |
| bin/fm-parent-channel-lib.sh | 197 | sourced | library | shell |
| bin/fm-park.sh | 995 | executed | later-ops | shell |
| bin/fm-path-lib.sh | 39 | sourced | library | pilot-only (sourced lib, not routed) |
| bin/fm-peek.sh | 46 | executed | helper | shell |
| bin/fm-pending-reply-lib.sh | 1787 | sourced | library | shell |
| bin/fm-pipeline-spend.sh | 298 | executed | helper | shell |
| bin/fm-polytoken-lib.sh | 506 | sourced | library | shell |
| bin/fm-pr-check.sh | 690 | executed | later-ops | shell |
| bin/fm-pr-follow.sh | 266 | executed | helper | shell |
| bin/fm-pr-health.sh | 626 | executed | later-ops | shell |
| bin/fm-pr-lib.sh | 1956 | sourced | library | shell |
| bin/fm-pr-merge.sh | 1971 | executed | later-ops | shell |
| bin/fm-pr-poll.sh | 573 | executed | later-ops | shell |
| bin/fm-pr-reviewers.sh | 105 | executed | later-ops | shell |
| bin/fm-pr-state.sh | 175 | executed | later-ops | shell |
| bin/fm-primary-boot.sh | 112 | executed | helper | shell |
| bin/fm-primary-scope-lib.sh | 43 | sourced | library | shell |
| bin/fm-procevent-lavish.sh | 1010 | executed | later-ops | shell |
| bin/fm-procevent-lib.sh | 1365 | sourced | library | shell |
| bin/fm-procevent-quota.sh | 328 | executed | later-ops | shell |
| bin/fm-procevent-remote-reply.sh | 884 | executed | later-ops | shell |
| bin/fm-procevent-when.sh | 638 | executed | later-ops | shell |
| bin/fm-procevent.sh | 2656 | executed | later-ops | shell |
| bin/fm-progress-sweep.sh | 339 | executed | helper | shell |
| bin/fm-project-capacity-lib.sh | 229 | sourced | library | shell |
| bin/fm-project-mode.sh | 333 | executed | helper | ported (full parity) |
| bin/fm-project-origin-lib.sh | 180 | sourced | library | shell |
| bin/fm-promote.sh | 544 | executed | later-ops | shell |
| bin/fm-public-followup-collect.sh | 125 | executed | later-ops | shell |
| bin/fm-public-followup-emit.sh | 419 | executed | later-ops | shell |
| bin/fm-public-followup-lib.sh | 599 | sourced | library | shell |
| bin/fm-public-followup.sh | 1681 | executed | later-ops | shell |
| bin/fm-push-transition-lib.sh | 188 | sourced | library | shell |
| bin/fm-quota-axi-lib.sh | 189 | sourced | library | shell |
| bin/fm-quota-choose.sh | 402 | executed | helper | shell |
| bin/fm-reboot-recovery.sh | 14 | executed | helper | go-native (exec wrapper) |
| bin/fm-record-export.sh | 84 | executed | helper | shell |
| bin/fm-record-hygiene-lib.sh | 117 | sourced | library | shell |
| bin/fm-remote-delta-read.sh | 231 | executed | later-ops | shell |
| bin/fm-remote-doctor.sh | 1447 | executed | later-ops | shell |
| bin/fm-remote-entrypoint.sh | 192 | executed | later-ops | shell |
| bin/fm-remote-file.sh | 234 | executed | later-ops | shell |
| bin/fm-remote-herdr-guard.sh | 135 | executed | later-ops | shell |
| bin/fm-remote-herdr-identity-lib.sh | 114 | sourced | library | shell |
| bin/fm-remote-herdr-owner-lib.sh | 176 | sourced | library | shell |
| bin/fm-remote-home-provision.sh | 283 | executed | later-ops | shell |
| bin/fm-remote-home-seed.sh | 272 | executed | later-ops | shell |
| bin/fm-remote-inherit-push.sh | 210 | executed | later-ops | shell |
| bin/fm-remote-inherit.sh | 239 | executed | later-ops | shell |
| bin/fm-remote-job-lib.sh | 1522 | sourced | library | shell |
| bin/fm-remote-job-reap-orphans.sh | 137 | executed | later-ops | shell |
| bin/fm-remote-job-worker.sh | 1352 | executed | later-ops | shell |
| bin/fm-remote-readiness-lib.sh | 81 | sourced | library | shell |
| bin/fm-remote-secondmate-control.sh | 575 | executed | core-lifecycle | shell |
| bin/fm-remote-secondmate-relaunch.sh | 96 | executed | later-ops | shell |
| bin/fm-review-check.sh | 126 | executed | helper | shell |
| bin/fm-review-diff.sh | 250 | executed | helper | shell |
| bin/fm-rex-marks.sh | 493 | executed | later-ops | shell |
| bin/fm-role-lib.sh | 544 | sourced | library | shell |
| bin/fm-role.sh | 82 | executed | helper | shell |
| bin/fm-secondmate-charter-lib.sh | 44 | sourced | library | shell |
| bin/fm-secondmate-liveness-lib.sh | 432 | sourced | library | shell |
| bin/fm-secondmate-nudge-lib.sh | 116 | sourced | library | shell |
| bin/fm-secondmate-parent-lib.sh | 70 | sourced | library | shell |
| bin/fm-secondmate-reconcile.sh | 588 | executed | later-ops | shell |
| bin/fm-secondmate-registry-lib.sh | 311 | sourced | library | shell |
| bin/fm-secondmate-report.sh | 149 | executed | later-ops | shell |
| bin/fm-secondmate-restart-lib.sh | 105 | sourced | library | shell |
| bin/fm-secondmate-restart.sh | 396 | executed | later-ops | shell |
| bin/fm-send.sh | 1475 | executed | core-lifecycle | shell |
| bin/fm-session-lock-lib.sh | 1148 | sourced | library | shell |
| bin/fm-session-start.sh | 1180 | executed | later-ops | shell |
| bin/fm-sessionstart-agy.sh | 48 | executed | later-ops | shell |
| bin/fm-sessionstart-cursor.sh | 40 | executed | later-ops | shell |
| bin/fm-sessionstart-nudge.sh | 57 | executed | later-ops | shell |
| bin/fm-sessionstart-run.sh | 155 | executed | later-ops | shell |
| bin/fm-slot-claim-lib.sh | 169 | sourced | library | shell |
| bin/fm-spawn.sh | 9061 | executed | core-lifecycle | shell |
| bin/fm-startup-growth-check.sh | 417 | executed | helper | shell |
| bin/fm-startup-memory-budget-lib.sh | 224 | sourced | library | shell |
| bin/fm-startup-memory-budget.sh | 94 | executed | helper | shell |
| bin/fm-startup-network.sh | 759 | executed | helper | shell |
| bin/fm-storage-policy.sh | 97 | executed | helper | ported (full parity) |
| bin/fm-stow-cascade.sh | 251 | executed | helper | shell |
| bin/fm-stow-guard.sh | 238 | executed | helper | shell |
| bin/fm-subagent-pretool-check.sh | 267 | executed | helper | shell |
| bin/fm-supervise-daemon.sh | 2374 | executed | later-ops | shell |
| bin/fm-supervision-engine-lib.sh | 460 | sourced | library | shell |
| bin/fm-supervision-handoff.sh | 225 | executed | later-ops | shell |
| bin/fm-supervision-host.sh | 1440 | executed | later-ops | shell |
| bin/fm-supervision-instructions.sh | 359 | executed | later-ops | shell |
| bin/fm-supervision-lib.sh | 113 | sourced | library | shell |
| bin/fm-supervisor-target-lib.sh | 149 | sourced | library | shell |
| bin/fm-t3-answer.sh | 50 | executed | helper | shell |
| bin/fm-t3code-codex-env.sh | 161 | executed | later-ops | shell |
| bin/fm-tangle-lib.sh | 53 | sourced | library | pilot-only (sourced lib, not routed) |
| bin/fm-task-inbox-lib.sh | 626 | sourced | library | shell |
| bin/fm-task-inbox-state-lib.sh | 33 | sourced | library | shell |
| bin/fm-tasks-axi-lib.sh | 262 | sourced | library | shell |
| bin/fm-tasks-axi.sh | 154 | executed | helper | shell |
| bin/fm-teardown.sh | 4426 | executed | core-lifecycle | shell |
| bin/fm-test-isolation-proof.sh | 599 | executed | helper | shell |
| bin/fm-test-linux.sh | 121 | executed | helper | shell |
| bin/fm-test-run.sh | 2709 | executed | helper | shell |
| bin/fm-test-tap-verify.sh | 133 | executed | helper | ported (full parity) |
| bin/fm-tcc-prompt.sh | 15 | executed | helper | go-native (exec wrapper) |
| bin/fm-timeout-lib.sh | 411 | sourced | library | shell |
| bin/fm-timing-lib.sh | 175 | sourced | library | shell |
| bin/fm-tmux-lib.sh | 398 | sourced | library | shell |
| bin/fm-tool-update-check.sh | 1025 | executed | helper | shell |
| bin/fm-trace-context-lib.sh | 227 | sourced | library | shell |
| bin/fm-transition-lib.sh | 171 | sourced | library | shell |
| bin/fm-turnend-guard-agy.sh | 269 | executed | later-ops | shell |
| bin/fm-turnend-guard-cursor.sh | 441 | executed | later-ops | shell |
| bin/fm-turnend-guard-grok.sh | 90 | executed | later-ops | shell |
| bin/fm-turnend-guard.sh | 584 | executed | later-ops | shell |
| bin/fm-typesafe-lib.sh | 175 | sourced | library | shell |
| bin/fm-update-go-check.sh | 132 | executed | helper | ported (full parity) |
| bin/fm-update.sh | 380 | executed | helper | shell |
| bin/fm-usage-warner.sh | 524 | executed | helper | shell |
| bin/fm-vendor-auth-probe.sh | 189 | executed | helper | shell |
| bin/fm-wake-drain.sh | 1136 | executed | core-lifecycle | shell |
| bin/fm-wake-grant.sh | 111 | executed | core-lifecycle | shell |
| bin/fm-wake-lib.sh | 3674 | sourced | library | shell |
| bin/fm-warm-compact-lib.sh | 146 | sourced | library | shell |
| bin/fm-watch-arm.sh | 945 | executed | core-lifecycle | shell |
| bin/fm-watch-checkpoint.sh | 222 | executed | core-lifecycle | shell |
| bin/fm-watch-key-lib.sh | 32 | sourced | library | shell |
| bin/fm-watch.sh | 5869 | executed | core-lifecycle | shell |
| bin/fm-worker-account-lib.sh | 629 | sourced | library | shell |
| bin/fm-x-dismiss.sh | 122 | executed | later-ops | shell |
| bin/fm-x-followup.sh | 326 | executed | later-ops | shell |
| bin/fm-x-lib.sh | 1121 | sourced | library | shell |
| bin/fm-x-link.sh | 234 | executed | later-ops | shell |
| bin/fm-x-poll.sh | 214 | executed | later-ops | shell |
| bin/fm-x-reply.sh | 408 | executed | later-ops | shell |
