# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

- Fix the windows companion window-flash: the schtasks keepalive task launched a console-subsystem exe in the interactive session, so EVERY scheduler retry of a dead daemon popped a fresh console window on the user's desktop (live-confirmed on win-build — "上次结果: -2147020576" every minute); the server binary is now windowsgui (build.sh `-H windowsgui`, PE subsystem=2 verified), async children get CREATE_NO_WINDOW, and the daemon logs to `<home>/.sandboxd-server/server.log` in-process (GUI subsystem has no stdout, schtasks /TR cannot redirect); real-machine e2e green: redeployed binary boots headless, logs, and the full companion exec_async → async_read round-trip returns 中文 output byte-clean [2026-12-17]

- Session cap goes notice-soft (AD-028 revised): reaching 4 concurrent live sessions no longer refuses shell_new — the threshold exists to make process-tree accumulation visible, not to block the (perfectly reasonable) parallel-sessions workflow; shell_new returns normally with SessionInfo.notice carrying the live count, existing session IDs, and reuse/remove guidance, plus an audit event for piggyback delivery; counting moved up to the orchestrator (o.sessions is the authoritative lifecycle registry, covers the ssh AND docker axes, terminated sessions excluded), retiring the backend-layer acquire/release machinery [2026-12-17]

- Wire the per-machine session cap into the real path: `openSession` (AD-028 acquire) existed since the thin-mode commit but `OpenSession` never called it — the cap never fired — and the counter had no release anywhere, so even wired it would have been a lifetime limit, not a concurrency bound; acquire/release now bracket every session (teardown releases exactly once, double-teardown safe), and the cap tests run against `OpenSession` itself (concurrent-hold fires, post-teardown open succeeds, double teardown frees one slot) [2026-12-17]

- Fix the orphaned-child zombie leak: a session ssh that dies on its own (network drop, remote restart) was never Wait()ed — OnDeath only emitted the audit event — so each dead connection generation lingers as a zombie under the server process forever; the death path now runs the session teardown (Kill is a no-op on a dead pid, Wait collects it), mirroring the Python predecessor's 54-zombies-over-87-days production leak; loopback pipeline tests probe-gate on the :39222 sshd so CI environments without it skip cleanly instead of failing [2026-12-17]

- Correct the native-exe encoding boundary: byte-level retest (raw object bytes via cmd redirection) shows git for Windows stores non-ASCII argv as clean UTF-8 on every channel — PS argv, cmd /c, CreateProcessW direct, and -F file all intact; the earlier corruption matrix was an artifact of reading back through the PowerShell string pipe, which decodes git's UTF-8 stdout with the GBK console codepage; §4.0.2 rewritten around the display-layer-only boundary with the BOM caveat for -F message files [2026-12-16]

- Harden windows shell encoding end-to-end: PowerShell frame and thin-mode exec stdin now carry non-ASCII commands as base64 rehydrated inside PowerShell (exact UTF-16 string regardless of the console codepage — the GBK stdin mojibake class is closed at the transport), thin exec stdout decodes through the four-level text detector instead of assuming raw bytes, and ASCII commands keep the direct form [2026-12-16]

- Fix README staleness: tool count 17 → 19 (async_list/async_read/async_kill shipped with the handle ledger), and the pkg/shell directory line now names the builtin search engine that D-46 installed instead of the removed rg→grep sweep (docs-only) [2026-12-16]

- Fix builtin file_search walker on real windows trees so NTFS junction loops never recurse the sweep, enumeration runs as a fixed 16-worker pool over a mutex queue after the channel-fed version deadlocked, and the per-request watchdog moves to 240s below the 300s ceiling for genuinely huge trees (D-46) [2026-12-08]


- Add builtin file_search engine carried by the companion server: a parallel walker with directory skips, binary sniffing, per-file caps, a global match budget, and the 300s ceiling replaces the rg-then-grep subprocess sweep on both axes, the orchestrator routes companion machines through the file.search RPC and the docker axis through a host-side walk over the translated workdir, and the rg command builders with their missing-tool hints are deleted (D-46/D-47) [2026-12-08]

- Change windows companion async wrapper to powershell-only: the server probes System32 powershell.exe instead of Git Bash sh, the exit-code contract moves to LASTEXITCODE writing the same exited/sig file vocabulary, the wrapper sets UTF-8 console encoding at start, and the fork arguments switch to the NoProfile NonInteractive ExecutionPolicy Bypass form (D-45) [2026-12-08]

