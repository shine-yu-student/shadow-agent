"""Signed client for the Shadow text and Arch project workspace. No local path or shell forwarding."""
import argparse
import unicodedata
import base64
import os
import stat
from datetime import datetime, timezone
import hashlib
import io
import tempfile
import json
from pathlib import Path
import re
import secrets
import sys
import time
import urllib.request

import httpx
from cryptography.exceptions import InvalidSignature
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey,Ed25519PublicKey

# Pairing, requests and signatures always use the exact same origin.
def relay_origin(value):
    require(isinstance(value, str) and value.isascii(),
            "Choose your HTTPS relay with --relay or SHADOW_RELAY_URL")
    url=value.strip(" ").lower().removesuffix("/")
    dns=url.removeprefix("https://")
    labels=dns.split(".")
    require(url.startswith("https://") and len(dns)<=253 and len(labels)>=2
            and all(re.fullmatch(r"[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?",part) for part in labels)
            and re.fullmatch(r"[a-z]{2,63}",labels[-1]) and labels[-1] not in ("local","localhost","internal"),
            "Use an HTTPS DNS origin, without a port, credentials, path, query or fragment")
    return url

def device_version(label):
    """Parse a signed product label. Use scope for capabilities, not a release ceiling."""
    if not isinstance(label, str) or len(label) > 160:
        return None
    number = r"(0|[1-9][0-9]*)"
    ident = r"[0-9A-Za-z-]+"
    match = re.fullmatch(
        r"Shadow Agent " + r"\.".join([number] * 3) +
        rf"(?:-({ident}(?:\.{ident})*))?(?:\+{ident}(?:\.{ident})*)?", label)
    if not match:
        return None
    version = tuple(int(part) for part in match.group(1, 2, 3))
    pre = match.group(4)
    if pre and any(x.isdigit() and len(x) > 1 and x.startswith("0") for x in pre.split(".")):
        return None
    if version < (0, 12, 0) or (version == (0, 12, 0) and pre):
        return None
    return version


def configured_relay(explicit=None):
    return relay_origin(explicit if explicit is not None else os.getenv("SHADOW_RELAY_URL"))

NAMES=("input.txt","draft.txt","result.txt")
WRITABLE=NAMES[1:]
JOBS=("build","test","job")
ADMIN_ACTIONS=('verify-admin', 'flush-dns', 'enable-ntp', 'restart-resolver', 'restart-timesync', 'restart-bluetooth', 'restart-printing', 'sync-journal', 'kernel-warnings')
ADMIN_PENDING=("review","authorizing")
ADMIN_FINAL=("completed","failed","cancelled","expired","unconfirmed","declined","denied","unavailable")
PRESETS=("version","stats","sort","scope","refresh")+JOBS
def project(file):
    return (isinstance(file,str) and file.startswith("project/") and len(file.encode())<=240 and
            all(re.fullmatch(r"[A-Za-z0-9_一-鿿][A-Za-z0-9_+ .一-鿿-]*",s) and not s.endswith((" ",".")) and
                not re.match(r"(?i)^(con|prn|aux|nul|com[0-9]|lpt[0-9]) *(\.|$)",s)
                for s in file[8:].split("/")))
DOMAIN="shadow-text/3/"
FRAME=128*1024
MEDIA_FRAME=384*1024
ERRORS={"conflict","not_shared","io_error","denied","command_failed","stopped"}

def require(ok,reason="Invalid response"):
    if not ok:
        raise ValueError(reason)

def unhex(s,n):
    require(type(s) is str and len(s)==n*2 and re.fullmatch("[0-9a-f]+",s))
    return bytes.fromhex(s)

def digest(text):
    return hashlib.sha256(text.encode("utf-8")).hexdigest()

def valid_text(text):
    return (isinstance(text,str) and len(text.encode("utf-8"))<=FRAME and
            not re.search(r"[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]",text))

def pack(*v):
    return "\n".join(map(str,v)).encode("utf-8")

def upload_name(name):
    return (isinstance(name,str) and len(name.encode())<=1024 and not name.startswith("@")
            and not any(c in "\\:" or unicodedata.category(c) in ("Cc","Cf") for c in name)
            and all(p and p.strip()==p and len(p.encode())<=255 and not p.startswith(".") and not p.endswith(".")
                    and not re.match(r"(?i)^shadow-(backup-|[a-f0-9]{12}$)",p) for p in name.split("/"))
            and Path(name).suffix.lower()[1:] in
            "jpg jpeg png webp gif bmp avif heic heif tif tiff jxl wav mp3 flac m4a opus ogg aac wma aiff aif oga alac mka weba mp4 mkv webm mov avi m4v mpeg mpg m2ts flv wmv 3gp 3g2 ogv mts".split())

def proposal_text(argv):
    require(isinstance(argv,list) and 1<=len(argv)<=64 and
            all(isinstance(v,str) and v.isprintable() and "\ufffd" not in v for v in argv) and
            re.fullmatch(r"/usr/bin/[A-Za-z0-9_+][A-Za-z0-9_.+-]*",argv[0]),"Expected a system program and literal argument strings")
    text=json.dumps(argv,ensure_ascii=False,separators=(",",":"))
    require(len(text.encode())<=4096,"Proposal exceeds 4096 bytes")
    return text

def program_text(argv):
    require(isinstance(argv,list) and 1<=len(argv)<=128 and argv[0] and
            all(isinstance(s,str) and "\0" not in s and "\ufffd" not in s for s in argv),"Expected 1 to 128 literal arguments")
    body=json.dumps(argv,ensure_ascii=False,separators=(",",":"))
    require(len(body.encode())<=16384,"Argument vector exceeds 16 KiB")
    return body

