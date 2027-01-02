"""Two signed loopback device sessions. Never loads real state or uses the live relay."""
from pathlib import Path
import os,sys,subprocess,tempfile,secrets,io,json
from contextlib import ExitStack,contextmanager,redirect_stdout
from unittest.mock import patch
import httpx
root=Path(__file__).resolve().parents[1]
sys.path.insert(0,str(root/'skill/scripts'))
import instances as cli
api=cli.sender
def run(args,rc=0):
    buf=io.StringIO()
    with redirect_stdout(buf): actual=cli.main(args)
    assert actual==rc,(actual,rc,buf.getvalue()[:110])
    for text in ('shadow-pair-', 'session.bin', 'SA1-', '"ticket"', '"pub"'):assert text not in buf.getvalue()
    return json.loads(buf.getvalue())
@contextmanager
def child(args,env):
    p=subprocess.Popen(args,cwd=root,env=env,stdout=subprocess.PIPE,stderr=subprocess.STDOUT,text=True)
    try:yield p
    finally:
        if p.poll() is None:p.terminate()
        p.wait(timeout=5);p.stdout.close()
with ExitStack() as st:
    tmp=Path(st.enter_context(tempfile.TemporaryDirectory()))
    binary=tmp/'devices'
    subprocess.run(['go','test','-c','-mod=vendor','-buildvcs=false','-o',str(binary),'./internal/notes'],check=True,cwd=root/'desktop')
    hosts=['https://relay.example.org','https://second.example.org','https://relay.example.org']
    st.enter_context(patch.dict(os.environ,SHADOW_RELAY_URL='https://unrelated.example.org'))
    args=[]
    pairs=[]
    for label in ('code','media','pending'):
        d=api.create_pair(hosts[len(pairs)])
        st.callback(api.forget,Path(d['state']))
        pairs.append(d)
        args.append(['--instance',label,d['fingerprint'],d['state']])
    with patch.object(api,'TextSession',side_effect=AssertionError('unexpected network')):
        assert run(['check',*args[0],*args[1][:3],args[0][3]],2)['error']=='fingerprint_mismatch'
        assert run(['check',*args[0],*args[0]],2)['error']=='invalid_or_duplicate_label'
        assert run(['check',*args[0],'--instance','other',*args[0][2:]],2)['error']=='invalid_or_duplicate_fingerprint'
        assert run(['check',*args[0][:3],'/dev/null'],2)['error']=='invalid_private_state'
    print('Duplicate, swapped and missing private states rejected offline')
    env=dict(os.environ,SPLIT='1',TEST_PUBLIC_KEY=secrets.token_hex(32),TEST_PROBE_KEY=secrets.token_hex(32),SHADOW_ISOLATED_TEST='1')
    targets={}
    devices=[]
    for i in (0,1):
        env=dict(env,TEST_RELAY_URL=hosts[i])
        srv=st.enter_context(child(['node','tests/server.mjs'],env))
        target=srv.stdout.readline().strip()
        assert target.startswith('http://127.0.0.1:')
        targets[hosts[i]]=target
        dev=st.enter_context(child([str(binary),'-test.v','-test.run=^TestTextChain$'],dict(env,SHADOW_CHAIN_LOOPBACK=target,TEST_PUBLIC_CODE=pairs[i]['code'],SHADOW_PROJECT_TEST='1',SHADOW_MULTI_TEST=str(1-i))))
        for line in dev.stdout:
            if line.strip()=='LOOPBACK_READY':break
        else:raise AssertionError("fixture failed")
        devices.append(dev)
    def redirect(host,req):
        assert str(req.url)==host+'/api/text/v3'
        req.url=httpx.URL(targets[host]+'/api/text/v3')
    def local_init(self,key,relay):
        self.transport,self.ws="http",None
        self.host=relay
        self.key,self.ticket,self.root=key,None,None
        self.client=httpx.Client(trust_env=False,timeout=30,event_hooks={'request':[lambda req:redirect(relay,req)]})
    st.enter_context(patch.object(api.TextSession,'__init__',local_init))
    status=run(['status',*args[1],*args[0],*args[2]],3)['instances']
    assert [x['status'] for x in status]==['open','open','waiting'] and all(not x['verified'] for x in status)
    assert all(x['frames_completed']==0 for x in status[:2])
    got=run(['check',*args[0],*args[1],*args[2]],3)['instances']
    assert [x['relay'] for x in got]==hosts
    assert [x['label'] for x in got]==['code','media','pending'] and [x['verified'] for x in got]==[True,True,False]
    assert [len(x['scope']['roots']) for x in got[:2]]==[3,1]
    assert got[0]['scope']['roots'][1]['media_put'] and got[0]['scope']['roots'][2]['external']
    assert all(row['version']=='Shadow Agent 0.22.0' for row in got[:2])
    status=run(['status',*args[0],*args[1]])['instances']
    assert all(x['frames_completed']==2 for x in status)
    print('PASS 2 simultaneous signed sessions + 1 pending, different grants, version, status, scope, no path in output')
    with patch.object(api.TextSession,'run',side_effect=cli.InvalidSignature()):
        fail=run(['check',*args[0]],2)['instances'][0]
        assert fail['status']=='invalid_signature' and not fail['verified'] and 'scope' not in fail
    with patch.object(api.TextSession,'run',side_effect=ValueError('HTTP 409 busy or conflict')):
        assert run(['check',*args[1]],2)['instances'][0]['http']==409
    print('Invalid receipt and HTTP conflict stayed unverified')
    for i in (0,1):
        with api.TextSession(api.load_state(Path(pairs[i]['state']))[0],hosts[i]) as client:
            assert client.run('version')['verified']
        assert devices[i].wait(timeout=8)==0
