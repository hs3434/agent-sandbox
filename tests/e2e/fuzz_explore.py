#!/usr/bin/env python3
"""Randomized invariant explorer (docker axis) against a running sandboxd.

Fixed e2e suites guard known scenarios; they cannot see unknown-unknowns.
This explorer drives RANDOM tool sequences with random arguments against a
scratch container and asserts INVARIANTS after every step (the oracle is
invariant-based, not sequence-fixed). Any failure prints the seed + the
operation log so the sequence can be replayed and shrunk into a fixed
regression test.

Usage: python3 tests/e2e/fuzz_explore.py [--steps N] [--seed S]
Env:   SANDBOXD_URL, SANDBOXD_TOKEN / SANDBOXD_TOKEN_FILE
"""
import os, sys, json, random, time, subprocess, re, argparse, shutil

URL = os.environ.get('SANDBOXD_URL', 'http://127.0.0.1:8011/mcp')
TOK = os.environ.get('SANDBOXD_TOKEN', '')
if not TOK:
    TOK = open(os.environ.get('SANDBOXD_TOKEN_FILE', '/home/bio-24/agent-sandbox-deploy/tokens.txt')).readline().strip()

SCRATCH = 'fuzz-pt'
_n = [5000]
SID = [None]
failures = []
oplog = []

def init_session():
    payload = json.dumps({"jsonrpc": "2.0", "id": 1, "method": "initialize",
        "params": {"protocolVersion": "2024-11-05", "capabilities": {},
                   "clientInfo": {"name": "fuzz-explore", "version": "1"}}})
    out = subprocess.run(['curl', '-s', '-m', '30', '-X', 'POST', URL,
        '-H', 'Authorization: Bearer ' + TOK, '-H', 'Content-Type: application/json',
        '-H', 'Accept: application/json, text/event-stream', '-d', payload, '-D', '-'],
        capture_output=True, text=True).stdout
    m = re.search(r'(?i)mcp-session-id: (\S+)', out)
    SID[0] = m.group(1).strip() if m else None
    return SID[0] is not None

def raw(name, args, to=120):
    _n[0] += 1
    payload = json.dumps({"jsonrpc": "2.0", "id": _n[0], "method": "tools/call",
                          "params": {"name": name, "arguments": args}})
    out = subprocess.run(['curl', '-s', '-m', str(to), '-X', 'POST', URL,
        '-H', 'Authorization: Bearer ' + TOK, '-H', 'Mcp-Session-Id: ' + SID[0],
        '-H', 'Content-Type: application/json',
        '-H', 'Accept: application/json, text/event-stream', '-d', payload],
        capture_output=True, text=True).stdout
    if not out.strip():
        return {'__err__': 'no response'}
    for line in out.splitlines():
        if line.startswith('data: '):
            try:
                d = json.loads(line[6:])
            except Exception:
                continue
            if 'error' in d:
                return {'__err__': d['error'].get('message', str(d['error']))}
            try:
                return json.loads(d['result']['content'][0]['text'])
            except Exception:
                return {'__err__': 'unparseable result'}
    return {'__err__': 'no jsonrpc line in response'}

def call(name, args, to=120):
    r = raw(name, args, to)
    oplog.append((name, args))
    if '__err__' in r and ('no response' in r['__err__'] or 'unparseable' in r['__err__']):
        fail('transport', name, args, r)
    return r

def fail(kind, *info):
    msg = 'FAIL[%s] %s' % (kind, ' | '.join(str(i)[:160] for i in info))
    print(msg, flush=True)
    failures.append(msg)

def check(kind, cond, detail=''):
    if not cond:
        fail(kind, detail)

def pick(rng, arr):
    return arr[rng.randrange(len(arr))]

def rnd_token(rng, n=8):
    return ''.join(rng.choice('abcdefghijklmnopqrstuvwxyz0123456789') for _ in range(n))

def norm(s):
    return s.replace('\r\n', '\n').replace('\r', '\n')

