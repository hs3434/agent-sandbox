# Delta: unattended companion deployment: daemon self-deploys sandboxd-server over existing ssh channel (absent/stale/version-mismatch auto-deploy), superseding D-13 semi-auto + D-15 pin gate; installs still l…

- Level: Lv2
- user_summary: 
- Completed: INTENT → THINK → PLAN → VERIFY
- Decisions: D-42 unattended companion deployment (supersedes D-13/D-15); D-43 version-swap cleanup chain: shutdown RPC -> pid kill -> user-scoped kill; D-44 transport-level disconnect injection via local ssh -W bridge kill (T4 oracle)
- Truths: T-1 ✓ T-2 ✓ T-3 ✓ T-4 ✓ T-5 ✓ T-6 ✓
- Requirements: R-01
