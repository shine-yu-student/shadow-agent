// Fixed, session-scoped text tools only. The service has no opaque payload,
// executable path, argv, remote URL, system path, or shell operation.
import {createHash,createHmac,randomBytes,timingSafeEqual,createPublicKey,verify} from 'node:crypto';
import {makeCache} from './probe-cache.js';
import {peer} from './peer.js';

const hex=(s,n)=>typeof s==='string' && s.length===n && /^[a-f0-9]+$/.test(s);
const hash=s=>createHash('sha256').update(s).digest('hex');
const equal=(a,b)=>hex(a,64)&&hex(b,64)&&timingSafeEqual(Buffer.from(a),Buffer.from(b));
const fields=(x,...names)=>x && typeof x==='object'&&!Array.isArray(x) &&
 Object.keys(x).length===names.length && names.every(k=>Object.hasOwn(x,k));
const seq=n=>Number.isSafeInteger(n)&&n>=0&&n<10;
const fresh=(at,now)=>Number.isSafeInteger(at)&&Math.abs(now/1000-at)<75;
const clean=s=>typeof s==='string' && Buffer.byteLength(s,'utf8')<=4096 &&
 Buffer.from(s).toString()===s && !/[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]/.test(s);
const readable=file=>['input.txt','draft.txt','result.txt'].includes(file);
const signPrefix='shadow-text/1/';
const allowedOrigin=/^https:\/\/[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.vercel\.app$/;

export function validAction(a){
 if(!fields(a,'tool','file','preset','base','text'))return false;
 const {tool,file,preset,base,text}=a;
 if(tool==='write')return ['draft.txt','result.txt'].includes(file)&&preset===''&&
   (base==='new'||hex(base,64))&&clean(text);
 if(base!==''||text!=='')return false;
 if(tool==='read')return preset===''&&readable(file);
 if(tool==='list')return preset===''&&file==='';
 return tool==='run' && (preset==='version'&&file==='' ||
   ['stats','sort'].includes(preset)&&readable(file));
}
function resultOK(r,a){
 if(!fields(r,'code','output','rev','exit','ms')||!clean(r.output)||
   !Number.isInteger(r.ms)||r.ms<0||r.ms>30000)return false;
 if(r.code!=='ok')return ['conflict','io_error','denied','stopped','not_shared','command_failed'].includes(r.code)
  &&r.exit===-1&&r.rev===''&&r.output==='';
 if(a.tool==='run')return r.exit===0 && r.rev==='';
 if(r.exit!==-1)return false;
 if(a.tool==='list')return r.rev===''&&(!r.output||r.output.split('\n').every(readable));
 if(a.tool==='read')return r.rev===hash(r.output);
 return a.tool==='write'&&r.rev===hash(a.text)&&r.output==='';
}
export const callBytes=(host,x)=>[signPrefix+'call',host,x.ticket,x.seq,x.at,x.nonce,
 x.action.tool,x.action.file,x.action.preset,x.action.base,hash(x.action.text)].join('\n');
export const answerBytes=(host,x)=>[signPrefix+'answer',host,x.ticket,x.seq,x.nonce,x.proof,
 x.result.code,x.result.rev,x.result.exit,x.result.ms,hash(x.result.output)].join('\n');
function authentic(pub,payload,proof){
 if(!hex(pub,64)||!hex(proof,128))return false;
 const key=createPublicKey({format:'jwk',key:{kty:'OKP',crv:'Ed25519',x:Buffer.from(pub,'hex').toString('base64url')}});
 return verify(null,Buffer.from(payload),key,Buffer.from(proof,'hex'));
}
async function bounded(req){
 if(req.headers.get('content-type')?.split(';')[0]!=='application/json'||!req.body||
    Number(req.headers.get('content-length'))>32768)return null;
 try{
  const reader=req.body.getReader(),chunks=[];let n=0;
  while(true){
   const part=await reader.read();if(part.done)break;
   n+=part.value.length;
   if(n>32768){await reader.cancel();return null;}
   chunks.push(part.value);
  }
  const bytes=Buffer.concat(chunks);
  const body=JSON.parse(new TextDecoder('utf-8',{fatal:true}).decode(bytes));
  return body&&typeof body==='object'&&!Array.isArray(body)?body:null;
 }catch{return null;}
}
export function createTextService({env,store,now=Date.now,cache,defer}){
 const scope=makeCache({cache,store,now,defer,volatile:true});
 const requests=new Set();
 return async function text(req){
  const host=new URL(req.url).origin;
  const origin=req.headers.get('origin');
  const secret=env.PROBE_KEY,work=env.WORK_PUBLIC_KEY??peer;
  const respond=(status,tag,extra={})=>Response.json({v:10,status:tag,...extra},{status,
    headers:{'Cache-Control':'private, no-store','X-Content-Type-Options':'nosniff'}});
  if(!allowedOrigin.test(host)||origin!==null&&origin!==host)return respond(403,'wrong_origin');
  if(!store.configured||!hex(secret,64)||!hex(work,64))return respond(503,'not_configured');
  if(req.method==='GET')return respond(200,'ready',{peer:hash(work).slice(0,12)});
  if(req.method!=='POST')return respond(405,'post_required');
  const x=await bounded(req);if(!x)return respond(400,'bad_request');
  const auth=req.headers.get('authorization')||'';
  const token=auth.startsWith('Bearer ')?auth.slice(7):'';
  const key=createHmac('sha256',Buffer.from(secret,'hex')).update('text.v1:'+host+':'+work).digest();
  const db=scope(key);
  const device=['open','listen','reply','cancel'].includes(x.op);
  if(device){
    if(origin!==host||!hex(token,64))return respond(403,'device_only');
  }else if(origin!==null||auth||!['discover','call'].includes(x.op))return respond(403,'work_only');
  try{
   if(x.op==='open'){
    if(!equal(token,secret))return respond(401,'bad_key');
    if(!fields(x,'op','pub')||!hex(x.pub,64))return respond(400,'bad_request');
    const ticket=randomBytes(32).toString('hex'),bearer=randomBytes(32).toString('hex'),expires=now()+300000;
    await db.activate({ticket,pub:x.pub,device:hash(bearer),expires});
    await db.progress(ticket,0,expires);
    return respond(201,'open',{ticket,device:bearer,expires,work});
   }
   if(x.op==='discover'){
    if(!fields(x,'op','at','nonce','proof')||!hex(x.nonce,32)||!fresh(x.at,now())||
       !authentic(work,[signPrefix+'discover',host,x.at,x.nonce].join('\n'),x.proof))return respond(401,'bad_proof');
    const s=await db.session();
    if(!s||s.closed||s.expires<=now())return respond(200,'idle');
    const i=await db.latest(s.ticket);
    if(!seq(i))return respond(200,'idle');
    return respond(200,'open',{ticket:s.ticket,pub:s.pub,seq:i,expires:s.expires});
   }
   if(!hex(x.ticket,64)||x.op!=='cancel'&&!seq(x.seq))return respond(400,'bad_request');
   if(x.op==='call'){
    if(!fields(x,'op','ticket','seq','at','nonce','action','proof')||!hex(x.nonce,32)||!validAction(x.action))
      return respond(400,'bad_action');
    if(!fresh(x.at,now())||!authentic(work,callBytes(host,x),x.proof))return respond(401,'bad_proof');
   }
   const s=await db.session(x.ticket);
   if(!s||s.closed||s.expires<=now()||!equal(s.ticket,x.ticket))return respond(410,'gone');
   if(device&&!equal(s.device,hash(token)))return respond(403,'device_only');
   if(x.op==='cancel'){
    if(!fields(x,'op','ticket'))return respond(400,'bad_request');
    await db.cancel(s.ticket);return respond(200,'cancelled');
   }
   const id=x.ticket+':'+x.seq,q='q:'+id,a='a:'+id;
   const validJob=j=>j&&j.ticket===s.ticket&&j.seq===x.seq&&hex(j.nonce,32)&&validAction(j.action)&&
     fresh(j.at,now())&&authentic(work,callBytes(host,j),j.proof);
   const validReply=(r,j)=>r&&r.ticket===s.ticket&&r.seq===x.seq&&r.nonce===j.nonce&&r.proof===j.proof&&
     resultOK(r.result,j.action)&&authentic(s.pub,answerBytes(host,r),r.signature);
   if(x.op==='listen'){
    if(!fields(x,'op','ticket','seq'))return respond(400,'bad_request');
    const {data:job}=await db.wait(q,Math.min(12500,s.expires-now()),100,req.signal);
    if(!job)return respond(202,'waiting');
    if(now()>=s.expires||!validJob(job))return respond(410,'gone');
    return respond(200,'task',{job});
   }
   if(x.op==='reply'){
    if(!fields(x,'op','ticket','seq','nonce','proof','result','signature'))return respond(400,'bad_request');
    const job=await db.lookup(q);
    if(!validJob(job)||!validReply(x,job))return respond(400,'invalid_result');
    const old=await db.lookup(a);
    if(old)return old.signature===x.signature?respond(200,'delivered'):respond(409,'conflict');
    await db.progress(x.ticket,x.seq+1,s.expires);
    db.publish(a,x,s.expires);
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
    db.publish(q,x,Math.min(now()+30000,s.expires));
    const {data}=await db.wait(a,Math.min(16000,s.expires-now()),65,req.signal);
    if(!data)return respond(504,'timeout');
    if(now()>=s.expires||!validReply(data,x))return respond(409,'wrong_result');
    return respond(200,'result',{answer:data});
   }finally{requests.delete(id)}
  }catch{return respond(503,'storage_error')}
 };
}
