# Spec — Unattended Companion Deployment + Transport-Level Disconnect Injection

> Task: unattended companion deployment (Lv2)
> Requirement R-01: daemon self-deploys sandboxd-server over the existing ssh channel
> (absent/stale/version-mismatch auto-deploy), superseding the semi-auto trust default;
> installs still land audit rows; plus transport-level disconnect injection closing the
> T4 legacy truth.

## 0. Ruling context (user decision, recorded)

Feature priority outranks the trust model for this project phase: the platform is
designed unattended-first. The previous default (human approves one hash, then usage
is free; no pin = install channel closed) made every first deploy and every upgrade a
manual step. This spec replaces that default with daemon-driven deployment while
keeping the evidence trail (audit rows) so a future trust model can be backfilled
from recorded facts.

Privilege honesty: auto-deploy adds NO new capability. The ssh key that thin mode
already uses grants arbitrary command execution on the target machine; installing a
binary over that same channel is not an escalation. What it does change is who decides
WHICH binary runs: previously a human, now the daemon. That trade is the user's ruling.

## 1. Goal

One command deploys the platform: `sandboxd --config ...` starts, boot scan finds
machines whose companion is absent/stale/corrupt, deploys the embedded server binary,
starts it session-detached, and the machine flips to companion mode — no human scp,
no manual hash pinning, no start-command paste. Version upgrades follow the same path
on later daemon boots (embed a new binary → old server gets swapped).

## 2. Decisions

### D-42: unattended deployment replaces the semi-auto trust default (supersedes)

| Option | Premise | Pros | Cons |
|:--|:--|:--|:--|
| daemon self-deploy, embedded binaries (chosen) | feature-first ruling | one-command platform; no missing-binary failure class; upgrades = rebuild daemon | binary-in-daemon grows it ~10MB; overwrite-the-running-binary hazard (handled, C-18) |
| keep human-pinned deploys | maximal trust discipline | human owns every binary | every deploy/upgrade is a manual step; friction compounds across machines |
| config-declared binary paths | small daemon | no embed size cost | deploy depends on daemon host having the files; path misconfig = deploy dead |

why-not: "keep human-pinned deploys" — feature priority ruling makes first-use
friction the thing to remove; "config-declared binary paths" — moves the missing-
binary failure from compile time to runtime config, the worst place for it.

### D-43: version-swap cleanup chain

| Option | Premise | Pros | Cons |
|:--|:--|:--|:--|
| shutdown RPC → conn.json pid kill → user-scoped kill (chosen) | chain from graceful to forced | healthy case stays graceful; corrupt-discovery orphans still cleaned | last tier is coarse (documented user-scope only) |
| graceful RPC only | simplest | never forceful | conn.json corrupt + live process = new server can never bind; typed dead-end |

why-not: "graceful RPC only" — the corrupt-orphan case is exactly when unattended
must not dead-end; last tier stays inside the ssh user's own process namespace.

### D-44: transport-level disconnect injection (T4 oracle without iptables)

| Option | Premise | Pros | Cons |
|:--|:--|:--|:--|
| kill the local ssh -W bridge (chosen) | the bridge IS the transport | pure blackhole: remote server + process tree stay alive; no root needed | test-side only (finds bridge by cmdline pattern) |
| iptables DROP | classic netem | precise | needs root/CAP_NET_ADMIN — unavailable in this environment |
| kill companion server | strongest fault | easy | couples two faults: conn loss AND process death — not the T4 truth |

why-not: "kill companion server" — T4's distinct semantics is conn-black-with-live-
process; killing the server erases the very difference the truth asserts.

## 3. Architecture

### 3.1 Binary embedding

`cmd/sandboxd/assets.go`: `//go:embed assets/sandboxd-server-linux assets/sandboxd-server-windows`
built in the Makefile/build step from `cmd/sandboxd-server` output (GOOS matrix
linux/amd64 + windows/amd64). Embedded bytes carry their sha256 computed at daemon
build time (built into a small struct) so the daemon never re-hashes 5MB at deploy.

### 3.2 Deployer (new: `internal/deploy` or extension of bootstrap flow)

Per machine, singleflight (one deploy in flight; concurrent requesters wait or see
progress), states: `idle → checking → uploading → verifying → starting → active |
failed(reason)`.

1. Classify (existing `bootstrap.ClassifyFrom`): probe socket via ssh exec; classify
   absent/stale/corrupt/active. Active + version match → done.
2. Version check (new): ping reply carries `proto_version`; daemon compares to its
   own `companion.ProtoVersion`. Mismatch → stale.
3. Cleanup for swap (D-43 chain): try `shutdown` RPC through the live channel; if
   unreachable, read conn.json pid → `kill <pid>`; if no pid, user-scoped
   `pkill -u $USER -f sandboxd-server` (linux) / `taskkill /IM sandboxd-server.exe /F`
   (windows, documented scope caveat). Wait ≤3s for port release.
4. Upload (C-18): write to `<install_dir>/.staging-sandboxd-server` via SFTP, then
   remote `mv` (atomic rename; never truncate a live binary).
5. Verify (C-17): remote `sha256sum` (linux) / PowerShell Get-FileHash (windows) —
   must equal the embedded hash. Mismatch → retry upload once, then typed failure.
