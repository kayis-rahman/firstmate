# Discord relay (Go, off by default)

`fm-discord-relay` is a deterministic Discord relay for one captain and one channel.
It makes no language-model calls: it authorizes the sender, captures messages into [`bin/fm-inbox.sh`](../bin/fm-inbox.sh), adds seen and acknowledged reactions, posts threaded answers, alerts when firstmate needs the captain and collects routine fleet events into a quiet digest.
It is a separate private tool beside the current bridge in [discord-voice-relay.md](discord-voice-relay.md); building it changes nothing about that bridge.
Nothing in this repository installs a LaunchAgent for it or starts it automatically.
[Background service with a private home](#background-service-with-a-private-home) covers running it under launchd when the firstmate home is in a protected folder.

The Go relay does not handle voice notes, reaction polls, slash commands, the away-mode webhook, or the front-desk secondmate.
Buttons and select menus, and replacing the front-desk mate, are follow-ups.

## What it does

| Stage | Behaviour |
| --- | --- |
| Capture | Polls the configured channel over the Discord REST API. Only messages whose author id equals `owner_id` in `channel_id` are accepted; bots, other users and other channels are ignored. |
| Enqueue | Runs `fm-inbox.sh note --request-id discord-<messageId> --json`. The request id makes a retry or replay return the original note. The message is stored durably before the read cursor advances, and retried every pass until the inbox accepts and announces it. |
| Seen | The relay adds a 👀 reaction after it saves the capture, even if inbox enqueue or wake fails. |
| Acknowledged | The relay adds a ✅ reaction only after `fm-inbox.sh receipts --all-handled` reports the note handled. Both reactions are idempotent and recorded in `state.json` only after Discord accepts them. |
| Answers | Reads `fm-inbox.sh receipts --all-replies` and posts native threaded replies to captured messages that have none yet; it keeps no read cursor, so restarted reply numbering cannot hide an answer. A reply still failing after five minutes is reported once as a firstmate inbox note, not on Discord. A stable nonce deduplicates retries within Discord’s short nonce window; a later retry after an ambiguous send can duplicate the reply. If the parent is missing, that answer stays queued and the error is logged; other mapped answers can still post. No standalone answer is posted. |
| Urgent alerts | Event kinds `decision`, `review-ready`, `login`, and `blocker` are urgent. They are posted immediately and can push with the notification setup below. They post silently if the most recent observed captain message was within the last two minutes. On first start, alerts wait for the baseline to be saved. With a saved cursor, an incomplete inbound pass does not delay an alert; it can still push if recent owner activity has not been observed. |
| Reminder | An alert without a later captain text reply referencing that alert gets a threaded “Still waiting on you” reminder after `reminder_minutes` (default one), repeated at that gap up to `max_reminders` times. Other owner chat only counts as presence. Recent owner activity or an incomplete inbound pass holds the reminder without canceling it. Rejected sends remain eligible; the relay records completion only after Discord accepts the reminder. |
| Digest | Events of kind `routine` are never pushed one by one. Once the oldest unsent one is `digest_minutes` old (default 10), one silent message lists them, one line per task with its latest update and a count of earlier ones. Nothing is sent when nothing is waiting. Updates that do not fit in one message wait for the next. |
| Secrets | Mentions are disabled on all posts except [away alerts](#away-alerts), which may mention only the owner. All posts have a fixed length cap and best-effort credential redaction. Do not send sensitive text or rely on the filter to make it safe. |

On first start the relay baselines at the newest message without replaying history. Recent owner messages seen on the first page, including messages without text, count as presence but are not replayed into the inbox. A full baseline page may hide recent activity, so reminders wait two minutes after the baseline is saved and require a successful inbound pass. This in-memory hold does not delay alerts. A restart within about two minutes of a first start with a full baseline page loses the hold and may allow one early reminder.

## Configuration

See [Go Discord relay configuration](configuration.md#go-discord-relay) for the schema, operational home, and bot token.

Shadow testing uses a separate channel and bot token from the live bridge unless the captain allows the live ones; a second relay on the live channel then also captures the captain's messages into its own inbox, so give it a throwaway inbox home and its own `state_dir`. The relay channel must be captain-only and private in both shadow and live environments; the sender check does not restrict who can read posts.
`state_dir` holds `state.json` (mode 0600, atomically replaced), `relay.lock` and `events/`. The lock prevents a second relay using the same state directory, not another reader of the channel. The relay binds the state to its channel, owner, and inbox home and refuses mismatches.
Relay state and the event spool can contain captain messages and alert text, so keep the directory private.

## Commands

```sh
# From the repository root:
bin/fm-go-pilot-build.sh
bin/go-pilot/discord-relay run
bin/go-pilot/discord-relay emit -kind blocker -id blocker-001 "short text"
```

## Background service with a private home

macOS privacy protection can refuse a launchd-started process any access to `~/Documents`.
When the firstmate home is there, run the relay, and any other Discord loop that calls the inbox, from a private home outside it, with `fm-discord-pump` carrying their inbox calls across.
The pump runs from the captain's session, which can reach the home; the background loops never do.

| Command | Use |
| --- | --- |
| `bin/go-pilot/discord-pump sync -home H -dir D` | Installs or refreshes the private home `D` once. |
| `bin/go-pilot/discord-pump start -home H -dir D` | Starts a detached pump when none serves `D`, then checks that it can read the inbox. Prints nothing on success, so a watcher check script can call it. |
| `bin/go-pilot/discord-pump run -home H -dir D` | Serves in the foreground; `start` uses it. |
| `D/bin/go-pilot/discord-pump relay -dir D` | Becomes the text relay installed in `D`; the relay's LaunchAgent runs it. |
| `D/bin/go-pilot/discord-pump voice -dir D` | Becomes the [voice bridge](discord-voice-relay.md) with `FM_HOME=D`; its LaunchAgent runs it. |
| `bin/go-pilot/discord-pump live -dir D` | Prints one line, with the `launchctl kickstart` command, for each of the two loops that has no process. Prints nothing when both run. |
| `D/bin/fm-inbox.sh ...` | The generated stand-in the background loops call. |

- **Install and updates:** `sync`, and the running pump every 30 seconds, copy `bin/go-pilot/discord-relay`, `bin/go-pilot/discord-pump` and the home's `config/discord-relay.json` into `D` and write the stand-in, replacing a file atomically only when it differs.
  After `bin/fm-go-pilot-build.sh`, the installed relay notices its replaced executable and exits for its supervisor to start the new build, and the pump re-executes itself.
  A changed config is copied too, and the relay reads it at its next restart.
- **LaunchAgents:** each one lists the installed binary and its arguments in `ProgramArguments`, restarts it with `KeepAlive`, and sets `HOME`, `PATH` and the log file in the plist; the voice agent also sets `HF_HOME`.
  Neither needs a shell launcher.
- **Running the relay:** `relay` reads `DISCORD_BOT_TOKEN` from `$HOME/.firstmate-discord/discord-bot.env`, passes it only in the relay's environment as `FM_DISCORD_RELAY_TOKEN`, sets `FM_HOME=D`, drops the inbox path overrides and sets umask 077.
  `emit` uses `D/bin/go-pilot/discord-relay` with `FM_HOME=D`.
  The state directory must be outside the protected folder, and its `inbox_home` scope is then `D`, so existing state needs that one field changed while the relay is stopped.
- **Calls that cross:** only `note` for a `discord-<messageId>` or `discord-unsent-<noteId>` request id and `receipts`.
  Their output and exit code are the real wrapper's, so capture, deduplication and replies behave as with a direct call.
  Requests and answers are private files under `D/pump/`, and `D` is mode 0700.
  The stand-in is a single shell `exec` of the installed binary because the voice bridge runs that path with `bash`.
- **Status events:** the pump also reads the home's status records for the relay (see [Firstmate status events](#firstmate-status-events)), so they wait while it is down.
- **Pump down:** calls fail at once, including after a reboot until the check first runs.
  The relay keeps polling Discord, adds 👀, holds captures in `state.json` and retries them in order; replies and ✅ marks wait.
- **Check scripts:** the watcher runs only `state/<id>.check.sh` files with `bash`, so register two files that each hold one line: `exec H/bin/go-pilot/discord-pump start -home H -dir D 2>&1` and `exec H/bin/go-pilot/discord-pump live -dir D 2>&1`.
  The redirect makes a missing or failing binary reach the check's output.
  The first restarts a dead pump at the next check interval and reports a pump that cannot start or cannot read the inbox, with details in `D/pump/pump.log`.
  The pump runs in its own session, so closing the pane or ending the check does not stop it.

The pump relies on a process started from the captain's session keeping that session's folder access after it detaches.
Confirm that on the target machine before relying on it, by closing the terminal that ran `start` and running `D/bin/fm-inbox.sh receipts` again from another.

## Firstmate status events

With `status_events: true` in the [configuration](configuration.md#go-discord-relay), the relay is fed from the durable status records, `state/<task>.status` in the firstmate home, so nothing depends on a hook firing.

| Status line | Relay event |
| --- | --- |
| `needs-decision` | `decision`, or `login` when it asks for a login or credential |
| `blocked` | `blocker`, or `login` when it asks for a login or credential |
| `done` naming a pull or merge request URL | `review-ready` |
| any other status line | `routine`, for the digest |
| `resolved` | also `routine`; it cancels the reminder of that task's alert with the same key, and drops the alert if it was not sent yet |

The `login` choice is a keyword match on the line's text.
Text is redacted before it is shortened and queued, but the filter only knows common credential shapes.
Reading the home is done by whichever process can reach it: the [pump](#background-service-with-a-private-home) every five seconds for a private home, otherwise `run` itself.
The position in each file is kept in `producer.json` in `state_dir` and moves only after the events are queued, so lines written while either process was stopped are sent when it returns.
The first enabled pass records where each file ends and sends no history, and so does the first pass after turning `status_events` off and on again.
A status file removed before it is read, such as by task cleanup while the pump is down, is not recovered.

## Away alerts

With `away_alerts: true`, the relay is fed from the status records while the home records the away posture, with no need for `status_events`.
Only `decision`, `login`, `blocker` and `review-ready` events and `resolved` lines are fed, so what the away session or return brief would list as waiting on the captain reaches Discord and routine progress does not.
Each alert and reminder starts with a mention of `owner_id` so a phone notifies, unless the captain was just active in the channel and the post is silent; the bot may mention only that one user.
Entering the posture records where each status file ends, so nothing older is replayed, and leaving it (or entering quiet mode) stops the feed.
Setting `status_events` as well keeps the digest and the routine events as before.
`bin/fm-afk-contract.sh` reads the config at entry and announces Discord reach.

## Event hooks

Use `emit` to queue events by hand. The private, scope-checked `events/` directory is the producer trust boundary; grant write access only to trusted producers. First start the relay to bind the state directory; `emit` refuses an unbound directory or a mismatch in channel, owner, or inbox home. Once bound, `emit` can queue events whether or not the reader is running. Spool filenames are the lowercase hex encoding of the exact occurrence ID followed by `.json`.
The relay stores events durably before delivery and deduplicates by occurrence ID.
Use an explicit occurrence ID, reusing it only when retrying the same occurrence.
Alerts, reminders and digests are delivered at least once: a crash after Discord accepts the post but before local state is saved can duplicate it. If the relay crashes before saving an alert’s Discord ID, a reply to that visible copy is still captured, but may not match the retried alert, so a reminder may follow.
`status_events` is off unless set, and enabling it in a live home needs the captain's word.

## Shadow test, cutover and rollback

For both shadow and live use, set the captain’s Discord notification setting for the relay channel to **All Messages**, leave the channel unmuted, and enable push notifications on the receiving device. Only with `away_alerts` do alerts and reminders also mention the owner.

Stop the relay before changing the bot’s channel permissions. Losing **Read Message History** can look like an empty channel at baseline or no new messages during polling. Restore the required permissions before restarting.

Shadow test (needs the captain's word; nothing here is done by the build):

1. Use a separate captain-only test channel and bot token, or the live ones with the captain's word. Before baselining a guild text channel, enable **Message Content Intent** for the bot in the Discord Developer Portal (and obtain approval if Discord requires it). Before baselining, grant the bot **View Channel**, **Read Message History**, **Send Messages**, and **Add Reactions** in the shadow channel. Export the shadow token as `FM_DISCORD_RELAY_TOKEN` and set `FM_HOME` to an existing throwaway inbox home, not the live home. Write a config with `enabled: true`, the shadow channel and a fresh shadow `state_dir`. Before running the inbox commands manually, unset the overrides listed in the [configuration reference](configuration.md#go-discord-relay) so they use the same home paths as the relay.
2. Start `bin/go-pilot/discord-relay run` under supervision.
   After the initial baseline is saved, send an ordinary captain message that does not mention the bot.
   On a subsequent poll, confirm it gets 👀 and appears in `bin/fm-inbox.sh list` with the same `FM_HOME`, or in `bin/fm-inbox.sh receipts --all-handled` if already handled.
3. Use `bin/fm-inbox.sh reply <note-id> "test answer"` and check that the answer appears in the thread. Use `bin/fm-inbox.sh drain --ack <note-id>` and check for ✅.
4. With the relay still running, wait two quiet minutes, then emit a decision with an explicit occurrence ID from another shell using the same `FM_HOME`. Check for one push and a reminder after about a minute if unanswered.

Cutover requires the captain’s approval of the shadow results, live producer wiring, and voice-note interruption. Stopping the old watcher also stops voice-note handling until that watcher is restored.

1. Before stopping the old watcher, set `FM_DISCORD_RELAY_TOKEN` to the live bot token in the relay supervisor’s environment. Verify the live bot has **View Channel**, **Read Message History**, **Send Messages**, and **Add Reactions** in the live channel, and **Message Content Intent** for guild text. Pause normal captain text submissions before stopping the old watcher. Answer its outstanding notes and confirm the watcher delivered the replies, or hand each note off explicitly with an agreed way to deliver its answer. The Go relay does not inherit the old watcher’s reply mappings.
2. Stop the old message watcher (`launchctl bootout gui/$(id -u)/com.firstmate.discord-watcher`) so no two readers capture the same messages. Keep the existing reaction poll handling running: cast a test vote after stopping the watcher and confirm it is counted. If it fails, restart the old watcher and stop the cutover.
3. Set the relay config to the live captain-only channel and select the live inbox home. Always use a fresh live `state_dir`; never reuse shadow state. Start `bin/go-pilot/discord-relay run` under supervision at cutover; its first pass establishes the live baseline. History at or before the baseline is not replayed.
4. Confirm the initial cursor is saved in the new `state.json`, then send a fresh, ordinary captain text message that does not mention the bot. Confirm it gets 👀 and appears in `bin/fm-inbox.sh list` for the live `FM_HOME`. If either check fails, keep normal submissions paused and fix the setup or roll back. Reconcile any captain messages sent between the old watcher stopping and that baseline (resend any that did not reach the inbox), then resume normal submissions. Monitor the relay log for errors.

Rollback:

1. Stop or redirect all live producers away from the Go relay, and wait for any in-flight emits to finish before taking inventory.
   With the config still enabled, `emit` can succeed even when the relay is stopped; that only queues the alert.
2. Before stopping the Go relay, check for unsent alerts in `events/` and in `state.json` (events with `posted: false`). Record pending alerts for reconciliation; the old watcher does not drain the Go alert queue.
3. Disable automatic restarts, send `SIGTERM` to the Go relay, and confirm it has exited. An in-progress pass can keep running after the signal. Only then check the captain-only channel again and post any still-needed alert by hand if it was not delivered.
4. Restart the old watcher: `launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.firstmate.discord-watcher.plist`.
5. Successfully enqueued messages are already in the Firstmate inbox. Captures not yet enqueued may exist only in relay state; keep that directory and reconcile those messages before deleting it. Messages sent while neither ran are picked up by the old bridge according to its own cursor. The old watcher may also repost an answer already delivered by the Go relay because it uses a separate reply cursor.
Keep `state_dir` for diagnosis; delete it only to force a fresh baseline.

## Failure behaviour

| Failure | Result |
| --- | --- |
| Inbox script fails or is mid-restart | The message stays pending in `state.json` and is retried every pass, in order. |
| Wake not announced (`fm-inbox.sh` exit 3) | The saved note is retried with the same request id until announced. |
| Discord down, 429 or 5xx | The pass logs the error (token redacted) and tries again at the next poll; cursors only advance after durable handling. |
| Process crash | A restart reloads `state.json` and resumes every unfinished stage. |
| Corrupt `state.json` | The relay refuses to start and says so; restore a copy rather than guessing. |
| Two relays using the same state directory | The second cannot acquire that directory’s lock. |
| Executable replaced by a new build | The relay exits after the current pass for its supervisor to restart it. |

Known limits: presence is inferred only from the captain's own messages (a silent captain who is looking at the channel looks absent); Discord rate limits are handled by retrying at the next poll, not by honouring `Retry-After`.

## Verification

From the `go/` directory, run `go test ./internal/discordrelay/ ./cmd/fm-discord-relay/ ./internal/discordpump/ ./cmd/fm-discord-pump/` for the relay, pump and CLI tests.
The relay tests use a fake Discord HTTP server and a stub inbox command, not a live Discord channel.
The pump's end-to-end test uses the built binaries and the real inbox wrapper with a fake Discord transport, and on macOS repeats the private-home calls with the firstmate home denied by `sandbox-exec`.
The launcher and live-check test runs the built binary against stand-in loop processes and does not load a LaunchAgent.
The shadow procedure above is the live verification entry point.
