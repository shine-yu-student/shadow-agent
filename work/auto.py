"""Automatic, typed Ed25519 round trips. Only for the operator-confirmed production host."""
import argparse
import json
import os
from pathlib import Path
import re
import secrets
import sys
import time
import urllib.request
import httpx
import statistics
import math
from cryptography.exceptions import InvalidSignature
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey, Ed25519PublicKey

def require(ok, label="Malformed response"):
    if not ok:
        raise ValueError(label)

def unpack(s,n):
    require(isinstance(s,str) and len(s)==n*2 and re.fullmatch(r"[a-f0-9]+",s))
    return bytes.fromhex(s)

def origin(s):
    require(re.fullmatch(r"https://[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?[.]vercel[.]app",s),
            "Use a verified https://project.vercel.app production origin")
    return s

def new_key(file):
    key=Ed25519PrivateKey.generate()
    fd=os.open(file,os.O_CREAT|os.O_EXCL|os.O_WRONLY,0o600)
    with os.fdopen(fd,"wb") as f:
        f.write(key.private_bytes_raw())
    return key.public_key().public_bytes_raw().hex()

class Connection:
    """One HTTPS pool per test. Respect the workspace-configured HTTPS proxy."""
    def __init__(self,host):
        self.host=origin(host)
        self.client=httpx.Client(proxy=urllib.request.getproxies().get("https"),
              follow_redirects=False,timeout=httpx.Timeout(26,connect=16),
              limits=httpx.Limits(max_connections=1,max_keepalive_connections=1,keepalive_expiry=65),
              headers={"Cache-Control":"no-store","User-Agent":"Shadow-Probe/0.9"})
        self.exchanges=[]
        self.last=None
    def close(self):
        self.client.close()
    def __call__(self,host,body):
        require(host==self.host and body["op"] in ("discover","exchange"),"Unexpected target or operation")
        with self.client.stream("POST",host+"/api/probe",json=body) as r:
            require(r.headers.get("content-type","").split(";")[0]=="application/json","Unexpected response type")
            raw=bytearray()
            for part in r.iter_bytes(chunk_size=2048):
                raw.extend(part)
                require(len(raw)<=2048,"Reply too large")
            d=json.loads(raw)
            require(isinstance(d,dict) and d.get("v")==7,"Expected version 0.7 service")
            if r.status_code!=200:
                code=d.get('status')
                description=code if code in ('storage_error','browser_timeout','conflict','work_auth','configuration_required',
                    'response_mismatch','gone','already_claimed','invalid_ticket') else 'request failed'
                raise ValueError("HTTP "+str(r.status_code)+" "+description)
            stream=r.extensions.get("network_stream")
            if body['op']=="exchange":
                self.exchanges.append(bool(stream is not None and self.last is stream))
            self.last=stream
            return d

def packet(key,host,op,**fields):
    msg=dict(op=op,at=int(time.time()),**fields)
    parts=["shadow-check-work/v2",origin(host),op,str(msg["at"]),fields.get("ticket",""),
           str(fields.get("seq","")),fields.get("nonce","")]
    msg["proof"]=key.sign("\n".join(parts).encode("ascii")).hex()
    return msg

def discover(key,host,wait,send):
    deadline=time.monotonic()+wait
    while True:
        result=send(host,packet(key,host,"discover"))
        if result.get("status")=="open":
            unpack(result.get("ticket"),32)
            unpack(result.get("pub"),32)
            require(type(result.get("expires")) is int and 0<result["expires"]-time.time()*1000<=360000,
                    "Expired or clock mismatch")
            require(type(result.get("seq")) is int and 0<=result["seq"]<10)
            return result
        require(result.get("status")=="idle","No free browser session")
        require(time.monotonic()<deadline,"No browser online")
        time.sleep(3)


def verify_check(public,host,ticket,seq,nonce,response):
    """Authenticate a first-round fixed diagnostic summary; never interpret data as instructions."""
    check=response.get("check")
    require(seq==0 and type(check) is dict and set(check)=={"state","ms"}, "Expected first-round status")
    state=check["state"]
    durations=check["ms"]
    require(all(type(v) is list and len(v)==4 for v in [state,durations]))
    for i,(status,elapsed) in enumerate(zip(state,durations)):
        require(type(status) is int and status in [-1,0,1])
        require(type(elapsed) is int and 0<=elapsed<=30000 and (status!=0 or elapsed==0))
        if i<3:
            require((i==0 or state[i-1]==1)==(status!=0),"Invalid phase ordering")
    require(state[3]!=0 or state[0]==-1,"Missing cleanup")
    msg="\n".join(["shadow-gtk-selfcheck/v1",host,ticket,str(seq),nonce,
                   ",".join(map(str,state)),",".join(map(str,durations))])
    public.verify(unpack(response.get("checkSig"),64),msg.encode("ascii"))
    passed=state==[1,1,1,1]
    require(response["status"]==("signed" if passed else "selfcheck_failed"),"Receipt status mismatch")
    phases=["write","read","version","cleanup"]
    return {"passed":passed,"steps":{phase:{"status":{-1:"failed",0:"skipped",1:"passed"}[status],
                "ms":elapsed} for phase,status,elapsed in zip(phases,state,durations)}}


