// v0.7 reachability plus optional first-round GTK status. No general message forwarding.
import {verifiedCheck} from './checks.js';
import {makeCache} from './probe-cache.js';
import {peer} from './peer.js';
import {createHash,createHmac,randomBytes,timingSafeEqual,createPublicKey,verify} from 'node:crypto';

const hex=(s,n)=>typeof s==='string' && s.length===n && /^[a-f0-9]+$/.test(s);
const hash=s=>createHash('sha256').update(s).digest('hex');
const equal=(a,b)=>hex(a,64)&&hex(b,64)&&timingSafeEqual(Buffer.from(a,'hex'),Buffer.from(b,'hex'));
const fields=(a,...keys)=>Object.keys(a).length===keys.length && keys.every(k=>Object.hasOwn(a,k));
const rand=n=>randomBytes(n).toString('hex');
const prefix='shadow-pages-check/v2\0';
function tagged(id,key) {
  return id+createHmac('sha256',Buffer.from(key,'hex')).update('invite:'+id).digest('hex').slice(0,32);
}
function validSignature(pub,ticket,seq,nonce,sig){
  const key=createPublicKey({format:'jwk',key:{kty:'OKP',crv:'Ed25519',x:Buffer.from(pub,'hex').toString('base64url')}});
  const payload=Buffer.concat([Buffer.from(prefix),Buffer.from([seq]),Buffer.from(ticket+nonce,'hex')]);
  return verify(null,payload,key,Buffer.from(sig,'hex'));
}
async function bounded(req){
  if(req.headers.get('Content-Type')?.split(';')[0].trim()!=='application/json'||
     Number(req.headers.get('Content-Length'))>1024 || !req.body) return null;
  try {
    const reader=req.body.getReader(), chunks=[];
    let length=0;
    while(true){
      const part=await reader.read();
      if(part.done)break;
      length+=part.value.length;
      if(length>1024){await reader.cancel();return null;}
      chunks.push(part.value);
    }
    const v=JSON.parse(Buffer.concat(chunks).toString('utf8'));
    return v && typeof v==='object' && !Array.isArray(v) ? v:null;
  }catch{return null;}
}

