import subprocess, json, time, re
import os
URL = os.environ.get('SANDBOXD_URL', 'http://127.0.0.1:8011/mcp')
tok = os.environ.get('SANDBOXD_TOKEN', '')
if not tok:
    tok = open(os.environ.get('SANDBOXD_TOKEN_FILE', '/home/bio-24/agent-sandbox-deploy/tokens.txt')).readline().strip()
_sid = [None]
def _init_session():
    import re as _re
    payload = json.dumps({"jsonrpc": "2.0", "id": 1, "method": "initialize",
        "params": {"protocolVersion": "2024-11-05", "capabilities": {},
                   "clientInfo": {"name": "fault-replay", "version": "1"}}})
    out = subprocess.run(['curl', '-s', '-m', '30', '-X', 'POST', URL,
        '-H', 'Authorization: Bearer ' + tok, '-H', 'Content-Type: application/json',
        '-H', 'Accept: application/json, text/event-stream',
        '-d', payload, '-D', '-'], capture_output=True, text=True).stdout
    m = _re.search(r'(?i)mcp-session-id: (\S+)', out)
    _sid[0] = m.group(1).strip() if m else None
    return _sid[0] is not None
assert _init_session(), 'mcp initialize failed'
sid = _sid[0]
_n=[2000]
def call(name,args,to=120):
    _n[0]+=1
    payload=json.dumps({"jsonrpc":"2.0","id":_n[0],"method":"tools/call","params":{"name":name,"arguments":args}})
    out=subprocess.run(['curl','-s','-m',str(to),'-X','POST',URL,
        '-H','Authorization: Bearer '+tok,'-H','Mcp-Session-Id: '+sid,
        '-H','Content-Type: application/json','-H','Accept: application/json, text/event-stream',
        '-d',payload],capture_output=True,text=True).stdout
    for line in out.splitlines():
        if line.startswith('data: '):
            try: d=json.loads(line[6:])
            except Exception: continue
            if 'result' in d: return json.loads(d['result']['content'][0]['text'])
            if 'error' in d: return {'__err__': d['error']['message']}
    return {'__err__':'no response'}
res=[]
def check(name,cond,detail=''):
    res.append((name,bool(cond)))
    print(('PASS' if cond else 'FAIL'),name,('| '+str(detail) if detail else ''), flush=True)

# F7: long row spawned NOW — must survive the boot+2min backgroundReconcilePass tick
r=call('shell_exec',{'cmd':'Start-Sleep -Seconds 240','machine':'win','async':True})
hLong=r.get('handle_id','')
check('F7 long row spawn', hLong.startswith('cp-'), hLong[:18])

# F2 family smoke
r=call('shell_exec',{'cmd':'echo vocabf-$((10+32))','timeout_seconds':30})
check('F2 docker exec', r.get('stdout','').strip()=='vocabf-42', r.get('stdout','').strip()[:24])
r=call('container_create',{'name':'vocab-pt','image':'alpine'})
check('F2 container_create', 'vocab-pt' in str(r.get('id','')), str(r.get('id',''))[:40])
r=call('file_write',{'path':'/workspace/t.txt','content':'hello-vocab\n','machine':'vocab-pt'})
check('F2 file_write', r.get('written')==True, '')
r=call('file_read',{'path':'/workspace/t.txt','machine':'vocab-pt'})
check('F2 file_read', r.get('content','').strip()=='hello-vocab', repr(r.get('content',''))[:28])
r=call('file_search',{'path':'/workspace','pattern':'hello','machine':'vocab-pt'})
check('F2 file_search', len(r.get('matches') or [])>=1, 'n=%d' % len(r.get('matches') or []))
r=call('state_put',{'doc':{'v':'vocabfix'}})
r=call('state_get',{})
check('F2 state roundtrip', r.get('doc',{}).get('v')=='vocabfix', '')
r=call('events',{})
check('F2 events', len(r.get('events',[]))>0, 'n=%d' % len(r.get('events',[])))
r=call('shell_exec',{'cmd':'echo pb','timeout_seconds':20})
check('F2 piggyback', isinstance(r.get('_events'),list), 'n=%d' % len(r.get('_events') or []))
r=call('container_remove',{'name':'vocab-pt','purge':True})
check('F2 purge', '__err__' not in r, '')

# F3 exit-code fidelity
r=call('shell_exec',{'cmd':'exit 7','machine':'win','async':True})
h7=r.get('handle_id','')
time.sleep(7)
r=call('async_read',{'handle_id':h7})
check('F3 exit 7 → exited(7)', r.get('exit_reason')=='exited(7)', '%s/%s' % (r.get('state'),r.get('exit_reason')))
r=call('shell_exec',{'cmd':'Start-Sleep -Seconds 3; Write-Output fine','machine':'win','async':True})
h8=r.get('handle_id','')
time.sleep(7)
r=call('async_read',{'handle_id':h8})
check('F3 natural → exited(0)', r.get('exit_reason')=='exited(0)', '%s/%s' % (r.get('state'),r.get('exit_reason')))

# F4 instant-exit
r=call('shell_exec',{'cmd':'exit 0','machine':'win','async':True})
h9=r.get('handle_id','')
time.sleep(6)
r=call('async_read',{'handle_id':h9})
check('F4 instant-exit truthful', r.get('state')=='dead', '%s/%s' % (r.get('state'),r.get('exit_reason')))

# F5 disconnect→connect replay (the bug this fix targets)
r=call('shell_exec',{'cmd':'Start-Sleep -Seconds 90','machine':'win','async':True})
hA=r.get('handle_id','')
time.sleep(2)
call('machine_disconnect',{'machine':'win'})
time.sleep(3)
r=call('async_read',{'handle_id':hA})
check('F5 offline frozen', r.get('state')=='offline', str(r.get('state')))
r=call('status',{})
w=(r.get('ssh') or {}).get('win',{})
check('F5 read did not wake', w.get('companion_channel')!='connected', str(w.get('companion_channel')))
call('machine_connect',{'machine':'win'})
time.sleep(20)
r=call('async_read',{'handle_id':hA})
st=r.get('state'); rs=r.get('exit_reason') or ''
check('F5 wake → honest truth', st=='running' or st=='dead', '%s/%s' % (st,rs))

# F7 verdict: wait past boot+2min tick, then check hA + hLong both still running
# boot was ~02:06:22; we just need to be past 02:08:30
import datetime
print('waiting for a boot+2min backgroundReconcilePass tick to pass...', flush=True)
time.sleep(60)  # the 2min tick lands well inside this window
rA=call('async_read',{'handle_id':hA})
rL=call('async_read',{'handle_id':hLong})
check('F7 (past 2min tick) hA still running', rA.get('state')=='running', '%s/%s' % (rA.get('state'),rA.get('exit_reason')))
check('F7 (past 2min tick) hLong still running', rL.get('state')=='running', '%s/%s' % (rL.get('state'),rL.get('exit_reason')))
if rA.get('state')=='running':
    kk=call('async_kill',{'handle_id':hA}); check('F5 kill→signaled path accepted', kk.get('killed')==True, '')
if rL.get('state')=='running':
    kk=call('async_kill',{'handle_id':hLong}); check('F7 kill long row', kk.get('killed')==True, '')
print('SUMMARY: %d/%d' % (sum(1 for _,c in res if c), len(res)))
