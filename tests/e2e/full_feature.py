#!/usr/bin/env python3
"""Full-feature production test: all 21 MCP tools + key negative paths."""
import subprocess, json, time, sys

import os
URL = os.environ.get('SANDBOXD_URL', 'http://127.0.0.1:8011/mcp')
TOK = os.environ.get('SANDBOXD_TOKEN', '')
if not TOK:
    TOK = open(os.environ.get('SANDBOXD_TOKEN_FILE', '/home/bio-24/agent-sandbox-deploy/tokens.txt')).readline().strip()
_n = [3000]
SID = [None]

def mcp_raw(method, params, sid=None, to=180):
    _n[0] += 1
    payload = json.dumps({"jsonrpc": "2.0", "id": _n[0], "method": method, "params": params})
    cmd = ['curl', '-s', '-m', str(to), '-X', 'POST', URL,
           '-H', 'Authorization: Bearer ' + TOK,
           '-H', 'Content-Type: application/json',
           '-H', 'Accept: application/json, text/event-stream',
           '-d', payload]
    if sid:
        cmd += ['-H', 'Mcp-Session-Id: ' + sid]
    out = subprocess.run(cmd, capture_output=True, text=True).stdout
    for line in out.splitlines():
        if line.startswith('data: '):
            try:
                d = json.loads(line[6:])
            except Exception:
                continue
            if 'result' in d or 'error' in d:
                return d
    return {'error': {'message': 'no response: ' + out[:120]}}

def init():
    import re
    payload = json.dumps({"jsonrpc": "2.0", "id": 1, "method": "initialize",
        "params": {"protocolVersion": "2024-11-05", "capabilities": {},
                   "clientInfo": {"name": "prod-full", "version": "0.3.1"}}})
    out = subprocess.run(['curl', '-s', '-m', '30', '-X', 'POST', URL,
        '-H', 'Authorization: Bearer ' + TOK, '-H', 'Content-Type: application/json',
        '-H', 'Accept: application/json, text/event-stream', '-d', payload, '-D', '-'],
        capture_output=True, text=True).stdout
    m = re.search(r'(?i)mcp-session-id: (\S+)', out)
    SID[0] = m.group(1).strip() if m else None
    return SID[0] is not None

def call(name, args, to=180):
    d = mcp_raw('tools/call', {"name": name, "arguments": args}, SID[0], to)
    if 'error' in d:
        return {'__err__': d['error'].get('message', str(d['error']))}
    try:
        return json.loads(d['result']['content'][0]['text'])
    except Exception:
        return {'__err__': 'unparseable result'}

res = []
def check(name, cond, detail=''):
    res.append((name, bool(cond)))
    print(('PASS' if cond else 'FAIL'), name, ('| ' + str(detail) if detail else ''), flush=True)

def poll_until(fn, timeout=30, step=0.5):
    t0 = time.time()
    last = None
    while time.time() - t0 < timeout:
        last = fn()
        if last:
            return last
        time.sleep(step)
    return last

def expect_err(r, sub=''):
    if '__err__' not in r:
        return False
    return (sub.lower() in r['__err__'].lower()) if sub else True

