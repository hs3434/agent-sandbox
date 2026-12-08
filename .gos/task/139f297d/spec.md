# Spec — Windows companion async shell: PowerShell default

> Task: win companion async wrapper shell overhaul (Lv2)
> Requirement R-01: the windows companion server's async wrapper must run on
> every bare windows Server host — Git Bash is an installed extra, not an
> OS component; PowerShell 5.1 ships with every windows since 7.

## 1. Problem

`shellFor()` (cmd/sandboxd-server/proc_windows.go) probes exactly two Git
Bash paths and answers `unsupported_typed` when absent. On a bare windows
box every `shell_exec async` through the companion axis dies before fork.
The blocking channel is already PowerShell (pkg/remote stdin-script); only
the async wrapper depends on an installed POSIX shell.

## 2. Decisions

### D-45: wrapper shell = powershell.exe only (Git Bash path silenced)

> User ruling 2026-12-08: the Git Bash path is silenced — powershell-only, chosen.
| Option | Premise | Pros | Cons |
|:--|:--|:--|:--|
| powershell-only | bare-OS guarantee | every windows host runs async; one wrapper dialect; Git Bash dependency (the defect) deleted, not demoted | proven POSIX path on hosts that have Git Bash goes unused |
| gitbash-first | keeps the proven POSIX path | historical behavior unchanged on the current host | the defect survives as the default: an installed extra stays load-bearing; two dialects to keep honest |
| wsl-bash | one POSIX dialect | no quoting rewrite | WSL is an optional component — same bare-OS failure class |
| cmd-wrapper | cmd.exe everywhere | no shell probing | no honest exit-code contract, no encoding control, tokenization traps |

why-not: gitbash-first — keeps the defect as the default and doubles the
contract surface; the user ruling (2026-12-08) silences it. wsl-bash —
optional component, same bare-OS failure class. cmd-wrapper — no honest
exit-code contract and no encoding control worth defending.

### D-45a: exit-code contract in PS (reaper vocabulary unchanged)
- `$LASTEXITCODE` after the command; `>128` → `sig:(N-128)` so the wrapper
  encoding (`sig:K`) stays identical for the supervisor (readWrapperExit).
- UTF-8 without BOM for the exit file (PS 5.1 `Set-Content` defaults to
  ASCII-safe here: digits and `sig:` only — the encoding trap lands on
  capture logs, not the contract file).
- `[Console]::OutputEncoding` set to UTF-8 at wrapper start so capture logs
  stop emitting GBK/UTF-16 mojibake (the iconv lesson, now fixed at source).

The blocking stdin-script channel (pkg/remote/backend.go) is already PS;
the async wrapper move must not re-introduce cmd.exe syntax, and the
real-machine probes cover both channels with PS-native commands (parity
by evidence, not by declaration).

## 3. Plan

1. proc_windows.go: `shellFor()` → prefer Git Bash sh (unchanged), fall back
   to powershell.exe (System32 probe); `forkAsyncChild` branches on the
   shell kind: sh gets `-c wrapped`, PS gets `-NoProfile -NonInteractive
   -ExecutionPolicy Bypass -Command wrapped` with a PS-translated wrapper.
2. main.go exec_async: wrap translation — POSIX wrapper string stays for sh;
   PS builds its own (`$LASTEXITCODE` contract). Capture plane untouched
   (pipe contract is shell-agnostic).
3. Assets: rebuild via build.sh (server binary changed) — swap chain will
   push to win on next daemon boot.
4. Real-machine proof on 192.168.90.253 (no Git Bash assumption preserved
   by probing the PS path explicitly): T-W1 boot swap to new sha, T-W2 async
   exec echo/uname-equivalent, T-W3 exit-code honesty (0 / nonzero / sig
   path), T-W4 kill tree (job object still reaches PS children), T-W5
   capture tail readable UTF-8.
5. Gates + CHANGELOG + push.

## 4. Acceptance

- win real machine: async exec returns correct stdout, exit codes honest
  (exited(N) matches), kill kills the PS tree, capture log is UTF-8.
- local linux axis untouched (unix twin regression: build + existing tests).

## 5. Findings during build (recorded)

- Deploy classification fixed (internal/deploy/deploy.go): currency is the
  remote binary's sha256, not the protocol version. A live proto-current
  server with a drifted binary sat skipped forever (the audit row logged
  the WANT hash as if it were remote truth). Regression test
  TestDeploySwapOnSameProtoDifferentBinary pins it.
- $LASTEXITCODE is empty when the command never runs a native process
  (pure PS cmdlets) — the wrapper falls back to 0, else Set-Content writes
  an empty file and the reaper answers exit_unknown.
- cmd-embedded `exit 3` still skips any wrapper tail (POSIX and PS alike):
  explicit exit inside the command is terminal — documented limit, not a
  regression.