def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('--steps', type=int, default=140)
    ap.add_argument('--seed', type=int, default=None)
    a = ap.parse_args()
    seed = a.seed if a.seed is not None else random.randrange(1 << 30)
    rng = random.Random(seed)
    print('seed=%d steps=%d' % (seed, a.steps), flush=True)
    assert init_session(), 'mcp initialize failed'

    # backup state doc
    st0 = call('state_get', {})
    orig_doc = st0.get('doc')

    # fresh scratch container
    call('container_remove', {'name': SCRATCH, 'purge': True})
    r = call('container_create', {'name': SCRATCH, 'image': 'alpine'})
    check('create', SCRATCH in str(r.get('id', '')), r)

    files = {}          # path -> content (normalized, last written)
    handles = []        # known async handle ids
    ev_cursor = call('events', {}).get('cursor', 0)
    total_checks = 0

    def alive_probe():
        nonlocal total_checks
        total_checks += 1
        rr = call('shell_exec', {'cmd': 'echo alive-probe', 'machine': SCRATCH, 'timeout_seconds': 20})
        check('container-alive', rr.get('stdout', '').strip() == 'alive-probe', rr)

    for step in range(a.steps):
        op = rng.choice([
            'exec_simple', 'exec_timeout', 'exec_exit', 'file_write', 'file_read',
            'file_patch', 'file_search', 'file_search_miss', 'async_spawn', 'async_read',
            'async_kill', 'status', 'events', 'inspect', 'state_roundtrip',
            'alive_probe', 'async_list',
        ])
        if op == 'exec_simple':
            tok = rnd_token(rng)
            r = call('shell_exec', {'cmd': 'echo ' + tok, 'machine': SCRATCH, 'timeout_seconds': 30})
            total_checks += 1
            check('exec_simple', r.get('exit_code') == 0 and r.get('stdout', '').strip() == tok, r)
        elif op == 'exec_timeout':
            # INVARIANT (2026-12-25 incident): a timeout kill must reap only
            # the exec tree — the container body must remain exec-able.
            r = call('shell_exec', {'cmd': 'sleep 5', 'machine': SCRATCH, 'timeout_seconds': 1})
            total_checks += 1
            check('timeout-verdict', r.get('exit_reason') == 'timeout', r)
            alive_probe()
        elif op == 'exec_exit':
            code = rng.choice([0, 1, 7, 42])
            r = call('shell_exec', {'cmd': 'exit %d' % code, 'machine': SCRATCH, 'timeout_seconds': 30})
            total_checks += 1
            check('exec_exit', r.get('exit_code') == code, r)
        elif op == 'file_write':
            name = rnd_token(rng, 5) + '.txt'
            path = '/workspace/' + name
            content = ''.join(rnd_token(rng, 6) + rng.choice(['\n', '\r\n']) for _ in range(rng.randint(1, 6)))
            r = call('file_write', {'path': path, 'content': content, 'machine': SCRATCH})
            total_checks += 1
            check('file_write', r.get('written') is True, r)
            files[path] = norm(content)
        elif op == 'file_read':
            if not files:
                continue
            path = pick(rng, list(files.keys()))
            r = call('file_read', {'path': path, 'machine': SCRATCH})
            total_checks += 1
            check('file_read', r.get('__err__') is None and r.get('content') == files[path], (path, r))
        elif op == 'file_patch':
            if not files:
                continue
            path = pick(rng, list(files.keys()))
            old = files[path].split('\n')[0][:4]
            if not old:
                continue
            new = rnd_token(rng, 4)
            r = call('file_patch', {'path': path, 'old_string': old, 'new_string': new,
                                    'replace_all': True, 'machine': SCRATCH})
            total_checks += 1
            if r.get('__err__') is None:
                files[path] = files[path].replace(old, new)
                check('file_patch', r.get('replacements', 0) >= 1, r)
            # ambiguity guard: if multiple matches without replace_all, must be typed error
            r2 = call('file_patch', {'path': path, 'old_string': new, 'new_string': old, 'machine': SCRATCH})
            cnt = files[path].count(new)
            if cnt > 1:
                check('patch-ambiguity-guard', r2.get('__err__') is not None and 'replace_all' in r2.get('__err__', ''), r2)
            elif cnt == 1:
                if r2.get('__err__') is None:
                    files[path] = files[path].replace(new, old, 1)
                check('patch-single', r2.get('replacements') == 1, r2)
        elif op == 'file_search':
            if not files:
                continue
            path = pick(rng, list(files.keys()))
            needle = files[path].split('\n')[0][:4]
            if not needle:
                continue
            r = call('file_search', {'pattern': needle, 'path': '/workspace', 'machine': SCRATCH})
            total_checks += 1
            check('file_search', r.get('__err__') is None and len(r.get('matches') or []) >= 1, r)
        elif op == 'file_search_miss':
            r = call('file_search', {'pattern': 'zz-no-such-' + rnd_token(rng),
                                     'path': '/workspace', 'machine': SCRATCH})
            total_checks += 1
            check('file_search_miss', r.get('__err__') is None and len(r.get('matches') or []) == 0, r)
        elif op == 'async_spawn':
            r = call('shell_exec', {'cmd': 'sleep %d' % rng.randint(1, 4), 'machine': SCRATCH, 'async': True})
            total_checks += 1
            hid = r.get('handle_id', '')
            check('async_spawn', len(hid) == 64, r)
            if len(hid) == 64:
                handles.append(hid)
        elif op == 'async_read':
            if handles:
                hid = pick(rng, handles)
                r = call('async_read', {'handle_id': hid})
                total_checks += 1
                check('async_read-vocab', r.get('__err__') is not None or r.get('state') in ('running', 'dead', 'offline'), r)
        elif op == 'async_kill':
            if handles:
                hid = pick(rng, handles)
                r = call('async_kill', {'handle_id': hid})
                total_checks += 1
                if r.get('__err__') is None:
                    killed = r.get('killed')
                    check('async_kill-shape', killed in (True, False), r)
                    if killed is True:
                        ok = False
                        for _ in range(40):
                            rd = call('async_read', {'handle_id': hid})
                            if rd.get('state') == 'dead':
                                ok = True
                                break
                            time.sleep(0.25)
                        check('async_kill-settles', ok, hid)
                        r2 = call('async_kill', {'handle_id': hid})
                        check('async_kill-idempotent', r2.get('killed') is False and 'already_dead' in (r2.get('note') or ''), r2)
        elif op == 'async_list':
            r = call('async_list', {})
            total_checks += 1
            check('async_list-shape', isinstance(r.get('handles'), list), r)
            for h in (r.get('handles') or []):
                st = h.get('state')
                check('async_list-vocab', st in ('running', 'dead', 'offline', 'busy', 'ready', 'healthy', 'degraded'),
                      (h.get('handle_id'), st))
        elif op == 'status':
            r = call('status', {})
            total_checks += 1
            check('status-shape', isinstance(r.get('docker'), dict) and SCRATCH in r['docker'], list((r.get('docker') or {}).keys()))
        elif op == 'events':
            r = call('events', {'after_seq': ev_cursor})
            total_checks += 1
            cur = r.get('cursor', 0)
            check('events-monotonic', cur >= ev_cursor, (ev_cursor, cur))
            ev_cursor = max(ev_cursor, cur)
        elif op == 'inspect':
            r = call('resource_inspect', {'name': SCRATCH, 'tail': 3})
            total_checks += 1
            check('inspect', r.get('__err__') is None and r.get('name') == SCRATCH, r)
        elif op == 'state_roundtrip':
            doc = {'seed': seed, 'step': step, 'tok': rnd_token(rng)}
            r = call('state_put', {'doc': doc})
            r2 = call('state_get', {})
            total_checks += 1
            check('state_roundtrip', r2.get('doc') == doc, (doc, r2.get('doc')))
        elif op == 'alive_probe':
            alive_probe()

    # cleanup: kill live handles, restore doc, remove scratch
    for hid in handles:
        call('async_kill', {'handle_id': hid})
    if orig_doc is not None:
        call('state_put', {'doc': orig_doc})
    call('container_remove', {'name': SCRATCH, 'purge': True})

    print('checks=%d failures=%d' % (total_checks, len(failures)))
    if failures:
        print('REPLAY: seed=%d steps=%d' % (seed, a.steps))
        with open('/tmp/opencode/fuzz_replay.txt', 'w') as f:
            for name, args in oplog:
                f.write(json.dumps({'name': name, 'args': args}, ensure_ascii=False) + '\n')
        print('op log written to /tmp/opencode/fuzz_replay.txt')
        sys.exit(1)
    print('FUZZ PASS (seed=%d)' % seed)

main()