def main():
    assert init(), 'mcp initialize failed'
    print('== section: sense / status ==', flush=True)
    r = call('status', {})
    check('status shape', isinstance(r.get('docker'), dict) and isinstance(r.get('ssh'), dict)
          and 'default' in r and 'shells' in r,
          'docker=%d ssh=%d shells=%s default=%s' % (
              len(r.get('docker', {})), len(r.get('ssh', {})),
              len(r.get('shells', {}) or {}), r.get('default')))

    # backup state doc for restore at the end
    st0 = call('state_get', {})
    orig_doc = st0.get('doc')
    check('state_get', st0.get('__err__') is None and isinstance(orig_doc, dict))

    print('== section: container family ==', flush=True)
    r = call('container_images', {})
    imgs = r.get('images') or []
    check('container_images', len(imgs) > 0 and any('alpine' in i for i in imgs), 'n=%d' % len(imgs))

    r = call('container_create', {'name': 'fullff-pt', 'image': 'alpine'})
    cid = r.get('id', '')
    check('container_create', 'fullff-pt' in str(cid), str(cid)[:40])
    r = call('container_create', {'name': 'fullff-pt', 'image': 'alpine'})
    check('container_create duplicate rejected', expect_err(r), (r.get('__err__') or '')[:60])

    print('== section: shell family (docker blocking) ==', flush=True)
    r = call('shell_exec', {'cmd': 'echo full-$((6*7))', 'machine': 'fullff-pt', 'timeout_seconds': 30})
    check('shell_exec echo', r.get('stdout', '').strip() == 'full-42' and r.get('exit_code') == 0,
          'stdout=%r exit=%s' % (r.get('stdout'), r.get('exit_code')))
    r = call('shell_exec', {'cmd': 'exit 3', 'machine': 'fullff-pt', 'timeout_seconds': 30})
    check('shell_exec exit code passthrough', r.get('exit_code') == 3, 'exit=%s' % r.get('exit_code'))
    t0 = time.time()
    r = call('shell_exec', {'cmd': 'sleep 5', 'machine': 'fullff-pt', 'timeout_seconds': 1})
    dt = time.time() - t0
    ok_to = (r.get('exit_reason') or '') != '' or (r.get('duration_ms', 99999) < 4500 and r.get('exit_code') not in (0,))
    check('shell_exec timeout kills tree', dt < 4.0 and ok_to,
          'dt=%.1fs exit_reason=%s hint=%s' % (dt, r.get('exit_reason'), r.get('hint', '')[:30]))

    print('== section: file family ==', flush=True)
    r = call('file_write', {'path': '/workspace/note.txt', 'content': 'hello\r\nworld\r\n', 'machine': 'fullff-pt'})
    check('file_write CRLF→LF accepted', r.get('written') is True and r.get('durable') is True, str(r)[:60])
    r = call('file_read', {'path': '/workspace/note.txt', 'machine': 'fullff-pt'})
    check('file_read normalized LF', r.get('content') == 'hello\nworld\n' and r.get('total_lines') == 2,
          repr(r.get('content')) + ' total=%s' % r.get('total_lines'))

    # pagination: 10 lines
    call('file_write', {'path': '/workspace/lines.txt', 'machine': 'fullff-pt',
                        'content': ''.join('L%d\n' % i for i in range(1, 11))})
    r = call('file_read', {'path': '/workspace/lines.txt', 'machine': 'fullff-pt', 'offset': 3, 'limit': 3})
    check('file_read pagination', (r.get('content') or '').strip() == 'L3\nL4\nL5' and r.get('total_lines') == 10
          and r.get('truncated') is True and bool(r.get('hint')),
          'content=%r total=%s trunc=%s' % (r.get('content'), r.get('total_lines'), r.get('truncated')))

    call('file_write', {'path': '/workspace/patch.txt', 'machine': 'fullff-pt',
                        'content': 'aa\nbb\naa\ncc\naa\n'})
    # ambiguity guard (negative): multi-match without replace_all must refuse
    r = call('file_patch', {'path': '/workspace/patch.txt', 'old_string': 'aa', 'new_string': 'zz',
                            'machine': 'fullff-pt'})
    check('file_patch multi-match without replace_all refused', expect_err(r, 'replace_all'), (r.get('__err__') or '')[:60])
    r = call('file_patch', {'path': '/workspace/patch.txt', 'old_string': 'bb', 'new_string': 'yy',
                            'machine': 'fullff-pt'})
    r1 = call('file_read', {'path': '/workspace/patch.txt', 'machine': 'fullff-pt'})
    r2 = call('file_patch', {'path': '/workspace/patch.txt', 'old_string': 'aa', 'new_string': 'zz',
                             'replace_all': True, 'machine': 'fullff-pt'})
    r3 = call('file_read', {'path': '/workspace/patch.txt', 'machine': 'fullff-pt'})
    check('file_patch single + replace_all',
          r.get('replacements') == 1 and r2.get('replacements') == 3
          and r1.get('content') == 'aa\nyy\naa\ncc\naa\n' and r3.get('content') == 'zz\nyy\nzz\ncc\nzz\n',
          'repl=%s/%s' % (r.get('replacements'), r2.get('replacements')))

    r = call('file_write', {'path': '/workspace/.env', 'content': 'KEY=VAL\n', 'machine': 'fullff-pt'})
    check('file_write sensitive-path warning', r.get('warning') is not None and r.get('written') is True,
          str(r.get('warning'))[:50])

    r = call('file_search', {'pattern': 'zz', 'path': '/workspace', 'machine': 'fullff-pt'})
    check('file_search content positive', len(r.get('matches') or []) >= 1, 'n=%d' % len(r.get('matches') or []))
    r = call('file_search', {'pattern': 'no-such-token-xyz', 'path': '/workspace', 'machine': 'fullff-pt'})
    check('file_search negative (0 hits)', len(r.get('matches') or []) == 0, 'n=%d' % len(r.get('matches') or []))
    r = call('file_search', {'pattern': '*.txt', 'path': '/workspace', 'search_type': 'files', 'machine': 'fullff-pt'})
    check('file_search type=files', r.get('type') == 'files' and len(r.get('matches') or []) >= 2,
          'n=%d' % len(r.get('matches') or []))

    r = call('file_read', {'path': '/workspace/no-such-file.txt', 'machine': 'fullff-pt'})
    check('file_read missing → error', expect_err(r), (r.get('__err__') or '')[:50])
    call('shell_exec', {'cmd': "printf '\\000\\001\\002\\377' > /workspace/bin.dat", 'machine': 'fullff-pt', 'timeout_seconds': 20})
    r = call('file_read', {'path': '/workspace/bin.dat', 'machine': 'fullff-pt'})
    check('file_read binary refused (D-08)', expect_err(r, 'binary'), (r.get('__err__') or '')[:60])

    # image file_read: recognized PNG -> [text metadata, image block]; other image formats -> conversion advice
    png_b64 = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/p9sAAAAASUVORK5CYII='
    call('shell_exec', {'cmd': 'echo %s | base64 -d > /workspace/pixel.png' % png_b64,
                        'machine': 'fullff-pt', 'timeout_seconds': 20})
    d = mcp_raw('tools/call', {'name': 'file_read', 'arguments': {
        'path': '/workspace/pixel.png', 'machine': 'fullff-pt'}}, SID[0])
    body = d.get('result') or {}
    blocks = body.get('content') or []
    try:
        meta = json.loads(blocks[0]['text']) if blocks else {}
    except Exception:
        meta = {}
    check('file_read image block',
          len(blocks) == 2 and blocks[0].get('type') == 'text'
          and blocks[1].get('type') == 'image' and blocks[1].get('mimeType') == 'image/png'
          and blocks[1].get('data') == png_b64
          and (meta.get('media') or {}).get('mime_type') == 'image/png'
          and 'structuredContent' not in body,
          'blocks=%s meta_media=%s' % ([b.get('type') for b in blocks], meta.get('media')))
    bmp_b64 = 'Qk02AAAAAAAAADYAAAAoAAAA'
    call('shell_exec', {'cmd': 'echo %s | base64 -d > /workspace/legacy.bmp' % bmp_b64,
                        'machine': 'fullff-pt', 'timeout_seconds': 20})
    r = call('file_read', {'path': '/workspace/legacy.bmp', 'machine': 'fullff-pt'})
    check('file_read unsupported image → conversion advice', expect_err(r, 'image/bmp'), (r.get('__err__') or '')[:70])

    print('== section: resource_inspect ==', flush=True)
    r = call('resource_inspect', {'name': 'fullff-pt', 'tail': 5})
    check('resource_inspect', r.get('__err__') is None and r.get('id') and r.get('name') == 'fullff-pt'
          and 'workdir' in r, 'keys=%s' % sorted(k for k in r if k != '__err__')[:8])
    r = call('resource_inspect', {'name': 'no-such-resource-xyz'})
    check('resource_inspect unknown → error', expect_err(r), (r.get('__err__') or '')[:50])

    print('== section: container_build (async build handle) ==', flush=True)
    call('file_write', {'path': '/workspace/Dockerfile', 'machine': 'fullff-pt',
                        'content': 'FROM alpine:3.21\nRUN echo built > /built.txt\n'})
    r = call('container_build', {'tag': 'fullff:test1', 'dockerfile': 'Dockerfile', 'machine': 'fullff-pt'})
    bld = r.get('handle_id', '')
    check('container_build accepted (bld- handle)', bld.startswith('bld-'), str(r)[:90])
    r = call('async_kill', {'handle_id': bld})
    check('async_kill bld- refused', expect_err(r, 'build'), (r.get('__err__') or '')[:60])
    final = None
    for _ in range(120):
        rd = call('async_read', {'handle_id': bld})
        st = rd.get('state')
        if st and st != 'running':
            final = rd
            break
        time.sleep(1)
    check('container_build finished exited(0)',
          final is not None and final.get('state') == 'dead' and final.get('exit_reason') == 'exited(0)',
          str(final.get('exit_reason') if final else 'TIMEOUT'))
    r = call('container_images', {})
    check('built image visible in container_images', any('fullff:test1' in i for i in (r.get('images') or [])),
          str([i for i in (r.get('images') or []) if 'fullff' in i])[:60])

    print('== section: shell_new / shell_remove / session state ==', flush=True)
    r = call('shell_new', {'machine': 'fullff-pt', 'purpose': 'fulltest'})
    sh = (r.get('shell') or {})
    sid = sh.get('id', '')
    check('shell_new', sid.startswith('sh-'), sid[:20])
    call('shell_exec', {'cmd': 'cd /tmp && echo in-session', 'shell_id': sid, 'timeout_seconds': 20})
    r = call('shell_exec', {'cmd': 'pwd', 'shell_id': sid, 'timeout_seconds': 20})
    check('session persists cwd (cd /tmp → pwd)', r.get('stdout', '').strip() == '/tmp',
          'stdout=%r' % r.get('stdout'))
    r = call('status', {})
    check('status.shells shows the session', sid in (r.get('shells') or {}), str(list((r.get('shells') or {}).keys())[:3]))
    r = call('async_read', {'handle_id': 'shell:' + sid})
    check('async_read shell:<id> pseudo-row', r.get('state') in ('ready', 'healthy', 'busy', 'degraded') and 'residual' in r,
          'state=%s keys=%s' % (r.get('state'), sorted(r.keys())[:6]))
    r = call('async_kill', {'handle_id': 'shell:' + sid})
    check('async_kill shell:* refused (use shell_remove)', expect_err(r, 'shell_remove'), (r.get('__err__') or '')[:60])
    r = call('shell_remove', {'shell_id': sid})
    check('shell_remove', r.get('removed') is True, str(r.get('removed')))
    r = call('shell_exec', {'cmd': 'pwd', 'shell_id': sid, 'timeout_seconds': 10})
    check('shell_exec removed session → error', expect_err(r), (r.get('__err__') or '')[:50])

    print('== section: async docker handle lifecycle ==', flush=True)
    r = call('shell_exec', {'cmd': 'sleep 60', 'machine': 'fullff-pt', 'async': True})
    h = r.get('handle_id', '')
    check('shell_exec async (docker 64-hex handle)', len(h) == 64, h[:20])
    time.sleep(1)
    r = call('async_list', {})
    live = [x.get('handle_id') for x in (r.get('handles') or [])]
    check('async_list default includes live handle', h in live, 'n=%d' % len(live))
    r = call('async_read', {'handle_id': h})
    check('async_read running (capture plane)', r.get('state') == 'running', str(r.get('state')))
    r = call('async_kill', {'handle_id': h})
    check('async_kill docker handle → killed', r.get('killed') is True, str(r.get('killed')))
    rd = poll_until(lambda: (lambda x: x if x.get('state') == 'dead' else None)(call('async_read', {'handle_id': h})), 15)
    check('docker handle reaped dead', rd is not None and rd.get('state') == 'dead',
          str(rd.get('exit_reason') if rd else 'TIMEOUT'))
    r = call('async_kill', {'handle_id': h})
    check('async_kill already-dead idempotent', r.get('killed') is False and 'already_dead' in (r.get('note') or ''),
          str(r.get('note'))[:40])
    r = call('async_list', {'state': 'all'})
    all_ids = [x.get('handle_id') for x in (r.get('handles') or [])]
    check('async_list state=all includes terminal row', h in all_ids, 'n=%d' % len(all_ids))
    r = call('async_kill', {'handle_id': 'deadbeef' * 8})
    check('async_kill unknown → not_found', expect_err(r, 'not_found'), (r.get('__err__') or '')[:50])

    print('== section: win axis (companion) ==', flush=True)
    r = call('shell_exec', {'cmd': 'Write-Output win-full', 'machine': 'win', 'timeout_seconds': 60})
    check('win blocking exec', r.get('stdout', '').strip() == 'win-full', 'stdout=%r' % r.get('stdout'))
    r = call('shell_exec', {'cmd': 'exit 7', 'machine': 'win', 'async': True})
    h7 = r.get('handle_id', '')
    r = call('shell_exec', {'cmd': 'Start-Sleep -Seconds 2; Write-Output ok', 'machine': 'win', 'async': True})
    h0 = r.get('handle_id', '')
    t0 = time.time()
    r7 = poll_until(lambda: (lambda x: x if x.get('state') == 'dead' else None)(call('async_read', {'handle_id': h7})), 15)
    r0 = poll_until(lambda: (lambda x: x if x.get('state') == 'dead' else None)(call('async_read', {'handle_id': h0})), 15)
    check('win async exit 7 → exited(7)', r7 is not None and r7.get('exit_reason') == 'exited(7)',
          str(r7.get('exit_reason') if r7 else 'TIMEOUT'))
    check('win async natural → exited(0)', r0 is not None and r0.get('exit_reason') == 'exited(0)',
          str(r0.get('exit_reason') if r0 else 'TIMEOUT'))
    r = call('shell_exec', {'cmd': 'Start-Sleep -Seconds 60', 'machine': 'win', 'async': True})
    hk = r.get('handle_id', '')
    time.sleep(2)
    r = call('async_read', {'handle_id': hk})
    check('win async running', r.get('state') == 'running', str(r.get('state')))
    r = call('async_kill', {'handle_id': hk})
    check('win async_kill → killed', r.get('killed') is True, str(r.get('killed')))
    rk = poll_until(lambda: (lambda x: x if x.get('state') == 'dead' else None)(call('async_read', {'handle_id': hk})), 15)
    check('win killed → signaled', rk is not None and 'signaled' in (rk.get('exit_reason') or ''),
          str(rk.get('exit_reason') if rk else 'TIMEOUT'))

    print('== section: machine_disconnect / machine_connect ==', flush=True)
    r = call('machine_disconnect', {'machine': 'win'})
    check('machine_disconnect', r.get('__err__') is None, str(r)[:70])
    time.sleep(2)
    r = call('status', {})
    w = (r.get('ssh') or {}).get('win', {})
    check('status after disconnect (not connected)', w.get('companion_channel') != 'connected', str(w.get('companion_channel')))
    r = call('machine_connect', {'machine': 'win'})
    check('machine_connect', r.get('__err__') is None, str(r)[:70])
    okc = poll_until(lambda: (call('status', {}).get('ssh') or {}).get('win', {}).get('companion_channel') == 'connected', 20, 1)
    check('status after connect (connected)', okc, 'channel=%s' % ((call('status', {}).get('ssh') or {}).get('win', {}).get('companion_channel')))

    print('== section: events cursor ==', flush=True)
    r = call('events', {})
    cur = r.get('cursor', 0)
    check('events tail cursor', cur > 0 and len(r.get('events') or []) > 0, 'n=%d cur=%s' % (len(r.get('events') or []), cur))
    call('shell_exec', {'cmd': 'echo evt-marker-91', 'machine': 'fullff-pt', 'timeout_seconds': 20})
    r = call('events', {'after_seq': cur})
    evs = r.get('events') or []
    check('events after_seq returns new events', len(evs) >= 1 and r.get('cursor', 0) > cur,
          'n=%d newcur=%s' % (len(evs), r.get('cursor')))

    print('== section: state roundtrip ==', flush=True)
    doc = {'suite': 'full', 'n': 1, 'nested': {'a': [1, 2]}}
    r = call('state_put', {'doc': doc})
    r2 = call('state_get', {})
    check('state_put/get roundtrip', r2.get('doc') == doc, str(r2.get('doc'))[:60])

    print('== section: remove / self-heal / purge ==', flush=True)
    call('file_write', {'path': '/workspace/marker.txt', 'content': 'survives\n', 'machine': 'fullff-pt'})
    r = call('container_remove', {'name': 'fullff-pt'})
    check('container_remove (keep workdir)', r.get('__err__') is None, str(r)[:60])
    r = call('status', {})
    st = r.get('docker', {})
    check('removed env gone from status', 'fullff-pt' not in st, 'docker=%d' % len(st))
    r = call('container_create', {'name': 'fullff-pt', 'image': 'alpine'})
    check('same-name recreate (self-heal)', 'fullff-pt' in str(r.get('id', '')), str(r.get('id'))[:40])
    r = call('file_read', {'path': '/workspace/marker.txt', 'machine': 'fullff-pt'})
    check('workdir survived recreate', r.get('content', '').strip() == 'survives', repr(r.get('content'))[:30])
    r = call('container_remove', {'name': 'fullff-pt', 'purge': True})
    check('container_remove purge', r.get('__err__') is None, str(r)[:60])
    r = call('container_create', {'name': 'fullff-pt', 'image': 'alpine'})
    r = call('file_read', {'path': '/workspace/marker.txt', 'machine': 'fullff-pt'})
    check('purged workdir is gone', expect_err(r), (r.get('__err__') or '')[:40])
    call('container_remove', {'name': 'fullff-pt', 'purge': True})

    # restore original state doc
    if orig_doc is not None:
        call('state_put', {'doc': orig_doc})

    print('\nSUMMARY: %d/%d PASS' % (sum(1 for _, c in res if c), len(res)))
    fails = [n for n, c in res if not c]
    if fails:
        print('FAILED:', fails)
        sys.exit(1)

main()
