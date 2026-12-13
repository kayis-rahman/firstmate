# /bearings (headless claude, disposable lab home, real fleet paths blocked by sandbox-exec)
**Captain's Call**
- Captain, there are no recorded decisions, but I can't confirm nothing needs you: the one known contribution hasn't been checked yet (0 of 1 checked; 1 is waiting on the fleet).

**Recently Landed**
- Landed demo thing: https://github.com/acme/demo/pull/7

**Underway**
- Nothing is underway.

**Charted Next**
- Write the demo docs: queued, with nothing blocking it and no start date.
- Jev quota guard: paused for low quota, 5-hour 5% left, weekly 93% left (read 2026-12-13T10:55:06Z), today's share used 0% of 13.3%, last state change 2026-12-13T10:55:06Z

Two things to know about this read:
- **It came from a test home, not your main fleet.** The environment pointed it at a temporary lab home (`/fm-lab.FYiuvw`). That fits the demo-looking entries above.
- **The startup check didn't run.** You didn't approve the start-of-session check, so I stayed read-only and changed nothing.

To see your real fleet, run this from your normal home. Add "include PRs" if you also want live PR status.
