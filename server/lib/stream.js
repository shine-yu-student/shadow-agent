// Signed session actions. A proposal is inert text for local review, with no execution result.
import {createHash,createHmac,randomBytes,timingSafeEqual,createPublicKey,verify} from 'node:crypto';
import {makeCache} from './probe-cache.js';
import {peer} from './peer.js';

const hex=(s,n)=>typeof s==='string' && s.length===n && /^[a-f0-9]+$/.test(s);
const hash=s=>createHash('sha256').update(s).digest('hex');
const equal=(a,b)=>hex(a,64)&&hex(b,64)&&timingSafeEqual(Buffer.from(a),Buffer.from(b));
const fields=(x,...names)=>x && typeof x==='object'&&!Array.isArray(x) &&
 Object.keys(x).length===names.length && names.every(k=>Object.hasOwn(x,k));
const seq=n=>Number.isSafeInteger(n)&&n>=0;
const FRAME=128*1024, WIRE=8*FRAME;
const fresh=(at,now)=>Number.isSafeInteger(at)&&Math.abs(now/1000-at)<75;
const clean=s=>typeof s==='string' && Buffer.byteLength(s,'utf8')<=FRAME &&
 Buffer.from(s).toString()===s && !/[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]/.test(s);
const project=file=>typeof file==='string'&&file.startsWith('project/')&&
 Buffer.byteLength(file)<=240&&file.slice(8).split('/').every(p=>
 /^[A-Za-z0-9_\u4e00-\u9fff][A-Za-z0-9_+ .\u4e00-\u9fff-]*$/.test(p)&&
 !/[. ]$/.test(p)&&!/^(con|prn|aux|nul|com[0-9]|lpt[0-9]) *(\.|$)/i.test(p));