def action(tool,*,file="",preset="",base="",text="",offset=0,more=False):
    require(type(offset) is int and 0<=offset<2**53 and type(more) is bool)
    if tool=="process":
        require(base=="" and offset==0 and not more)
        unhex(file,16)
        if preset=="start":require(text==program_text(json.loads(text)))
        else:require(text=="" and preset in ("status","cancel"))
        return dict(tool=tool,file=file,preset=preset,base="",text=text,offset=0,more=False)
    if tool=="admin":
        require(base=="" and not offset and not more,"Invalid admin request")
        if preset=="propose":
            require(text==proposal_text(json.loads(text)))
        else:
            require(text=="" and preset in ADMIN_ACTIONS+("status","cancel"),"Invalid admin request")
        unhex(file,16)
        return dict(tool=tool,file=file,preset=preset,base="",text=text,offset=0,more=False)
    if tool=="remove":
        require(project(file) and not offset and not more and preset==text=="","Expected one project file")
        unhex(base,32)
        return dict(tool=tool,file=file,preset="",base=base,text="",offset=0,more=False)
    if tool=="put":
        require(upload_name(file) and preset=="" and offset%MEDIA_FRAME==0 and 0<len(text)<=524288,"Invalid upload path or frame")
        unhex(base,32)
        buf=base64.b64decode(text,validate=True)
        require((not more or len(buf)==MEDIA_FRAME) and base64.b64encode(buf).decode()==text)
        return dict(tool=tool,file=file,preset="",base=base,text=text,offset=offset,more=more)
    require(not offset or tool in ("read","write","list","media") or (tool=="run" and preset in ("sort","media")))
    require(not more or tool=="write")
    if tool=="write":
        require((file in WRITABLE or project(file)) and preset=="" and valid_text(text) and (text or not (more or offset)),"Invalid text frame")
        if base!="new":
            unhex(base,32)
    else:
        require(base=="" and text=="")
        if tool=="list":
            require(not file and not preset)
        elif tool=="media":
            require(re.fullmatch("m[1-9][0-9]?|d[0-9a-f]{24}",file) and
                    (preset in ("info","checksum") and file.startswith("d") and offset==0 or preset=="raw" and offset%MEDIA_FRAME==0 or preset in ("frame","audio") and offset<=604800000),"Invalid media selection")
        elif tool=="read":
            require((file in NAMES or project(file)) and not preset,"Unknown file")
        elif tool=="run":
            require((preset in ("version","scope","media","refresh")+JOBS and not file) or
                    (preset in ("stats","sort") and (file in NAMES or project(file))),"Invalid preset or file")
        else:
            raise ValueError("Unsupported action")
    return dict(tool=tool,file=file,preset=preset,base=base,text=text,offset=offset,more=more)

def scoped(a,root):
    if root is None:return a
    require(a.get("tool")!="admin","Admin requests are session-wide")
    require(type(root) is str and re.fullmatch("r[1-9][0-9]{0,8}",root),"Invalid root ID")
    return dict(a,file="@"+root+"/"+a["file"])

def batch_actions(spec,default_root=None):
    require(isinstance(spec,list) and 1<=len(spec)<=32,"Expected 1 to 32 calls")
    calls=[]
    for row in spec:
        require(type(row) is dict and row.get("tool") in ("list","read","write","remove","run","media"),"Unknown batch tool")
        require(set(row)<={"tool","file","root","preset","base","text","offset"} and
                all(type(v) is str for k,v in row.items() if k!="offset"),"Invalid batch parameters")
        params=dict(row)
        root=params.pop("root",default_root)
        if params["tool"]=="write":
            require("text" in params,"Each write needs explicit text")
            params.setdefault("base","new")
        if params["tool"]=="media":
            require(params.get("preset") in ("frame","audio"),"Use run media for listing or a separate media raw command for originals")
        else:require(params.get("offset",0)==0,"Partial calls are not accepted in a batch")
        calls.append(scoped(action(**params),root))
    return calls

def batch_frame(text="",offset=0,rev=""):
    require(valid_text(text) and ((offset==0 and text and not rev) or (offset>0 and not text and unhex(rev,32))),
            "Encoded batch must fit in 128 KiB")
    return dict(tool="batch",file="",preset="",base=rev,text=text,offset=offset,more=False)

def batch_result(spec,calls,results):
    require(isinstance(results,list) and 1<=len(results)<=len(calls))
    details=[]
    failed=None
    for i,(row,a,r) in enumerate(zip(spec,calls,results),1):
        require(failed is None and isinstance(r,dict) and set(r)=={"code","exit","more","output","rev","ms"}
                and r["more"] is False and type(r["output"]) is str and type(r["rev"]) is str
                and type(r["exit"]) is int and type(r["ms"]) is int and 0<=r["ms"]<=30000)
        tool=a["tool"]
        detail=dict(r,index=i,tool=tool,preset=a["preset"],file=row.get("file",""),root=None)
        if a["file"].startswith("@"):detail["root"]=a["file"][1:].split("/",1)[0]
        if r["code"]!="ok":
            require(r["code"] in ERRORS and not r["output"] and not r["rev"] and r["exit"]==-1)
            failed=i
        else:
            require(r["exit"]==(0 if tool=="run" else -1))
            if tool=="remove":require(not r["output"] and r["rev"]==a["base"])
            elif tool=="write":require(not r["output"] and r["rev"]==digest(a["text"]))
            elif tool=="list":
                require(all(n in NAMES or project(n) for n in r["output"].splitlines()))
                require(r["rev"] in ("",digest(r["output"])))
            elif tool=="media":
                blob=base64.b64decode(r["output"],validate=True)
                require(0<len(blob)<=MEDIA_FRAME and hashlib.sha256(blob).hexdigest()==r["rev"])
                detail["encoding"]="base64"
            else:
                require(r["rev"]==digest(r["output"]))
                if tool=="run" and a["preset"] in JOBS:
                    job=json.loads(detail.pop("output"))
                    require(job["state"] in ("running","passed","failed","stopped"))
                    detail["job"]=job
                    if job["state"] in ("failed","stopped"):failed=i
        details.append(detail)
    require(failed is not None or len(details)==len(calls),"Incomplete batch")
    return dict(verified=True,code="failed" if failed else "ok",failed_at=failed,
                skipped=len(calls)-len(details),results=details)

