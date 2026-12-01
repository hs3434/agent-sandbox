# Delta: shell face deepening: shell_read tool (wire Read), session death awareness (drain exit → audit → piggyback), shell_list absorbed into status (AD-033), image_build observability (structured JSON-stream…

- Level: Lv2
- user_summary: async face unification design: async_list replaces process_wait point-lookup, async_read unifies async artifact reads with capture layer, container_build goes async with ledger handles, shell_list abs…
- Completed: THINK → PLAN → VERIFY
- Decisions: D-33 async_read unified async-artifact reader (exec capture output + build log + shell pseudo-handle, grammar-validated); D-34 shell_list deleted, sessions absorbed into status; D-35 container_build async: platform-generated bld- handle + host-side log + build audit events; D-36 build context 100MB soft warning via zero-alloc pre-pass before tar; D-37 async_list pure list replaces process_wait point-lookup
- Truths: T1 ✓ T2 ✓ T3 ✓ T4 ✓ T5 ✓
- Requirements: R-01, R-02, R-03, R-04, R-05, R-06
