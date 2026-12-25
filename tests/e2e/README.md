# e2e production suites (versioned gates)

Two black-box suites against a running sandboxd MCP endpoint. Both are
**release gates**: before tagging a release, run them against the release
candidate build (and again against the pulled release image).

```sh
# defaults: URL=http://127.0.0.1:8011/mcp, token from the deploy file
python3 tests/e2e/full_feature.py     # 59 checks: all 21 tools + negative paths
python3 tests/e2e/fault_replay.py     # 20 checks: early-verdict / offline / reconnect / 2min tick
```

Environment overrides: `SANDBOXD_URL`, `SANDBOXD_TOKEN` (or
`SANDBOXD_TOKEN_FILE`, default `/home/bio-24/agent-sandbox-deploy/tokens.txt`).

Requirements: docker axis with an `alpine` image, a declared companion
machine named `win` (fault_replay + the win section of full_feature),
and a writable default env `fin` (the suites switch/restore the default).

## What each suite covers

- `full_feature.py` — every tool family main path and key negatives:
  status/events/resource_inspect/state_get/state_put;
  container_create (+ duplicate reject)/container_remove (+ self-heal,
  purge)/container_build (bld- handle, image_built)/container_images;
  shell_exec (exit code, timeout tree kill + container-alive invariant,
  async)/shell_new (session cwd)/shell_remove; file_read (normalize,
  pagination, binary refusal, missing)/file_write (CRLF→LF, durable,
  sensitive warn)/file_patch (single, replace_all, ambiguity guard)/
  file_search (content, files, negative); async_list (live vs all)/
  async_read/async_kill (docker/companion/shell-refuse/bld-refuse/
  already-dead/not_found); machine_connect/machine_disconnect; win axis
  (blocking, exited(7)/exited(0), signaled).
- `fault_replay.py` — the regression chains from the 2026-12-24/25
  incidents: instant-exit truthfulness, early-verdict rows, offline
  frozen → read-never-wakes → reconnect honest, and a boot+2min
  backgroundReconcilePass tick that must not freeze a healthy machine.

## Discipline (from the 2026-12-25 test-gap review)

- The gate is the SAME suites every release — no per-round ad-hoc subsets.
- Every fixed bug adds a unit regression (positive + negative arm on the
  same surface, §15.1) before the next release.
- State vocabularies are shared constants (`orchestrator.CompanionState*`),
  not string literals, so producer/consumer drift is a compile error.