def verify_result(pub,host,msg,answer):
    require(isinstance(answer,dict) and set(answer)=={"op","nonce","seq","ticket","proof","signature","result"})
    require(answer["op"]=="reply" and type(answer["seq"]) is int and
            all(answer[k]==msg[k] for k in ("nonce","seq","ticket","proof")),"Mismatched receipt")
    r=answer["result"]
    require(isinstance(r,dict) and set(r)=={"code","output","rev","exit","ms","more"})
    require(type(r["more"]) is bool and (isinstance(r["output"],str) and len(r["output"])<=524288 if msg["action"]["tool"]=="media" else valid_text(r["output"])) and type(r["exit"]) is int and type(r["ms"]) is int and 0<=r["ms"]<=30000)
    require(type(r["rev"]) is str and type(r["code"]) is str)
    data=pack(DOMAIN+"answer",host,msg["ticket"],msg["seq"],msg["nonce"],msg["proof"],
              r["code"],r["rev"],r["exit"],r["ms"],str(r["more"]).lower(),digest(r["output"]))
    pub.verify(unhex(answer["signature"],64),data)
    a=msg["action"]
    if r["code"]!="ok":
        require(r["code"] in ERRORS and r["exit"]==-1 and r["rev"]=="" and r["output"]=="" and not r["more"])
        return r
    require(r["exit"]==(0 if a["tool"]=="run" else -1))
    if a["tool"]=="batch":
        require(r["output"] and (not a["offset"] or r["rev"]==a["base"]))
        unhex(r["rev"],32)
    elif a["tool"]=="media":
        blob=base64.b64decode(r["output"],validate=True)
        require(0<len(blob)<=MEDIA_FRAME and hashlib.sha256(blob).hexdigest()==r["rev"],"Invalid media digest")
        require(not r["more"] or (a["preset"]=="raw" and len(blob)==MEDIA_FRAME))
    elif a["tool"]=="list":
        require(all(name in NAMES or project(name) for name in r["output"].splitlines()))
        if r["more"] or a["offset"]:
            unhex(r["rev"],32)
            require(r["output"] and (not r["more"] or r["output"].endswith("\n")))
        else:require(not r["rev"])
    elif a["tool"]=="remove":
        require(not r["output"] and not r["more"] and r["rev"]==a["base"])
    elif a["tool"]=="put":
        require(not r["output"] and r["more"]==a["more"] and r["rev"]==("" if a["more"] else a["base"]),"Upload digest mismatch")
    elif a["tool"]=="write":
        require(not r["output"] and r["more"]==a["more"])
        if r["more"]:require(not r["rev"])
        else:
            unhex(r["rev"],32)
            if not a["offset"]:require(r["rev"]==digest(a["text"]))
    else:
        unhex(r["rev"],32)
        if r["more"]:require(r["output"] and (a["tool"]=="read" or a["preset"] in ("sort","media")))
        elif not a["offset"]:require(r["rev"]==digest(r["output"]))
    return r

def frames(stream):
    """Yield complete UTF-8 frames and an explicit continuation flag."""
    pending=bytearray()
    while True:
        while len(pending)<=FRAME:
            data=stream.read(FRAME+1-len(pending))
            if not data:break
            pending.extend(data)
        if len(pending)<=FRAME:
            yield pending.decode("utf-8"),False
            return
        n=FRAME
        while n and pending[n]&0xc0==0x80:n-=1
        require(n>=FRAME-3,"Malformed UTF-8")
        yield pending[:n].decode("utf-8"),True
        del pending[:n]

class NotOpen(ValueError):
    pass

def public_hex(key):
    return key.public_key().public_bytes_raw().hex()

def invitation(key,until,relay):
    """A public, host-bound copy/paste string, not a bearer credential."""
    pub=public_hex(key)
    check=hashlib.sha256(pack("shadow-pair/1",relay_origin(relay),pub,until)).digest()[:4]
    data=bytes.fromhex(pub)+until.to_bytes(4,"big")+check
    return "SA1-"+base64.urlsafe_b64encode(data).decode().rstrip("=")

def utc(seconds):
    return datetime.fromtimestamp(seconds,timezone.utc).isoformat(timespec="seconds")

def create_pair(relay=None):
    relay=configured_relay(relay)
    key=Ed25519PrivateKey.generate()
    until=int(time.time())+600
    folder=Path(tempfile.mkdtemp(prefix="shadow-pair-")).resolve()
    path=folder/"session.bin"
    try:
        with os.fdopen(os.open(path,os.O_WRONLY|os.O_CREAT|os.O_EXCL,0o600),"wb") as f:
            f.write(b"SA13"+until.to_bytes(4,"big")+key.private_bytes_raw()+relay.encode("ascii"))
    except BaseException:
        path.unlink(missing_ok=True)
        folder.rmdir()
        raise
    return dict(code=invitation(key,until,relay),fingerprint=digest(public_hex(key))[:12],
                valid_until=utc(until),relay=relay,state=str(path))

def load_state(path,*,relay=None,removing=False):
    require(path.is_absolute() and path.name=="session.bin" and path.parent.name.startswith("shadow-pair-"),
            "Use the private state path returned by this agent's pair command")
    directory=path.parent.lstat()
    require(stat.S_ISDIR(directory.st_mode),"Invalid state directory")
    if os.name=="posix":
        require(directory.st_uid==os.geteuid() and not directory.st_mode&0o077,
                "State directory is not private")
    flags=os.O_RDONLY|getattr(os,"O_NOFOLLOW",0)|getattr(os,"O_NONBLOCK",0)|getattr(os,"O_BINARY",0)
    require(stat.S_ISREG(path.lstat().st_mode),"Invalid state file type")
    with os.fdopen(os.open(path,flags),"rb") as f:
        item=os.fstat(f.fileno())
        require(stat.S_ISREG(item.st_mode) and item.st_nlink==1 and os.path.samestat(item,path.lstat()),
                "Invalid state file")
        if os.name=="posix":
            require(item.st_uid==os.geteuid() and not item.st_mode&0o077,"State file is not private")
        blob=f.read(302)
    if len(blob)==40 and blob[:4]==b"SA12":
        # Earlier records did not store the origin. Never guess the destination.
        require(removing or relay is not None,
                "Legacy session: supply the original --relay explicitly or pair again")
        host=None if removing else relay_origin(relay)
    else:
        require(40<len(blob)<=301 and blob[:4]==b"SA13","Invalid pair state")
        host=relay_origin(blob[40:].decode("ascii"))
        require(blob[40:]==host.encode("ascii"),"Invalid stored relay")
        require(relay is None or relay_origin(relay)==host,
                "Relay mismatch: use the original relay or pair again")
    until=int.from_bytes(blob[4:8],"big")
    # The invitation deadline applies only to opening. Discover checks the active device lease.
    return Ed25519PrivateKey.from_private_bytes(blob[8:40]),until,host

