// Signed session actions. A proposal is inert text for local review, with no execution result.
import {createHash,createHmac,randomBytes,timingSafeEqual,createPublicKey,verify} from 'node:crypto';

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
function resultOK(r,a,extended,textHash=undefined){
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
   (r.more?r.rev==='':hex(r.rev,64)&&(a.offset>0||r.rev===(textHash??hash(a.text))));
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

export {hex,hash,equal,fields,seq,FRAME,WIRE,fresh,clean,resultOK,authentic,bounded,signPrefix,pairPrefix};
