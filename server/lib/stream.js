// Vercel adapter; the wire validators are shared with the Cloudflare relay.
import {createHmac,randomBytes} from 'node:crypto';
import {makeCache} from './probe-cache.js';
import {allowsRelay,legacyPeer} from './peer.js';
import {hex,hash,equal,fields,seq,FRAME,WIRE,fresh,clean,resultOK,authentic,bounded,signPrefix,pairPrefix,validAction,callBytes,answerBytes} from './stream-protocol.js';
export {validAction,callBytes,answerBytes};
export function createStreamService({env,store,now=Date.now,cache,defer,paired=false}){
 const prefix=paired?pairPrefix:signPrefix;
 const scope=makeCache({cache,store,now,defer,volatile:true,stream:true});
 const requests=new Set();
 return async function text(req){
  const host=new URL(req.url).origin;
  const origin=req.headers.get('origin');
  const secret=env.PROBE_KEY,legacyKey=legacyPeer(env);
  const respond=(status,tag,extra={})=>Response.json({v:paired?12:11,status:tag,...extra},{status,
    headers:{'Cache-Control':'private, no-store','X-Content-Type-Options':'nosniff'}});
  if(!allowsRelay(host,env)||origin!==null&&origin!==host)return respond(403,'wrong_origin');
  if(!store.configured||!hex(secret,64)||(!paired&&!hex(legacyKey,64)))return respond(503,'not_configured');
  if(req.method==='GET')return respond(200,'ready',paired?{pairing:1,...(['Shadow-Text/0.13','Shadow-Text/0.14','Shadow-Text/0.15','Shadow-Text/0.16','Shadow-Text/0.17','Shadow-Text/0.18','Shadow-Text/0.19','Shadow-Text/0.20','Shadow-Text/0.21'].includes(req.headers.get('user-agent'))?{live:true}:{})}:{peer:hash(legacyKey).slice(0,12)});
  if(req.method!=='POST')return respond(405,'post_required');
  if(paired&&req.headers.get('content-type')?.split(';')[0]!=='application/json')return respond(415,'expected_json');
  if(paired&&Number(req.headers.get('content-length'))>WIRE)return respond(413,'frame_too_large');
  const x=await bounded(req);if(!x)return respond(400,'bad_request');
  // Only the device may open a pairing. There is no public registration or
  // list of devices. The public key selects one isolated server namespace.
  const work=paired?x.work:legacyKey;
  if(paired){
    if(!hex(work,64)||/^0+$/.test(work))return respond(400,'invalid_agent');
    delete x.work;
  }
  const auth=req.headers.get('authorization')||'';
  const token=auth.startsWith('Bearer ')?auth.slice(7):'';
  const key=createHmac('sha256',Buffer.from(secret,'hex')).update((paired?'text.v3:':'text.v2:')+host+':'+work).digest();
  const db=scope(key);
  const device=['open','listen','reply','cancel'].includes(x.op);
  if(device){
    if(origin!==host||!hex(token,64))return respond(403,'device_only');
  }else if(origin!==null||auth||!['discover','call'].includes(x.op))return respond(403,'work_only');
  try{
   if(x.op==='open'){
    if(!equal(token,secret))return respond(401,'bad_key');
    const live=paired&&x.live===true;
    if(!fields(x,'op','pub',...(paired?['until']:[]),...(live?['live']:[]))||!hex(x.pub,64)||paired&&x.pub===work)return respond(400,'bad_request');
    if(paired&&(!Number.isSafeInteger(x.until)||x.until<=Math.floor(now()/1000)||x.until>Math.floor(now()/1000)+615))return respond(410,'invite_expired');
    const ticket=randomBytes(32).toString('hex'),bearer=randomBytes(32).toString('hex'),expires=now()+(live?300000:900000);
    const record={ticket,pub:x.pub,device:hash(bearer),expires,...(live?{live:true}:{})};
    if(paired){
      if(!await db.activateOnce(record))return respond(409,'invite_used');
    }else await db.activate(record);
    await db.progress(ticket,0,expires);
    return respond(201,'open',{ticket,device:bearer,expires,work,...(live?{live:true}:{})});
   }
   if(x.op==='discover'){
    if(!fields(x,'op','at','nonce','proof')||!hex(x.nonce,32)||!fresh(x.at,now())||
       !authentic(work,[prefix+'discover',host,x.at,x.nonce].join('\n'),x.proof))return respond(401,'bad_proof');
    const s=await db.session();
    if(paired&&s?.closed)return respond(410,'closed');
    if(!s||s.closed||s.expires<=now())return respond(200,'idle');
    const i=await db.latest(s.ticket);
    if(!seq(i))return respond(200,'idle');
    return respond(200,'open',{ticket:s.ticket,pub:s.pub,seq:i,expires:s.expires});
   }
   if(!hex(x.ticket,64)||x.op!=='cancel'&&!seq(x.seq))return respond(400,'bad_request');
   if(x.op==='call'){
    if(!fields(x,'op','ticket','seq','at','nonce','action','proof')||!hex(x.nonce,32)||!validAction(x.action,paired))
      return respond(400,'bad_action');
    if(!fresh(x.at,now())||!authentic(work,callBytes(host,x,prefix),x.proof))return respond(401,'bad_proof');
   }
   let s=await db.session(x.ticket);
   if(!s||s.closed||s.expires<=now()||!equal(s.ticket,x.ticket))return respond(410,'gone');
   if(device&&!equal(s.device,hash(token)))return respond(403,'device_only');
   if(x.op==='cancel'){
    if(!fields(x,'op','ticket'))return respond(400,'bad_request');
    await db.cancel(s.ticket);return respond(200,'cancelled');
   }
   const id=x.ticket+':'+x.seq,q='q:'+id,a='a:'+id;
   const validJob=j=>j&&j.ticket===s.ticket&&j.seq===x.seq&&hex(j.nonce,32)&&validAction(j.action,paired)&&
     fresh(j.at,now())&&authentic(work,callBytes(host,j,prefix),j.proof);
   const validReply=(r,j)=>r&&r.ticket===s.ticket&&r.seq===x.seq&&r.nonce===j.nonce&&r.proof===j.proof&&
     resultOK(r.result,j.action,paired)&&authentic(s.pub,answerBytes(host,r,prefix),r.signature);
   if(x.op==='listen'){
    if(!fields(x,'op','ticket','seq'))return respond(400,'bad_request');
    if(paired&&s.live&&s.expires-now()<150000){
      s=await db.renew(x.ticket,hash(token),x.seq,now()+300000);
      if(!s)return respond(410,'gone');
    }
    const {data:job}=await db.wait(q,Math.min(12500,s.expires-now()),100,req.signal);
    if(!job)return respond(202,'waiting');
    if(now()>=s.expires||!validJob(job))return respond(410,'gone');
    if(paired)db.remember(q,job,Math.min(s.expires,job.at*1000+75000));
    return respond(200,'task',{job});
   }
   if(x.op==='reply'){
    if(!fields(x,'op','ticket','seq','nonce','proof','result','signature'))return respond(400,'bad_request');
    // 'listen' and 'reply' can land on different instances. A missing
    // regional entry is not evidence of an invalid receipt. Wait for the
    // original request, then run all the existing signature and content checks.
    let job=await db.lookup(q);
    if(paired&&!job){
      const found=await db.wait(q,Math.min(3400,s.expires-now()),100,req.signal);
      job=found.data;
    }
    function reject(status,reason){
      // The client only prints status numbers. The server log contains
      // no payload, key, signature, nonce or ticket.
      if(paired)console.warn('shadow_receipt',reason,'frame',x.seq+1);
      return respond(paired?status:400,paired?reason:'invalid_result');
    }
    if(now()>=s.expires||req.signal.aborted)return respond(410,'gone');
    if(!job)return reject(503,'request_unavailable');
    if(!validJob(job))return reject(428,'original_request_invalid');
    if(x.nonce!==job.nonce||x.proof!==job.proof)return reject(412,'request_mismatch');
    if(!resultOK(x.result,job.action,paired)){
      const r=x.result;
      if(r?.code==='ok'&&r.more===false&&job.action.offset===0&&
         ['read','run'].includes(job.action.tool)&&hex(r.rev,64)&&clean(r.output)&&
         r.rev!==hash(r.output))return reject(424,'digest_mismatch');
      return reject(422,'invalid_result');
    }
    if(!validReply(x,job))return reject(406,'invalid_receipt_signature');
    const old=await db.lookup(a);
    if(old)return old.signature===x.signature?respond(200,'delivered'):respond(409,'conflict');
    await db.progress(x.ticket,x.seq+1,s.expires);
    db.publish(a,x,Math.min(s.expires,now()+75000));
    return respond(200,'delivered');
   }
   if(requests.has(id))return respond(409,'busy');
   requests.add(id);
   try{
    const completed=await db.lookup(a);
    if(completed)return validReply(completed,x)?respond(200,'result',{answer:completed}):respond(409,'conflict');
    if(await db.latest(x.ticket,x.seq)!==x.seq)return respond(409,'conflict');
    const existing=await db.lookup(q);
    if(existing&&existing.proof!==x.proof)return respond(409,'busy');
    const until=Math.min(now()+75000,s.expires);
    db.publish(q,x,until);
    // Repopulate an evicted request under the identical cache key. The
    // original POST and its nonce/sequence stay unchanged. No second call.
    const timers=paired?[650,1900,3500].map(ms=>setTimeout(()=>{
      if(!req.signal.aborted)defer(db.refresh(q,x,until).catch(()=>{}));
    },ms)):[];
    let data;
    try{
      ({data}=await db.wait(a,Math.min(24000,s.expires-now()),65,req.signal));
    }finally{for(const t of timers)clearTimeout(t);}
    if(!data)return respond(504,'timeout');
    if(now()>=s.expires||!validReply(data,x))return respond(409,'wrong_result');
    return respond(200,'result',{answer:data});
   }finally{requests.delete(id)}
  }catch{return respond(503,'storage_error')}
 };
}
