2026-11-27T05:21:27.852Z T1 replay-verified: ["bash","/tmp/opencode/t1check.sh"] :: bootstrap writes conn.json (0600) with token; sandboxd reports mode:companion in
2026-11-27T05:23:42.935Z T2 replay-verified: ["bash","-c","cat /tmp/opencode/t2full.log | grep -E \"HANDLE|TERMINAL\""] :: async exec on companion machine returns handle; after process death ledger row f
2026-11-27T05:26:30.803Z T3 replay-verified: ["bash","-c","grep -E \"HANDLE|TORN_EXEC|DISCONNECT_VISIBLE|REATTACH|HANDLE_WAITABLE\" /tmp/opencode/t3full.log"] :: iptables drop: in-flight exec fails fast with handle_id; machine disconnected <=
2026-11-27T05:28:16.075Z T3 replay-verified: ["bash","/tmp/opencode/t3check2.sh"] :: iptables drop: in-flight exec fails fast with handle_id; machine disconnected <=
2026-11-27T05:41:55.269Z T3 replay-verified: ["bash","/tmp/opencode/t3check3.sh"] :: iptables drop: in-flight exec fails fast with handle_id; machine disconnected <=
2026-11-27T05:56:47.698Z T3 replay-verified: ["bash","-c","grep -E \"HANDLE|TORN_EXEC|DISCONNECT_VISIBLE|REATTACH|HANDLE_WAITABLE\" /tmp/opencode/t3v5.log"] :: iptables drop: in-flight exec fails fast with handle_id; machine disconnected <=
2026-11-27T05:58:43.843Z T4 replay-verified: ["bash","-c","grep -E \"durable\" /tmp/opencode/t4full.log"] :: docker container non-workspace path file_read/file_write succeed via exec channe
2026-11-27T05:59:18.684Z T5 replay-verified: ["bash","-c","cat /work/run/projects/bio-24/my_projects/agent-sandbox/.gos/task/3f7acd2f/evidence/t5-bootstrap-gates.log"] :: proto mismatch with pinned sha256 reinstalls; unpinned hash falls back to thin w
2026-11-27T12:58:22.695Z T1 replay-verified: ["bash","-c","cat .gos/task/052d6ccc/evidence/winbuild-fullround.txt"] :: on winbuild: bootstrap writes conn.json (loopback auto port); ssh -W handshake a
2026-12-01T02:10:53.095Z T1 replay-verified: ["bash","-c","python3 /tmp/opencode/e2e/async_list.py && echo T1_E2E_OK=pass"] :: e2e: shell_exec async → async_list lists handle (running) → async_read captures 
2026-12-01T02:11:03.838Z T2 replay-verified: ["bash","-c","python3 /tmp/opencode/e2e/async_read.py && echo T2_E2E_OK=pass"] :: e2e: shell session timeout → async_read(shell:<id>) = ready + accumulated output
2026-12-01T02:12:13.720Z T3 replay-verified: ["bash","-c","python3 /tmp/opencode/e2e/async_honesty.py && echo T3_E2E_OK=pass"] :: e2e: container_build returns bld- handle → async_list visible → async_read has S
2026-12-01T02:12:23.866Z T4 replay-verified: ["bash","-c","python3 /tmp/opencode/e2e/async_boot.py && echo T4_E2E_OK=pass"] :: e2e honesty: SIGKILL sandboxd mid-capture → restart → boot reaper resurrects: de
2026-12-01T02:12:41.020Z T5 replay-verified: ["bash","-c","python3 /tmp/opencode/e2e/async_boot.py && echo T4_E2E_OK=pass"] :: e2e honesty: SIGKILL sandboxd mid-capture → restart → async_list row stays runni
2026-12-03T10:15:29.535Z T-1 replay-verified: ["python3","/tmp/opencode/e2e/capture_kill.py"]
2026-12-03T10:15:54.151Z T-2 replay-verified: ["python3","/tmp/opencode/e2e/capture_kill.py"]
2026-12-03T10:16:15.228Z T-3 replay-verified: ["python3","/tmp/opencode/e2e/capture_kill.py"]
2026-12-03T10:16:36.060Z T-4 replay-verified: ["python3","/tmp/opencode/e2e/capture_kill.py"]
2026-12-03T10:16:50.721Z T-5 replay-verified: ["python3","/tmp/opencode/e2e/win_capture_kill.py"]