def run(key,host,count=1,wait=0,send=None,report=None,gap=0,require_checks=False):
    origin(host)
    require(1<=count<=10 and 0<=wait<=240 and 0<=gap<=60,"Allowed ranges: 1-10 checks, 0-240s startup wait, 0-60s gaps")
    transport=None if send else Connection(host)
    try:
        call=send or transport
        t0=time.perf_counter()
        first=discover(key,host,wait,call)
        ticket=first['ticket']
        detailed=type(first.get("checks")) is int and first["checks"]==1
        if require_checks:
            require(detailed and first["seq"]==0,"Start a new GTK v0.9 session on the report-enabled service")
        receipt=None
        public=Ed25519PublicKey.from_public_bytes(unpack(first['pub'],32))
        require(first["seq"]+count<=10,"Fewer rounds left in this session than requested")
        setup=round((time.perf_counter()-t0)*1000,1)
        if report: report({'setup_ms':setup, 'start_seq':first['seq'],'region':first.get('region')})
        checks=[]
        for seq in range(first["seq"],first["seq"]+count):
            if checks and gap:
                # Exercise realistic idle times. Keep this same connection warm
                # with non-secret GETs during longer gaps, never beyond this run.
                end_gap=time.monotonic()+gap
                while transport and end_gap-time.monotonic()>8:
                    time.sleep(8)
                    require(first["expires"]>time.time()*1000,"Browser session expired")
                    response=transport.client.get(host+"/api/probe")
                    require(response.status_code==200 and response.json().get("v")==7,"Service changed")
                time.sleep(max(0,end_gap-time.monotonic()))
            require(first["expires"]>time.time()*1000,"Browser session expired")
            start=time.perf_counter()
            nonce=secrets.token_hex(16)
            fields=dict(ticket=ticket,nonce=nonce,seq=seq)
            d=call(host,packet(key,host,"exchange",**fields))
            require(first["expires"]>time.time()*1000 and d.get("status") in ("signed","selfcheck_failed") and
                    d.get("nonce")==nonce and d.get("seq")==seq)
            payload=b"shadow-pages-check/v2\x00"+bytes([seq])+unpack(ticket,32)+unpack(nonce,16)
            before_verify=time.perf_counter()
            public.verify(unpack(d.get("signature"),64),payload)
            if detailed and seq==0:
                receipt=verify_check(public,host,ticket,seq,nonce,d)
            else:
                require("check" not in d and "checkSig" not in d and d["status"]=="signed","Unexpected report")
            end=time.perf_counter()
            check=dict(round=seq+1,ms=round((end-start)*1000,2),
                       verify_ms=round((end-before_verify)*1000,3),
                       via=d.get("via"),server_ms=d.get("serverMs"),setup_ms=d.get("setupMs"))
            if transport: check["reused"]=transport.exchanges[-1]
            checks.append(check)
            if report: report(check)
            if receipt and not receipt["passed"]:break
        times=sorted(r["ms"] for r in checks)
        return {"verified":True,"selfcheck":receipt,"session":ticket[:12],"region":first.get("region"),"setup_ms":setup,
                "rounds":checks,"mean_ms":round(statistics.mean(times),2),
                "median_ms":round(statistics.median(times),2),"p95_ms":times[math.ceil(.95*len(times))-1],
                "under_1s":sum(m<1000 for m in times)}
    finally:
        if transport:transport.close()

if __name__=="__main__":
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("--key",type=Path,required=True,help="Local private key path. Never upload the key.")
    p.add_argument("--new",action="store_true",help="Create a new private file, print the public key")
    p.add_argument("--require-checks",action="store_true",help="Require a new GTK session with a signed diagnostic receipt")
    p.add_argument("--count",type=int,default=1)
    p.add_argument("--wait",type=int,default=0)
    p.add_argument("--gap",type=float,default=0,help="Seconds between probes, excluded from round timing")
    p.add_argument("url",nargs="?")
    a=p.parse_args()
    try:
        if a.new:
            print(new_key(a.key))
        else:
            require(a.url,"Provide your trusted Vercel origin")
            with a.key.open("rb") as f:
                key=Ed25519PrivateKey.from_private_bytes(f.read(33))
            result=run(key,a.url.removesuffix("/"),a.count,a.wait,gap=a.gap,require_checks=a.require_checks,
                       report=lambda x:print(x,file=sys.stderr,flush=True))
            print(json.dumps(result))
            if result['selfcheck'] and not result['selfcheck']['passed']:
                sys.exit(2)
    except InvalidSignature:sys.exit("Browser signature invalid")
    except (httpx.HTTPError,OSError,TypeError,ValueError,OverflowError,RecursionError) as e:sys.exit(str(e)[:180])
