<!-- gos:generated lessons-md render-hash:a9a0e4dfeba29394 — DO NOT EDIT: regenerated from lessons.json on every mutation; hand edits are overwritten by design. -->

# Lessons (cross-task experience library)

## [project] repo knowledge · never expires

- (7c3db4d8) windows exec channel is powershell stdin-script: the command rides stdin, never argv — appending it as a quoted argv element makes powershell print the usage banner as output (deploy win real-machine round, e2994cbd)
- (ee160f47) windows swap chain: cmd.exe syntax (nul redirects, ampersand sequencing) fails silently in powershell stdin scripts — use semicolons and Out-Null; conn.json pid can lag the real listener so tier2 must verify no server process remains before skipping tier3; fresh-killed exe locks linger about 3s so upload retries once (e2994cbd)
- (b4d26988) companion client dual-reader (Call reader + events pump on one conn) deadlocked recovery: EOF drop cascade starved post-restart dial; single-reader pump with pending-map routing is the fix — one reader per conn, never two
- (8badf27a) windows daemon must be launched session-detached (WMI Win32_Process.Create proven on winbuild): a process started inside an ssh session dies with the session, which masqueraded as a transport bug for an hour

<!-- taxonomy: [project] = repo/domain knowledge, never expires; [model] = model-behavior correction, expires (90d default). ids are entry address prefixes: gos lessons rm/amend <id-prefix>. -->
