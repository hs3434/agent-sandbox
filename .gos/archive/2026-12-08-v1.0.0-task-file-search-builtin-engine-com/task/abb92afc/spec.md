# Spec — file_search builtin engine (companion-internal walker)

> Task: builtin search engine replaces rg dependency (Lv2)
> Requirement R-01: file_search runs on every bare machine — the companion
> server carries its own content/files search engine; rg is deleted from
> the capability path (user ruling 2026-12-08: builtin only, "don't
> consider rg").

## 1. Evidence base (measured 2026-12-08)

- this linux host also has no rg — the engine-on-target design was already
  crippled on bare machines; only Git Bash's grep masked it on windows.
- grep -r reference sweep: my_projects tree (19821 files, 4.9GB) took
  4m30s wall.
- 130-line Go prototype (WalkDir + bufio.Scanner + regexp, .git/dot-dir/
  node_modules skips, NUL-binary sniff, per-file match cap): hot cache
  5.3s over the same tree at ~32MB/s scan rate — ~50x grep, with early
  termination grep lacks.

## 2. Decisions

### D-46: builtin walker is the only engine (rg path deleted)

| Option | Premise | Pros | Cons |
|:--|:--|:--|:--|
| builtin-only (chosen) | bare-OS guarantee + customizability | zero target deps; limit/timeout/glob semantics owned in-house; parallel sharding free to add; argv-injection class extinguished | regexp/simd ceiling below rg's on huge trees |
| builtin-plus-rg | performance headroom | peak speed on rg hosts | two engines to keep semantically equal; two test matrices; user ruled it out |
| ship-rg | peak speed everywhere | same engine everywhere | +~10MB per platform embed; version drift; license surface |

why-not: builtin-plus-rg — two engines double the semantics/test surface
and the user ruling deletes rg outright; ship-rg — payload bloat and
license surface for speed the interactive use case does not need.

### D-47: engine lives in the companion server (one implementation, both axes)

| Option | Premise | Pros | Cons |
|:--|:--|:--|:--|
| companion-internal (chosen) | T5 truth: search executes where files live | one engine serves file.search RPC AND docker-axis via a new face path; no shell quoting anywhere | docker containers read through hostPath — walker must run host-side for docker axis |
| split-engines | reuse existing paths | docker axis unchanged | two search implementations to keep semantically equal |

why-not: split-engines — docker-axis hostPath translation already exposes
container files host-side, so one host-side engine with a root parameter
covers both axes; the companion RPC keeps serving remote machines.

## 3. Plan

1. pkg/companion/filesvc.go: replace fileSearchCeiled with the builtin
   walker (regexp, dir skips, binary sniff, per-file cap, global limit,
   ctx-cancelled parallel walk). Output format: `path:line:content`
   (rg-compatible line shape — parsers downstream stay valid).
2. shell.Search / dialect rg+grep command builders: deleted. The
   orchestrator FileSearch routes: companion machines → file.search RPC;
   docker axis → host-side walk through hostPath translation.
3. ErrRGNotFound / rgNotFoundPatterns / MissingToolHint: deleted (no
   missing-tool class exists anymore).
4. Server binary rebuild → assets → swap both machines.
5. Real-machine proof: linux + win — content search (match lines), files
   search, glob filter, limit/offset, UTF-8 CJK pattern, binary tree
   skip; timing note vs the grep baseline.
6. Gates + CHANGELOG + push.

## 4. Acceptance

- file_search works on a bare machine with NO rg/grep in PATH (win host
  with Git Bash PATH removed from the probe, linux host already rg-less).
- Output shape unchanged (path:line:content), engine field reports
  "builtin".
- docker axis: search inside a container's workdir returns matches.
- companion machine: search over ssh arrives through file.search RPC.
