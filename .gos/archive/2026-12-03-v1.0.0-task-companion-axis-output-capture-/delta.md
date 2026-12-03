# Delta: companion-axis output capture: server-side stdout/stderr persistence for async handles, async_read returns real output via file.read RPC; async_kill tool (grammar-dispatched disposal: docker Kill / co…

- Level: Lv2
- user_summary: 
- Completed: THINK → PLAN → VERIFY
- Decisions: D-38 output capture retention: age sweep 24h default via capture_retention_hours, knob delivered to companion via handshake f; D-39 companion capture read = new file.tail RPC (max_bytes from end, server-side clamp+containment), daemon clips 64KB tail s; D-40 async_kill strict grammar dispatch: docker/companion real kill, shell:* -> shell_remove pointer, bld-* typed refusal (no; D-41 companion capture on by default, no opt-out — symmetric with docker axis, forgotten-output is recoverable
- Truths: T-1 ✓ T-2 ✓ T-3 ✓ T-4 ✓ T-5 ✓
- Requirements: R-01