6. Start: linux `nohup ... &` via ssh exec; windows `schtasks /Create+ /Run` session-
   detached (this session's verified lesson; flag is `-owner_id`). Then probe loop
   (≤30s) until ping ok + version match.
7. Audit (C-20): one row per action — trigger=boot|lazy|upgrade, machine, sha256,
   actor=daemon, outcome.
8. Failure policy: exponential backoff (30s→2m→5m), per-boot attempt cap (3), then
   honest parked state in status (`deploy: failed(<reason>)`); lazy path re-arms on
   next demand. Never blocks blocking-only usage.

### 3.3 Trigger points

- Boot: after machine connect, background scan per machine (no boot delay).
- Lazy: async exec on a machine whose companion is absent/stale → deployer runs
  first, call retried once after success (deferred while running handles exist on
  that machine, C-19).
- Config opt-out per machine: `companion_auto_deploy: false` skips the deployer for
  that machine (status still reports the classification honestly).

### 3.4 Transport injection (D-44, test-side)

e2e utility: `pkill -f "ssh .*/tmp/opencode/.* -W 127.0.0.1:<port>"` style cmdline
match on the local bridge process. No production code change. Asserts: in-flight
async exec error names the handle; machine status disconnected ≤15s; reconnect
budget <5s (S6 parity); handle waitable after recovery.

## 4. Hard constraints

- C-16: deploy rides ONLY the target machine's own ssh channel. No hub-to-spoke
  distribution, no reuse of one machine's channel to reach another.
- C-17: remote-side hash verification before start; mismatch = one re-upload then
  typed failure. Local hash alone is not trust.
- C-18: upload to staging name + atomic rename. Never write into a path a live
  process may be executing (truncate-while-running hazard).
- C-19: lazy upgrade defers while that machine has running async handles (swap
  would orphan them); boot-time swap proceeds (boot implies no live daemon state).
- C-20: every install action lands an audit row: trigger, machine, sha256,
  actor=daemon, outcome. The evidence trail is the future trust backfill.

## 5. Observable truths

- T-1 boot deploy (absent): fresh machine path, no server → daemon boots → server
  installed+started → mode companion ≤60s; audit row exists (trigger=boot).
- T-2 version swap (stale): machine running an OLD server build → daemon boots →
  old server gracefully replaced → ping reports current proto_version; no orphan
  process; audit row (trigger=upgrade).
- T-3 corrupt-orphan recovery: conn.json hand-corrupted + old server live → daemon
  recovers via cleanup chain → new server up, conn.json refreshed 0600.
- T-4 transport injection: kill local ssh -W bridge mid-async-exec → error carries
  handle_id; status disconnected ≤15s; reconnect <5s; handle waitable with honest
  terminal state.
- T-5 lazy fallback + cap: boot deploy forcibly failed (simulated) → first async
  exec triggers deploy then succeeds; after attempt cap, status parks honest
  failed(reason) with no retry storm.
- T-6 opt-out: machine with auto_deploy=false is never touched; status reports
  thin and deployer idle.

## 6. Red team (3 rounds, dispositions inline)

| # | Round | Finding | Disposition |
|---|---|---|---|
| RT-1 | 1 misuse | compromised daemon = binary persistence on every ssh-reachable machine | [Accepted-by-ruling] this IS the feature; scope limited by C-16 (own channel only, no lateral), attempt cap, audit rows (C-20) keep every overwrite attributable |
| RT-2 | 1 misuse | deploy trigger storm: N machines × retry loops starve the ssh channel | [Handled] per-machine singleflight + boot-scan serialized per machine + backoff/cap (§3.2.8) |
| RT-3 | 1 edge | uploaded bytes differ from local hash (truncated SFTP) → server crashes at start or worse | [Handled] C-17 remote verify; mismatch re-uploads once then typed fail |
| RT-4 | 2 edge | SFTP write into the live binary path truncates a running executable (linux ETXTBSY evasion) | [Handled] C-18 staging+rename |
| RT-5 | 2 edge | windows `taskkill /IM` kills ALL user's server instances across owner_ids (breaches the per-owner install-dir isolation in the last tier) | [Accepted+doc] last tier only fires when pid unknown; owner isolation is primary via per-owner install dirs; caveat documented in code + spec |
| RT-6 | 3 completeness | swap while async handles running orphans them (server death reaps to exit_unknown) | [Handled] C-19 lazy defers; boot swap is the sanctioned window; rows resolve honestly via existing reaper |
| RT-7 | 3 completeness | remote disk full / permission drift → upload or start fails forever | [Handled] typed failure parked in status (§3.2.8), cap stops storms; no silent loop |
| RT-8 | 3 misuse | version check trusts ping's self-reported proto_version | [Accepted] version skew is an availability concern not a security one post-D-42; hash verify (C-17) is the integrity check |

## 7. Non-goals (this task)

- Signature-based verification (replaces hash pinning in a future trust model)
- Multi-machine fan-out deploy from one ssh hop (C-16 forbids)
- Companion auto-UNinstall / TTL changes (existing TTL untouched)
- Rollback of a bad deploy (redeploy current embedded build is the recovery)