- Add windows real-machine proof for unattended companion deployment: boot deploy installs the embedded server session-detached via schtasks and flips companion in 7s, the version-swap chain replaces a stale proto server with the conn.json pid kill, and killing the local ssh -W bridge mid-exec surfaces an honest disconnected state with recovery and an intact handle (D-42/D-43/D-44) [2026-12-08]

- Add unattended companion deployment with embedded dual-platform server binaries, boot scan plus lazy fallback, per-machine singleflight with attempt cap, a three-tier version-swap cleanup chain, and a companion_auto_deploy opt-out knob defaulting on (D-42/D-43/D-44/R-01) [2026-12-04]
- Add companion-axis output capture with async_kill disposal and retention sweep: server-side stdout/stderr persistence at fork with O_APPEND drain-for-life, file.tail RPC with procs containment whitelist and server-side max_bytes clamp, async_read returns real capture tail on both axes, async_kill strict grammar dispatch from docker TERM-KILL and companion job-tree kill down to typed refusals for shell and build ids with already_dead idempotence and not_found for unknown handles, mark-before-kill inside supervisor.Kill so every kill path keeps death events honest, age-based capture sweep with running-handle exemption and handshake-delivered retention knob, capture field on async_list rows (D-38, D-39, D-40, D-41, R-01) [2026-12-03]
- Fix e2e-found async defects: detached build context so builds survive tool-call return, shell death-hook wiring so piggyback delivers session death, audit verbs moved to the action slot so image_built/build_failed land, build rows excluded from exec-inspect boot reconcile with an image-tag watcher instead (R-01) [2026-12-01]
- Add async face unification design: async_list replaces process_wait point-lookup, async_read unifies async artifact reads with capture layer, container_build goes async with ledger handles, shell_list absorbed into status, session death awareness (D-33/D-34/D-35/D-36/D-37/R-01) [2026-11-30]
- Change companion transport to a loopback TCP listener with a kernel-assigned port bridged by native ssh -W, removing the nc helper dependency on every platform, and extend the daemon to windows/amd64 with Job Object kill-tree and a Git Bash wrapper shell, fixing a protocol hang where numeric JSON-RPC ids were rejected (D-31/D-32) [2026-11-27]
- Secure companion channel integrity — single-reader pump routing for disconnect recovery, concurrent-fork cap with terminal-row GC, idempotent-retry fork guard, server-side search deadline, argv option-injection closure (D-24/D-19/D-27/D-21) [2026-11-27]
- Secure companion channel integrity — process-table cap counts concurrent forks with terminal-row GC, idempotent retries never double-fork, file search bounded by a server-side deadline, rg/grep argv option-injection closed, and disconnect recovery routed through a single pump reader so reattach converges (D-24/D-19/D-27/D-21) [2026-11-27]

- Add companion exit wrapper so natural death records its own code via a per-handle exit file, an idle-retirement TTL gate that running handles veto, target-local file patch and search inside the daemon, a systemd user unit, and disconnect-injection coverage with sub-budget recovery (D-05/D-27) [2026-11-26]
- Add sandboxd-server companion stack — protocol package with fail-closed token handshake and 32MB framing, lifecycle pkg with atomic conn files and owner-socket isolation, daemon binary with exec_async/wait/kill/sessions.list/file.read/file.write plus events push, supervisor with disk-backed table and honest tri-state terminal resolution, client with ssh bridge and mode flip, L5 reattach via boot reconcile (D-01/D-02/D-05/D-06/D-19/D-24) [2026-11-26]
- Add docker async tri-state ledger with /proc starttime identity against pid reuse and exit-code wrapper so death hooks carry terminal states never fabricated (D-05/D-21) [2026-11-26]
- Add T2: machine mode enum thin/companion/degraded wired into status with agent-neutral wording per D-01/D-29 (R-01) [2026-11-26]
- Add T1: pkg/file semantic library extracted as the one implementation for all transports, docker file ops dual-track per D-09/D-10, durable flag per D-11, binary refusal per D-08, container_stopped per D-22, search timeout ceiling per D-27 (R-01) [2026-11-26]

<!-- New entries accumulate under [Unreleased] and are promoted into a version
     section at release time. For earlier history, see `git log` and the sealed
     `.changes.md` archive. -->