def forget(path):
    load_state(path,removing=True)
    path.unlink()
    try:path.parent.rmdir()
    except OSError:pass
    return {"local_state_removed":True}

def doctor(relay=None):
    if relay is None:
        relay=os.getenv("SHADOW_RELAY_URL")
    # No implicit network destination. This test pair is destroyed locally.
    info=create_pair("https://offline.example.org" if relay is None else relay)
    path=Path(info["state"])
    try:
        key,until,host=load_state(path)
        require(info["code"]==invitation(key,until,host) and len(info["code"])==58)
        key.public_key().verify(key.sign(b"shadow-offline"),b"shadow-offline")
        return {"offline_ok":True,"sender":"0.22.0","relay":host if relay is not None else None,"network_checked":False}
    finally:forget(path)

class TextSession:
    """Open only after the local operator has started a visible text session."""
    def __init__(self,key,relay):
        self.host=relay_origin(relay)
        self.root=None
        self.key=key
        self.ticket=None
        self.ws=None
        self.transport=None
        self.client=httpx.Client(proxy=urllib.request.getproxies().get("https"),timeout=httpx.Timeout(32,connect=15),
            headers={"Cache-Control":"no-store","User-Agent":"Shadow-Text/0.12"},
            follow_redirects=False,limits=httpx.Limits(max_connections=1,max_keepalive_connections=1,keepalive_expiry=60))
    def __enter__(self):
        return self
    def __exit__(self,*exc):
        if self.ws is not None:
            try:self.ws.close()
            except Exception:pass
        self.client.close()
    def _select_transport(self):
        # Opt-in to a trusted relay's advertised WebSocket endpoint before
        # sending the first signed action. Never retry an uncertain WS action
        # over HTTPS or another origin.
        preference=os.getenv("SHADOW_TRANSPORT","auto").lower()
        require(preference in ("auto","http","websocket"),"Invalid SHADOW_TRANSPORT")
        if preference=="http" or preference=="auto" and self.host.endswith(".vercel.app"):
            self.transport="http"
            return
        advertised=preference=="websocket"
        if not advertised:
            try:
                with self.client.stream("GET",self.host+"/api/text/v3") as resp:
                    if resp.status_code==200 and resp.headers.get("content-type","").split(";")[0]=="application/json":
                        chunks=bytearray()
                        for x in resp.iter_bytes(chunk_size=4096):
                            chunks.extend(x)
                            if len(chunks)>4096:break
                        if len(chunks)<=4096:
                            cfg=json.loads(chunks)
                            advertised=(isinstance(cfg,dict) and type(cfg.get("v")) is int
                                        and cfg["v"]==12 and cfg.get("ws") is True)
            except (httpx.HTTPError,ValueError,RecursionError):pass
        if advertised:
            try:
                from websockets.sync.client import connect
                at=int(time.time());nonce=secrets.token_hex(16);work=public_hex(self.key)
                proof=self.key.sign(pack(DOMAIN+"ws",self.host,work,"work",at,nonce)).hex()
                self.ws=connect("wss://"+self.host.removeprefix("https://")+"/api/text/v3/ws?role=work&work="+work,
                    additional_headers={"X-Shadow-At":str(at),"X-Shadow-Nonce":nonce,"X-Shadow-Proof":proof},
                    proxy=urllib.request.getproxies().get("https") or None,
                    open_timeout=15,close_timeout=3,max_size=8*FRAME,compression=None)
                self.transport="websocket"
                return
            except Exception:
                if preference=="websocket":raise ValueError("WebSocket connection unavailable; no action was sent") from None
        self.transport="http"
    def _ws_post(self,msg):
        request_id=secrets.token_hex(16)
        try:
            self.ws.send(json.dumps(dict(id=request_id,auth="",body=msg),ensure_ascii=False,separators=(",",":")))
            raw=self.ws.recv(timeout=32)
        except Exception:
            raise ValueError("WebSocket result not confirmed; do not repeat a write") from None
        require(isinstance(raw,str) and len(raw.encode())<=8*FRAME,"Oversized or invalid WebSocket response")
        envelope=json.loads(raw)
        require(type(envelope) is dict and set(envelope)=={"id","status","body"} and envelope["id"]==request_id
                and type(envelope["status"]) is int,"Unmatched WebSocket response")
        return self._response(envelope["status"],envelope["body"])
    def _response(self,status,data):
        require(type(data) is dict and data.get("v")==12)
        if status!=200:
            reason={401:"signature rejected",403:"forbidden",409:"busy or conflict",410:"session expired",
                    504:"timeout, result not confirmed",503:"service unavailable"}.get(status,"request rejected")
            raise ValueError("HTTP "+str(status)+" "+reason)
        return data
    def _post(self,msg):
        if self.transport is None:self._select_transport()
        if self.transport=="websocket":return self._ws_post(msg)
        with self.client.stream("POST",self.host+"/api/text/v3",json=dict(msg,work=public_hex(self.key))) as resp:
            if resp.status_code==404:
                raise ValueError("HTTP 404: verify the relay origin and /api/text/v3 deployment")
            require(resp.headers.get("content-type","").split(";")[0]=="application/json","Expected JSON from text service")
            buf=bytearray()
            for piece in resp.iter_bytes(chunk_size=4096):
                buf.extend(piece)
                require(len(buf)<=8*FRAME,"Oversized response")
            return self._response(resp.status_code,json.loads(buf))
    def discover(self):
        at=int(time.time())
        nonce=secrets.token_hex(16)
        proof=self.key.sign(pack(DOMAIN+"discover",self.host,at,nonce)).hex()
        d=self._post(dict(op="discover",nonce=nonce,at=at,proof=proof))
        if d.get("status")=="idle":raise NotOpen("No active GTK text session for this agent")
        require(d.get("status")=="open")
        unhex(d.get("ticket"),32)
        require(type(d.get("seq")) is int and 0<=d["seq"]<2**53)
        require(type(d.get("expires")) is int and 0<d["expires"]-time.time()*1000<=910000,"Session expired or clock mismatch")
        self.pub=Ed25519PublicKey.from_public_bytes(unhex(d.get("pub"),32))
        self.ticket=d["ticket"]
        self.seq=d["seq"]
        self.expires=d["expires"]
        return {"frames_completed":self.seq,"expires":self.expires}
    def _call(self,a):
        if a["tool"]!="batch":a=scoped(a,self.root)
        if self.ticket is None:self.discover()
        if self.expires-time.time()*1000<50000:
            ticket,seq,pub=self.ticket,self.seq,self.pub.public_bytes_raw()
            self.discover()
            require(self.ticket==ticket and self.seq==seq and self.pub.public_bytes_raw()==pub,"Session changed")
        require(time.time()*1000<self.expires,"Session expired")
        at=int(time.time())
        nonce=secrets.token_hex(16)
        start=time.monotonic()
        proof=self.key.sign(pack(DOMAIN+"call",self.host,self.ticket,self.seq,at,nonce,a["tool"],a["file"],
                                 a["preset"],a["base"],a["offset"],str(a["more"]).lower(),digest(a["text"]))).hex()
        job=dict(op="call",ticket=self.ticket,seq=self.seq,at=at,nonce=nonce,proof=proof,action=a)
        # On a timeout the write may already have reached the device. Never
        # blindly issue another write. A retry of the same signed request is
        # served from the receipt cache or the same pending sequence.
        try:
            response=self._post(job)
        except httpx.ReadTimeout:
            response=self._post(job)
        require(time.time()*1000<self.expires and response.get("status")=="result")
        res=verify_result(self.pub,self.host,job,response.get("answer"))
        self.seq+=1
        return dict(verified=True,call=self.seq,tool=a["tool"],file=a["file"],preset=a["preset"],
                    **res,roundtrip_ms=round((time.monotonic()-start)*1000,2))
    def batch(self,spec):
        calls=batch_actions(spec,self.root)
        text=json.dumps(calls,ensure_ascii=False,separators=(",",":"))
        r=self._call(batch_frame(text))
        if r["code"]!="ok":return r
        parts=[r["output"]]
        rev=r["rev"]
        offset=len(parts[0].encode())
        while r["more"]:
            r=self._call(batch_frame(offset=offset,rev=rev))
            require(r["code"]=="ok" and r["rev"]==rev,"Incomplete batch receipt, check workspace before retrying")
            parts.append(r["output"])
            offset+=len(parts[-1].encode())
        body="".join(parts)
        require(digest(body)==rev,"Batch checksum mismatch")
        return dict(batch_result(spec,calls,json.loads(body)),frames=len(parts),rev=rev)
    def list_files(self):
        first=self._call(action("list"))
        if not first["more"]:return first
        page=first
        parts=[first["output"]]
        offset=len(parts[0].encode())
        while page["more"]:
            page=self._call(action("list",offset=offset))
            require(page["code"]=="ok" and page["rev"]==first["rev"],"Directory changed")
            parts.append(page["output"])
            offset+=len(parts[-1].encode())
        content="".join(parts)
        require(digest(content)==first["rev"],"Directory checksum mismatch")
        return dict(page,output=content,frames=len(parts))
    def write_stream(self,name,stream,base="new"):
        start=time.monotonic()
        h=hashlib.sha256()
        offset=ms=0
        for count,(text,more) in enumerate(frames(stream),1):
            data=text.encode("utf-8")
            h.update(data)
            r=self._call(action("write",file=name,base=base,text=text,offset=offset,more=more))
            ms+=r["ms"]
            if r["code"]!="ok":return r
            offset+=len(data)
        require(r["rev"]==h.hexdigest(),"Committed revision does not match the upload")
        return dict(r,frames=count,bytes=offset,ms=ms,roundtrip_ms=round((time.monotonic()-start)*1000,2))
    def write_file(self,name,text,base="new"):
        return self.write_stream(name,io.BytesIO(text.encode("utf-8")),base)
    def _download(self,tool,name,preset="",sink=None):
        start=time.monotonic()
        h=hashlib.sha256()
        offset=ms=count=0
        rev=None
        result=sink if sink is not None else io.BytesIO()
        while True:
            r=self._call(action(tool,file=name,preset=preset,offset=offset))
            if r["code"]!="ok":return r
            if rev is None:rev=r["rev"]
            require(r["rev"]==rev,"File changed during transfer")
            data=r["output"].encode("utf-8")
            require(result.write(data)==len(data),"Short write")
            h.update(data)
            offset+=len(data)
            count+=1
            ms+=r["ms"]
            if not r["more"]:break
        require(rev==h.hexdigest(),"Whole-file checksum mismatch")
        content=result.getvalue().decode("utf-8") if sink is None else ""
        return dict(r,output=content,frames=count,bytes=offset,ms=ms,roundtrip_ms=round((time.monotonic()-start)*1000,2))
    def read_file(self,name):
        return self._download("read",name)
    def read_to(self,name,sink):
        # Release bytes to the caller only after all receipts and the final
        # checksum have been verified.
        with tempfile.TemporaryFile() as temp:
            r=self._download("read",name,sink=temp)
            if r["code"]=="ok":
                temp.seek(0)
                while data:=temp.read(FRAME):
                    require(sink.write(data)==len(data),"Short write")
            return r
    def run(self,preset,name=""):
        return self._download("run",name,preset)
    def process(self,mode,job_id=None,argv=None,wait=0):
        require(type(wait) is int and 0<=wait<=300 and mode in ("start","status","cancel"),"Invalid process mode or wait")
        expected=None
        body=""
        if mode=="start":
            body=program_text(argv)
            expected=digest(body)
            selected=self.root
            try:
                self.root=None
                scope=self.run("scope")
            finally:self.root=selected
            require(scope["code"]=="ok","Could not verify permissions")
            roots=json.loads(scope["output"])["roots"]
            require(selected or len(roots)==1,"Select a project with --root")
            require(any(r["id"]==(selected or "r1") and r.get("process") is True for r in roots),"Project programs not enabled in this folder")
            if job_id is None:job_id=secrets.token_hex(16)
        else:require(argv is None)
        end=time.monotonic()+wait
        while True:
            r=self._call(action("process",file=job_id,preset=mode,text=body))
            if r["code"]!="ok":return r
            job=json.loads(r.pop("output"))
            unhex(job["digest"],32)
            if expected is None:expected=job["digest"]
            state=job["state"]
            require(job["id"]==job_id and job["digest"]==expected and state in ("running","passed","failed","stopped")
                    and type(job["exit"]) is int and type(job["truncated"]) is bool and
                    isinstance(job["stdout"],str) and isinstance(job["stderr"],str)
                    and (state!="passed" or job["exit"]==0),"Mismatched program receipt")
            left=end-time.monotonic()
            if state!="running" or left<=0:return dict(r,job=job)
            mode,body="status",""
            time.sleep(min(left,1.2))
    def admin_list(self):
        require(self.root is None,"Admin requests are session-wide")
        res=self.run("scope")
        require(res["code"]=="ok","Failed to query device permissions")
        scope=json.loads(res.pop("output"))
        actions=scope.get("admin_actions",[])
        require(isinstance(actions,list) and all(a["id"] in ADMIN_ACTIONS for a in actions))
        return dict(res,enabled=scope.get("admin_requests") is True,actions=actions,proposals=scope.get("admin_proposals") is True)
    def admin(self,preset,request_id=None,wait=0,*,draft=None):
        require(type(wait) is int and 0<=wait<=120 and self.root is None,"Invalid wait or root")
        text=proposal_text(draft) if preset=="propose" else ""
        require(draft is None or preset=="propose")
        if preset in ADMIN_ACTIONS+("propose",):
            options=self.admin_list()
            require(options["enabled"],"Admin requests disabled or unsupported by this device")
            if preset=="propose":require(options["proposals"],"Local draft review unavailable on this device")
            else:require(any(a["id"]==preset for a in options["actions"]),"Action unavailable on this device")
            if request_id is None:request_id=secrets.token_hex(16)
        else:
            require(preset in ("status","cancel") and request_id is not None,"Missing request ID")
        deadline=time.monotonic()+wait
        op=preset
        while True:
            r=self._call(action("admin",file=request_id,preset=op,text=text if op=="propose" else ""))
            if r["code"]!="ok":return r
            report=json.loads(r.pop("output"))
            require(report["request"]==request_id and report["action"] in ADMIN_ACTIONS+("propose",) and
                    (preset in ("status","cancel") or report["action"]==preset) and
                    report["state"] in ADMIN_PENDING+ADMIN_FINAL+("imported",),"Mismatched admin receipt")
            if report["action"]=="propose":
                unhex(report["digest"],32)
                require(not text or report["digest"]==digest(text),"Wrong proposal digest")
                require(report["state"] in ("review","imported","cancelled","expired","declined"),"A draft has no execution state")
            else:require(report["state"]!="imported")
            remaining=deadline-time.monotonic()
            if report["state"] not in ADMIN_PENDING or remaining<=0:
                return dict(r,admin=report)
            time.sleep(min(2,remaining))
            op="status"
    def media_files(self,kind=None,match=""):
        r=self.run("media")
        require(r["code"]=="ok" and r["exit"]==0,"Cannot list media")
        items=json.loads(r["output"])
        require(isinstance(items,list))
        seen=set()
        for i,item in enumerate(items,1):
            self._validate_media(item)
            key=item["id"]
            require(key not in seen and (key.startswith("d") or (i<=64 and key=="m"+str(i))))
            seen.add(key)
        return [item for item in items if (not kind or kind==item["kind"])
                and match.casefold() in item["name"].casefold()]
    @staticmethod
    def _validate_media(item):
        require(isinstance(item,dict) and type(item.get("bytes")) is int and item["bytes"]>0)
        require(isinstance(item.get("name"),str) and item["kind"] in ("image","audio","video"))
        key=item["id"]
        if re.fullmatch("d[0-9a-f]{24}",key):
            require(item["sha256"]=="")
        else:
            require(re.fullmatch("m[1-9][0-9]?",key))
            unhex(item["sha256"],32)
    def _media_data(self,item_id,mode,offset=0):
        reply=self._call(action("media",file=item_id,preset=mode,offset=offset))
        require(reply["code"]=="ok","Media read failed: "+reply["code"])
        return base64.b64decode(reply["output"],validate=True),reply["more"]
    def put_media(self,source,dest):
        require(upload_name(dest),"Choose a new relative media path within the authorized folder")
        src=Path(source)
        require(src.is_file() and not src.is_symlink(),"Expected a regular sender-side media file")
        with src.open("rb") as f:
            before=os.fstat(f.fileno())
            size=before.st_size
            require(stat.S_ISREG(before.st_mode) and 0<size<2**53,"Invalid media size")
            expected=hashlib.file_digest(f,"sha256").hexdigest()
            f.seek(0)
            offset=count=0
            while offset<size:
                chunk=f.read(min(MEDIA_FRAME,size-offset))
                require(len(chunk)==min(MEDIA_FRAME,size-offset),"Media changed during upload")
                now=os.fstat(f.fileno())
                require((size,before.st_mtime_ns)==(now.st_size,now.st_mtime_ns),"Media changed during upload")
                r=self._call(action("put",file=dest,base=expected,text=base64.b64encode(chunk).decode(),
                                    offset=offset,more=offset+len(chunk)<size))
                if r["code"]!="ok":return r
                offset+=len(chunk)
                count+=1
        require(r["rev"]==expected and not r["more"],"Missing final media receipt")
        return dict(code="ok",verified=True,root=self.root,path=dest,bytes=offset,frames=count,sha256=expected)

    def save_media(self,mode,item_id,dest,at=0):
        require(mode in ("raw","frame","audio") and (mode!="raw" or at==0))
        dest=Path(dest)
        require(not dest.exists() and not dest.is_symlink(),"Choose a new output path")
        folder=item_id.startswith("d")
        if folder:
            item=json.loads(self._media_data(item_id,"info")[0])
            self._validate_media(item)
            require(item["id"]==item_id)
        else:
            item=next((it for it in self.media_files() if it["id"]==item_id),None)
        require(item is not None,"Media was not shared")
        h=hashlib.sha256()
        total=count=0
        tmp=None
        try:
            with tempfile.NamedTemporaryFile(dir=dest.parent,delete=False) as f:
                tmp=Path(f.name)
                while True:
                    chunk,more=self._media_data(item_id,mode,total if mode=="raw" else at)
                    h.update(chunk)
                    f.write(chunk)
                    total+=len(chunk)
                    count+=1
                    if not more:break
                    require(total<item["bytes"])
                if mode=="raw":
                    expected=self._media_data(item_id,"checksum")[0].hex() if folder else item["sha256"]
                    require(total==item["bytes"] and h.hexdigest()==expected,"Media checksum mismatch")
                f.flush()
                os.fsync(f.fileno())
            os.link(tmp,dest)
        finally:
            if tmp is not None:tmp.unlink(missing_ok=True)
        return dict(code="ok",verified=True,frames=count,bytes=total,sha256=h.hexdigest(),mode=mode)
    def regression(self):
        """Run only after check/wait in a dedicated, empty session."""
        if self.ticket is None:self.discover()
        require(self.seq==1,"Run once immediately after the first verified check or wait")
        listing=self.list_files()
        require(listing["code"]=="ok" and listing["output"]=="",
                "Expected an empty test workspace. No writes attempted.")
        text="a"*(FRAME-1)+"🌕 Shadow Agent 0.12.1\n你好，Arch 与 Windows！\n"
        report=self._exercise(text,large=True)
        ordered="".join(sorted(text.splitlines(keepends=True)))
        for _ in range(3):
            reply=self.read_file("draft.txt")
            require(reply["code"]=="ok" and reply["output"]==text,"Repeated read failed")
            result=self.run("sort","draft.txt")
            require(result["code"]=="ok" and result["exit"]==0 and result["output"]==ordered,
                    "Sort verification failed")
        require(self.seq==21,"Unexpected number of frames")
        return dict(verified=True,code="ok",frames_completed=self.seq,bytes=len(text.encode()),
                    draft_sha256=report["steps"][0]["rev"],extra_rounds=3)
    def demo(self,large=False):
        if self.ticket is None:self.discover()
        require(self.seq==0,"The demo requires a fresh session")
        text="Shadow Agent "+secrets.token_hex(6)+"\n你好，Arch 与 Windows！\n"
        if large:
            # Place a four-byte Unicode character across the first frame.
            text="a"*(FRAME-1)+"🌕 "+text
        return self._exercise(text,large)
    def _exercise(self,text,large):
        steps=[]
        def checked(reply):
            require(reply["code"]=="ok","Demo failed at "+reply["tool"]+" ("+reply["code"]+")")
            if reply["tool"]=="run":require(reply["exit"]==0,"Text command failed")
            steps.append(reply)
            return reply
        checked(self.write_file("draft.txt",text))
        require(checked(self.read_file("draft.txt"))["output"]==text,"Read-back mismatch")
        result=checked(self.run("stats","draft.txt"))
        stats=json.loads(result["output"])
        require(stats==dict(bytes=len(text.encode()),characters=len(text),words=len(text.split()),lines=2),"Unexpected text statistics")
        checked(self.write_file("result.txt",result["output"]))
        require(checked(self.read_file("result.txt"))["output"]==result["output"],"Output mismatch")
        if large:
            steps[1]=dict(steps[1],output="[verified UTF-8 body omitted]")
        return dict(verified=True,steps=steps,frames_completed=self.seq)