const validSeq=s=>Number.isSafeInteger(s)&&s>=0&&s<10;
const relayOrigin=/^https:\/\/[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.vercel\.app$/;
function workProof(pub,host,a,ms) {
  if(!hex(a.proof,128)||!Number.isSafeInteger(a.at)||Math.abs(ms/1000-a.at)>90)return false;
  const body=['shadow-check-work/v2',host,a.op,a.at,a.ticket??'',a.seq??'',a.nonce??''].join('\n');
  const key=createPublicKey({format:'jwk',key:{kty:'OKP',crv:'Ed25519',x:Buffer.from(pub,'hex').toString('base64url')}});
  return verify(null,Buffer.from(body),key,Buffer.from(a.proof,'hex'));
}

export function createHandler({store,env,now=Date.now,cache,defer}) {
  const scoped=makeCache({store,now,cache,defer});
  const inFlight=new Set();
  return async function handle(req){
    const host=new URL(req.url).origin;
    const origin=req.headers.get('Origin');
    const allowed=env.PAGES_ORIGIN?.trim().replace(/\/$/,'');
    const key=env.PROBE_KEY;
    const work=env.WORK_PUBLIC_KEY??peer;
    const cors={'X-Shadow-Checks':'1','Cache-Control':'private, no-store','X-Content-Type-Options':'nosniff','Vary':'Origin'};
    const out=(status,code,data={})=>Response.json({v:7,status:code,...data},{status,headers:cors});
    if(!relayOrigin.test(host))return out(403,'use_vercel_origin');
    if(origin!==null){
      if(origin!==host&&(!allowed?.startsWith('https://')||origin!==allowed))return out(403,'origin_denied');
      Object.assign(cors,{'Access-Control-Allow-Origin':origin,'Access-Control-Allow-Methods':'GET, POST, OPTIONS',
        'Access-Control-Allow-Headers':'Authorization, Content-Type','Access-Control-Max-Age':'600'});
    }
    if(req.method==='OPTIONS')return new Response(null,{status:204,headers:cors});
    const needs=[];
    if(!hex(key,64))needs.push('PROBE_KEY');
    if(!hex(work,64))needs.push('WORK_PUBLIC_KEY');
    if(!store.configured)needs.push('private_blob');
    if(needs.length)return out(503,'configuration_required',{needs});
    if(req.method==='GET')return out(200,'configured',{version:'0.7.0',region:env.VERCEL_REGION||'local',peer:hash(work).slice(0,12)});
    if(req.method!=='POST')return out(405,'post_required');
    const a=await bounded(req);
    if(!a)return out(400,'invalid_request');
    const auth=req.headers.get('Authorization')||'';
    const bearer=auth.startsWith('Bearer ')?auth.slice(7):'';
    const start=performance.now();
    const secret=createHmac('sha256',Buffer.from(key,'hex')).update('slot.v7:'+host+':'+work).digest();
    const data=scoped(secret);
    try{
      if(a.op==='open'){
        if(!origin||!equal(bearer,key))return out(401,'bad_key');
        const checks=a.checks===1;
        if(!fields(a,'op','pub',...(checks?['checks']:[]))||!hex(a.pub,64))return out(400,'invalid_request');
        const ticket=tagged(rand(16),secret.toString("hex")),device=rand(32),expires=now()+300000;
        await data.activate({origin,ticket,pub:a.pub,device:hash(device),expires,checks});
        await data.progress(ticket,0,expires);
        return out(201,'open',{ticket,device,expires,work});
      }
      const browser=['listen','reply','cancel'].includes(a.op);
      if(browser){
        if(!origin||!hex(bearer,64))return out(403,'device_only');
        const extra=a.op==='listen'?['seq']:a.op==='reply'?['seq','nonce','signature','at','proof']:[];
        if(a.op==='reply' && a.seq===0 && Object.hasOwn(a,'check'))extra.push('check','checkSig');
        if(!fields(a,'op','ticket',...extra)||(a.op!=='cancel'&&!validSeq(a.seq)))return out(400,'invalid_request');
      }else{
        if(origin!==null||!['discover','exchange'].includes(a.op))return out(403,'sender_only');
        const lookup=a.op==='discover';
        if(!fields(a,'op','proof','at',...(lookup?[]:['ticket','nonce','seq']))||
           (!lookup&&(!hex(a.nonce,32)||!hex(a.ticket,64)||!validSeq(a.seq))))return out(400,'invalid_request');
        if(!workProof(work,host,a,now()))return out(401,'work_auth');
      }
      if(a.op!=='discover'&&(!hex(a.ticket,64)||!equal(a.ticket,tagged(a.ticket.slice(0,32),secret.toString("hex")))))
        return out(400,'invalid_ticket');
      const s=await data.session(a.ticket);
      if(!s||s.closed||s.expires<=now())return a.op==='discover'?out(200,'idle'):out(410,'gone');
      if(a.op==='discover'){
        const {ticket,pub,expires}=s;
        const seq=await data.latest(ticket);
        if(seq>=10)return out(200,'idle');
        return out(200,'open',{ticket,pub,seq,expires,...(s.checks?{checks:1}:{}),region:env.VERCEL_REGION||'local'});
      }
      const {ticket,seq}=a;
      if(!equal(ticket,s.ticket))return out(410,'gone');
      const suffix=ticket+':'+seq, q='q:'+suffix, answer='a:'+suffix;
      if(browser){
        if(origin!==s.origin||!equal(hash(bearer),s.device))return out(403,'device_only');
        if(a.op==='cancel'){
          await data.cancel(ticket);
          return out(200,'cancelled');
        }
        if(a.op==='listen'){
          const result=await data.wait(q,Math.min(14500,s.expires-now()),seq?65:160,req.signal);
          if(!result.data)return out(202,'waiting');
          const w=result.data;
          if(now()>=s.expires||w.seq!==seq||w.ticket!==ticket||!workProof(work,host,w,now()))return out(410,'gone');
          return out(200,'challenge',{nonce:w.nonce,at:w.at,proof:w.proof,seq,via:result.via});
        }
        if(!hex(a.signature,128)||!hex(a.nonce,32)||!validSignature(s.pub,ticket,seq,a.nonce,a.signature))
          return out(400,'invalid_signature');
        if(!workProof(work,host,{...a,op:'exchange'},now()))return out(401,'work_auth');
        const detailed=s.checks&&seq===0;
        if(detailed?!verifiedCheck(s.pub,host,ticket,seq,a):Object.hasOwn(a,'check'))return out(400,'invalid_check');
        const details=detailed?{check:a.check,checkSig:a.checkSig}:{};
        const prev=await data.lookup(answer);
        if(prev)return prev.nonce===a.nonce&&prev.signature===a.signature&&prev.checkSig===a.checkSig?out(200,'delivered'):out(409,'conflict');
        // Work independently verifies nonce, sequence and signature, including after cross-instance delivery.
        await data.progress(ticket,seq+1,s.expires);
        data.publish(answer,{nonce:a.nonce,signature:a.signature,...details},s.expires);
        return out(200,'delivered');
      }
      if(inFlight.has(suffix))return out(409,'already_claimed');
      inFlight.add(suffix);
      try{
        const position=await data.latest(ticket,seq);
        if(position!==seq)return out(409,'conflict');
        const existing=await data.lookup(q);
        if(existing&&existing.nonce!==a.nonce)return out(409,'already_claimed');
        data.publish(q,a,Math.min(now()+12000,s.expires));
        const published=performance.now();
        const result=await data.wait(answer,Math.min(11000,s.expires-now()),45,req.signal);
        if(!result.data)return out(504,'browser_timeout');
        const {nonce,signature}=result.data;
        if(s.expires<=now()||nonce!==a.nonce||!hex(signature,128)||!validSignature(s.pub,ticket,seq,nonce,signature))
          return out(409,'response_mismatch');
        const detailed=s.checks&&seq===0;
        if(detailed&&!verifiedCheck(s.pub,host,ticket,seq,result.data))return out(409,'response_mismatch');
        const details=detailed?{check:result.data.check,checkSig:result.data.checkSig}:{};
        const failed=detailed&&details.check.state.includes(-1);
        const ms=Math.round(performance.now()-start);
        cors['Server-Timing']='probe;dur='+ms;
        return out(200,failed?'selfcheck_failed':'signed',{seq,nonce,signature,...details,via:result.via,serverMs:ms,setupMs:Math.round(published-start)});
      }finally{inFlight.delete(suffix);}
    }catch(error){
      if(error?.name==='BlobPreconditionFailedError'||error?.code==='CONFLICT')return out(409,'conflict');
      return out(503,'storage_error');
    }
  };
}