const readable=(file,extended)=>extended&&project(file)||['input.txt','draft.txt','result.txt'].includes(file);
const signPrefix='shadow-text/2/';
const pairPrefix='shadow-text/3/';
const allowedOrigin=/^https:\/\/[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.vercel\.app$/;

function proposal(text){
 if(!clean(text)||Buffer.byteLength(text)>4096)return false;
 let argv;
 try{argv=JSON.parse(text)}catch{return false}
 return Array.isArray(argv)&&argv.length>=1&&argv.length<=64&&
  argv.every(s=>typeof s==='string'&&Buffer.from(s).toString()===s&&!/[\p{C}\p{Zl}\p{Zp}]/u.test(s))&&
  /^\/usr\/bin\/[A-Za-z0-9_+][A-Za-z0-9_.+-]*$/.test(argv[0]);
}

export function validAction(a,extended=false){
 if(!fields(a,'tool','file','preset','base','text','offset','more')||!seq(a.offset)||typeof a.more!=='boolean')return false;
 const {tool,preset,base,text,offset,more}=a;
 if(tool==='admin'&&preset==='propose')return extended&&hex(a.file,32)&&base===''&&!more&&offset===0&&proposal(text);
 if(tool==='admin')return extended&&hex(a.file,32)&&base===''&&text===''&&!more&&offset===0&&
   ['verify-admin', 'flush-dns', 'enable-ntp', 'restart-resolver', 'restart-timesync', 'restart-bluetooth', 'restart-printing', 'sync-journal', 'kernel-warnings', 'status', 'cancel'].includes(preset);
 if(tool==='batch'){
   if(!extended||a.file!==''||preset!==''||more)return false;
   if(offset>0)return text===''&&hex(base,64);
   if(base!==''||!clean(text))return false;
   let calls;
   try { calls=JSON.parse(text); } catch {return false;}
   return Array.isArray(calls)&&calls.length>0&&calls.length<=32&&calls.every(c=>
     c&&c.tool!=='process'&&c.tool!=='admin'&&c.tool!=='put'&&c.tool!=='batch'&&!c.more&&(c.tool==='media'?['frame','audio'].includes(c.preset):c.offset===0)&&validAction(c,true));
 }
 if(typeof a.file!=='string')return false;
 const file=extended?a.file.replace(/^@r[1-9][0-9]{0,8}\//,''):a.file;
 if(tool==='process'){
  if(!extended||!hex(file,32)||base!==''||more||offset!==0)return false;
  if(['status','cancel'].includes(preset))return text==='';
  if(preset!=='start'||!clean(text)||Buffer.byteLength(text)>16384)return false;
  let argv;
  try{argv=JSON.parse(text)}catch{return false}
  return Array.isArray(argv)&&argv.length>0&&argv.length<=128&&argv[0]!==''&&
    argv.every(s=>typeof s==='string'&&Buffer.from(s).toString()===s&&!/[\x00\ufffd]/u.test(s));
 }
 if(tool==='put'){
   if(!extended||preset!==''||!hex(base,64)||offset%393216!==0||typeof text!=='string'||!text||text.length>524288||
     !clean(file)||Buffer.byteLength(file)>1024||file.startsWith('@')||/[\\:\p{Cc}\p{Cf}]/u.test(file)||
     !file.split('/').every(p=>p&&p.trim()===p&&!p.startsWith('.')&&!p.endsWith('.')&&Buffer.byteLength(p)<=255&&!/^shadow-(backup-|[a-f0-9]{12}$)/i.test(p))||
     !/\.(?:jpe?g|png|webp|gif|bmp|avif|heic|heif|tiff?|jxl|wav|mp3|flac|m4a|opus|ogg|aac|wma|aiff?|oga|alac|mka|weba|mp4|mkv|webm|mov|avi|m4v|mpeg|mpg|m2ts|flv|wmv|3gp|3g2|ogv|mts)$/i.test(file))return false;
   const chunk=Buffer.from(text,'base64');
   return (!more||chunk.length===393216)&&chunk.toString('base64')===text;
 }
 if(tool==='remove')return extended&&project(file)&&hex(base,64)&&text===''&&preset===''&&!more&&offset===0;
 if(tool==='write')return (['draft.txt','result.txt'].includes(file)||extended&&project(file))&&preset===''&&
   (base==='new'||hex(base,64))&&clean(text)&&(text!==''||!more&&offset===0);
 if(base!==''||text!==''||more)return false;
 if(tool==='media')return extended&&typeof file==='string'&&/^(?:m[1-9][0-9]?|d[0-9a-f]{24})$/.test(file)&&
  (['info','checksum'].includes(preset)&&offset===0&&file.startsWith('d')||preset==='raw'&&offset%393216===0||['frame','audio'].includes(preset)&&offset<=604800000);
 if(tool==='read')return preset===''&&readable(file,extended);
 if(tool==='list')return preset===''&&file===''&&(extended||offset===0);
 return tool==='run' && (extended&&preset==='media'&&file===''||(preset==='version'||extended&&['build','test','job','scope','refresh'].includes(preset))&&file===''&&offset===0 ||
   (preset==='sort'||preset==='stats'&&offset===0)&&readable(file,extended));
}
function resultOK(r,a,extended){
 if(!fields(r,'code','output','rev','exit','ms','more')||!(a.tool==='media'?typeof r.output==='string'&&r.output.length<=524288:clean(r.output))||typeof r.more!=='boolean'||
   !Number.isInteger(r.ms)||r.ms<0||r.ms>30000)return false;
 if(r.code!=='ok')return ['conflict','io_error','denied','stopped','not_shared','command_failed'].includes(r.code)
  &&r.exit===-1&&r.rev===''&&r.output===''&&!r.more;
 if(r.exit!==(a.tool==='run'?0:-1))return false;
 if(a.tool==='media'){
  if(!extended||!hex(r.rev,64)||!r.output||r.more&&(a.preset!=='raw'||r.output.length!==524288))return false;
  const bytes=Buffer.from(r.output,'base64');
  return (!r.more||bytes.length===393216)&&bytes.toString('base64')===r.output&&hash(bytes)===r.rev;
 }
 if(a.tool==='list'){
  if(extended&&(r.more||a.offset>0)){
   const body=r.more?r.output.slice(0,-1):r.output;
   return hex(r.rev,64)&&(!r.more||r.output.endsWith('\n'))&&body.split('\n').every(project);
  }
  return !r.more&&r.rev===''&&(!r.output||r.output.split('\n').every(f=>readable(f,extended)));
 }
 if(a.tool==='admin'||a.tool==='process')return extended&&!r.more&&r.rev===hash(r.output);
 if(a.tool==='put')return extended&&r.output===''&&r.more===a.more&&r.rev===(a.more?'':a.base);
 if(a.tool==='remove')return extended&&r.output===''&&!r.more&&r.rev===a.base;
 if(a.tool==='write')return r.output===''&&r.more===a.more&&
   (r.more?r.rev==='':hex(r.rev,64)&&(a.offset>0||r.rev===hash(a.text)));
 if(r.more&&(!r.output||a.tool==='run'&&a.preset!=='sort'&&a.preset!=='media'))return false;
 return hex(r.rev,64)&&(r.more||a.offset>0||r.rev===hash(r.output));
}
export const callBytes=(host,x,prefix=signPrefix)=>[prefix+'call',host,x.ticket,x.seq,x.at,x.nonce,
 x.action.tool,x.action.file,x.action.preset,x.action.base,x.action.offset,x.action.more,hash(x.action.text)].join('\n');
export const answerBytes=(host,x,prefix=signPrefix)=>[prefix+'answer',host,x.ticket,x.seq,x.nonce,x.proof,
 x.result.code,x.result.rev,x.result.exit,x.result.ms,x.result.more,hash(x.result.output)].join('\n');
function authentic(pub,payload,proof){
 if(!hex(pub,64)||!hex(proof,128))return false;
 const key=createPublicKey({format:'jwk',key:{kty:'OKP',crv:'Ed25519',x:Buffer.from(pub,'hex').toString('base64url')}});
 return verify(null,Buffer.from(payload),key,Buffer.from(proof,'hex'));
}
async function bounded(req){
 if(req.headers.get('content-type')?.split(';')[0]!=='application/json'||!req.body||
    Number(req.headers.get('content-length'))>WIRE)return null;
 try{
  const reader=req.body.getReader(),chunks=[];let n=0;
  while(true){
   const part=await reader.read();if(part.done)break;
   n+=part.value.length;
   if(n>WIRE){await reader.cancel();return null;}
   chunks.push(part.value);
  }
  const bytes=Buffer.concat(chunks);
  const body=JSON.parse(new TextDecoder('utf-8',{fatal:true}).decode(bytes));
  return body&&typeof body==='object'&&!Array.isArray(body)?body:null;
 }catch{return null;}
}
export function createStreamService({env,store,now=Date.now,cache,defer,paired=false}){
 const prefix=paired?pairPrefix:signPrefix;
 const scope=makeCache({cache,store,now,defer,volatile:true,stream:true});
 const requests=new Set();
 return async function text(req){
  const host=new URL(req.url).origin;
  const origin=req.headers.get('origin');
  const secret=env.PROBE_KEY,legacyKey=env.WORK_PUBLIC_KEY??peer;
  const respond=(status,tag,extra={})=>Response.json({v:paired?12:11,status:tag,...extra},{status,
    headers:{'Cache-Control':'private, no-store','X-Content-Type-Options':'nosniff'}});
  if(!allowedOrigin.test(host)||origin!==null&&origin!==host)return respond(403,'wrong_origin');
  if(!store.configured||!hex(secret,64)||(!paired&&!hex(legacyKey,64)))return respond(503,'not_configured');
  if(req.method==='GET')return respond(200,'ready',paired?{pairing:1,...(['Shadow-Text/0.13','Shadow-Text/0.14','Shadow-Text/0.15','Shadow-Text/0.16','Shadow-Text/0.17','Shadow-Text/0.18','Shadow-Text/0.19'].includes(req.headers.get('user-agent'))?{live:true}:{})}:{peer:hash(legacyKey).slice(0,12)});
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