def main():
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("--relay",help="Trusted HTTPS relay origin (or SHADOW_RELAY_URL when pairing)")
    p.add_argument("--state",type=Path,help="Path from the current agent pair command, keep private")
    p.add_argument("--root",help="Session folder ID from run scope (for example r2)")
    sub=p.add_subparsers(dest="tool",required=True)
    for name in ("pair","doctor"):
        sub.add_parser(name).add_argument("--relay",default=argparse.SUPPRESS,help="HTTPS relay origin")
    for name in ("forget","list","status","check"):sub.add_parser(name)
    proc=sub.add_parser("process",help="Run a program in an authorized isolated project").add_subparsers(dest="mode",required=True)
    for op in ("start","status","cancel"):
        q=proc.add_parser(op)
        q.add_argument("--wait",type=int,default=15 if op!="status" else 0)
        if op=="start":q.add_argument("argv",nargs=argparse.REMAINDER)
        else:q.add_argument("id")
    adm=sub.add_parser("admin").add_subparsers(dest="mode",required=True)
    adm.add_parser("list")
    adm.add_parser("propose",help="Submit a JSON array from stdin for local review only").add_argument("--wait",type=int,default=0)
    for name in ("request","status","cancel"):
        q=adm.add_parser(name)
        if name=="request":q.add_argument("action",choices=ADMIN_ACTIONS)
        else:q.add_argument("request_id")
        q.add_argument("--wait",type=int,default=0,help="Poll up to 120 seconds")
    sub.add_parser("batch",help="Read a JSON array of up to 32 tool calls from stdin")
    sub.add_parser("regression",help="After the first check, test an empty session using draft.txt and result.txt")
    sub.add_parser("wait").add_argument("--seconds",type=int,default=60,help="Poll up to 180 seconds for local approval")
    sub.add_parser("demo").add_argument("--large",action="store_true",help="Test a multi-frame document")
    r=sub.add_parser("read")
    r.add_argument("name")
    r.add_argument("--raw",action="store_true",help="Write verified UTF-8 to stdout")
    rm=sub.add_parser("remove",help="Move a reviewed project file to local backup")
    rm.add_argument("name")
    rm.add_argument("--base",required=True)
    w=sub.add_parser("write")
    w.add_argument("name")
    w.add_argument("--base",default="new",help="Use the last verified revision when updating")
    w.add_argument("--text",help="If omitted, read UTF-8 from stdin")
    f=sub.add_parser("run")
    f.add_argument("preset",choices=PRESETS)
    f.add_argument("name",nargs="?")
    m=sub.add_parser("media")
    m.add_argument("mode",choices=("list","raw","frame","audio","put"))
    m.add_argument("id",nargs="?",help="Media ID, or local source path for put")
    m.add_argument("dest",nargs="?",help="New output file, or relative device path for put")
    m.add_argument("--kind",choices=("image","audio","video"),help="Filter the verified media listing by type")
    m.add_argument("--match",default="",help="Case-insensitive substring of the relative name")
    m.add_argument("--at-ms",type=int,default=0)
    args=p.parse_args()
    if args.root is not None:
        require(args.tool in ("batch","list","read","write","remove","run","media","process"),"This command is session-wide")
        scoped({"file":""},args.root)
    if args.tool in ("pair","doctor"):
        require(args.state is None,"Use pair without a previous state")
        print(json.dumps(create_pair(args.relay) if args.tool=="pair" else doctor(args.relay)))
        return 0
    if not args.state:p.error("Use --state with the path returned by pair")
    if args.tool=="forget":
        print(json.dumps(forget(args.state)))
        return 0
    key,until,relay=load_state(args.state,relay=args.relay)
    with TextSession(key,relay) as client:
        client.root=args.root
        if args.tool in ("status","check","wait"):
            seconds=getattr(args,"seconds",0)
            require(0<=seconds<=180,"Wait must be between 0 and 180 seconds")
            deadline=time.monotonic()+seconds
            while True:
                try:
                    data=client.discover()
                    break
                except NotOpen:
                    if time.time()>=until:raise ValueError("Pair code expired or no active session")
                    if time.monotonic()>=deadline:
                        print(json.dumps(dict(status="waiting",valid_until=utc(until))))
                        return 3
                    time.sleep(min(4,max(0,deadline-time.monotonic())))
            data.update(status="open",relay=relay,fingerprint=digest(public_hex(key))[:12])
            if args.tool!="status":
                receipt=client.run("version")
                require(receipt.get("verified") is True and receipt["code"]=="ok" and receipt["exit"]==0 and
                        device_version(receipt["output"].strip()) is not None,"Unexpected device version")
                data.update(status="verified",verified=True,version=receipt["output"].strip(),
                            frames_completed=client.seq,roundtrip_ms=receipt["roundtrip_ms"])
        elif args.tool=="process":
            if args.mode=="start":
                argv=args.argv[1:] if args.argv[:1]==["--"] else args.argv
                data=client.process("start",argv=argv,wait=args.wait)
            else:data=client.process(args.mode,job_id=args.id,wait=args.wait)
            if "job" in data:
                print(json.dumps(data,ensure_ascii=True))
                state=data["job"]["state"]
                if state=="running":return 3
                return 0 if state=="passed" or args.mode=="cancel" and state=="stopped" else 2
        elif args.tool=="admin":
            if args.mode=="list":data=client.admin_list()
            elif args.mode=="propose":data=client.admin("propose",draft=json.load(sys.stdin),wait=args.wait)
            elif args.mode=="request":data=client.admin(args.action,wait=args.wait)
            else:data=client.admin(args.mode,args.request_id,args.wait)
            if "admin" in data:
                print(json.dumps(data,ensure_ascii=True))
                state=data["admin"]["state"]
                if state in ADMIN_PENDING:return 3
                if state=="imported":return 4
                return 0 if state=="completed" or (args.mode=="cancel" and state=="cancelled") else 2
        elif args.tool=="batch":data=client.batch(json.load(sys.stdin))
        elif args.tool=="list":data=client.list_files()
        elif args.tool=="media":
            if args.mode=="put":
                require(args.id and args.dest and not args.at_ms and not args.kind and not args.match,"Use media put SOURCE RELATIVE_DEST")
                data=client.put_media(args.id,args.dest)
            elif args.mode=="list":
                require(not args.id and not args.dest and not args.at_ms,"Use --match or --kind with list")
                items=client.media_files(args.kind,args.match)
                data=dict(verified=True,code="ok",count=len(items),media=items)
            else:
                require(not args.kind and not args.match,"Filters apply only to media list")
                require(args.id and args.dest and 0<=args.at_ms<=604800000,"Expected media ID, new destination and valid time")
                data=client.save_media(args.mode,args.id,args.dest,args.at_ms)
        elif args.tool=="regression":data=client.regression()
        elif args.tool=="demo":data=client.demo(large=args.large)
        elif args.tool=="read":
            if args.raw:
                receipt=client.read_to(args.name,sys.stdout.buffer)
                if receipt["code"]!="ok":raise ValueError(receipt["code"])
                return 0
            data=client.read_file(args.name)
        elif args.tool=="remove":
            data=client._call(action("remove",file=args.name,base=args.base))
        elif args.tool=="write":
            if args.text is None:data=client.write_stream(args.name,sys.stdin.buffer,args.base)
            else:data=client.write_file(args.name,args.text,args.base)
        else:data=client.run(args.preset,args.name or "")
        if args.tool=="run" and args.preset in JOBS and data.get("code")=="ok":
            report=json.loads(data["output"])
            require(report.get("state") in ("running","passed","failed","stopped"),"Invalid job state")
            data["job"]=report
            del data["output"]
            if report["state"] in ("failed","stopped"):
                print(json.dumps(data,ensure_ascii=True))
                return 2
        print(json.dumps(data,ensure_ascii=True))
        return 0 if data.get("code","ok")=="ok" else 2

if __name__=="__main__":
    try:sys.exit(main())
    except NotOpen:sys.exit("No active GTK session for this pair")
    except InvalidSignature:sys.exit("Rejected invalid device signature")
    except (ValueError,KeyError,TypeError,OSError,httpx.HTTPError) as e:sys.exit(str(e)[:200])
