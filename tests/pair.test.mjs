import test from 'node:test';
import assert from 'node:assert/strict';
import {createHash,generateKeyPairSync,sign,randomBytes} from 'node:crypto';
import {createStreamService,validAction,callBytes,answerBytes} from '../server/lib/stream.js';
import {simulated} from './memory.mjs';

const hex=n=>randomBytes(n).toString('hex');
const digest=s=>createHash('sha256').update(s).digest('hex');
const host='https://test-probe.vercel.app';
const keys=()=>{
 const {privateKey,publicKey}=generateKeyPairSync('ed25519');
 return {pub:Buffer.from(publicKey.export({format:'jwk'}).x,'base64url').toString('hex'),
  sign:msg=>sign(null,Buffer.from(msg),privateKey).toString('hex')};
};
const write={offset:0,more:false,tool:'write',file:'draft.txt',base:'new',preset:'',text:'值班笔记 '+hex(12)};
function rig({owner=hex(32),store=simulated(),map=new Map()}={}){
 let ms=Date.now();
 const work=keys(),gtk=keys();
 let missing=0;
 const cache={async get(k){
  const val=map.get(k);
  if(missing>0 && val && JSON.parse(val.data)?.value?.op==='call'){missing--;return null}
  return val;
 },async set(k,v){map.set(k,v);}};
 const handler=()=>createStreamService({paired:true,env:{PROBE_KEY:owner,WORK_PUBLIC_KEY:keys().pub},
  store,cache,defer:p=>p.catch(()=>{}),now:()=>ms});
 const left=handler(),right=handler();
 async function request(body,token,target=token?right:left){
  const headers={'Content-Type':'application/json'};
  if(token){headers.Origin=host;headers.Authorization='Bearer '+token;}
  const res=await target(new Request(host+'/api/text/v3',{method:'POST',headers,body:JSON.stringify({work:work.pub,...body})}));
  const data=await res.json();
  assert.equal(data.v,12);
  assert.equal(JSON.stringify(data).includes(owner),false);
  return {code:res.status,...data};
 }
 const until=Math.floor(ms/1000)+600;
 const open=()=>request({op:'open',pub:gtk.pub,until},owner);
 const discover=()=>{
  const nonce=hex(16),at=Math.floor(ms/1000);
  return request({op:'discover',at,nonce,proof:work.sign(['shadow-text/3/discover',host,at,nonce].join('\n'))});
 };
 const call=(ticket,seq=0,action=write)=>{
  const job={op:'call',ticket,seq,nonce:hex(16),at:Math.floor(ms/1000),action};
  return {...job,proof:work.sign(callBytes(host,job,'shadow-text/3/'))};
 };
 const reply=({ticket,seq,nonce,proof},result)=>{
  const a={op:'reply',ticket,seq,nonce,proof,result};
  return {...a,signature:gtk.sign(answerBytes(host,a,'shadow-text/3/'))};
 };
 return {request,work,owner,until,open,discover,call,reply,store,gtk,advance:n=>ms+=n,third:handler(),evict:()=>{for(const [k,v] of map.entries()){if(JSON.parse(v.data)?.value?.op==='call')map.delete(k)}},miss:n=>missing=n};
}
test('v3 validates text schema',()=>{
 assert.ok(validAction(write));
 assert.ok(validAction({...write,text:'x'.repeat(131072)}));
 const run={...write,tool:'run',base:'',text:'',preset:'stats'};
 assert.ok(validAction(run));
 for(const action of [{...run,argv:[]},{...run,preset:'other'},{...run,file:'../draft.txt'},
   {...write,file:'input.txt'},{...write,text:'中'.repeat(43691)},{...write,text:'\u0000'},
   {...write,offset:-1},{...write,offset:1.2},{...write,more:'yes'},{...run,more:true},{...write,base:''},{...write,text:'\ud800'},{...write,file:'draft.txt\n'},null]) {
   assert.ok(!validAction(action));
 }
});
test('v3 signed roundtrip, separate instances and one-time consumption after cancellation',async()=>{
 const {open,request,discover,call,reply,store}=rig();
 assert.equal((await discover()).status,'idle');
 const {ticket,device}=await open();
 const job=call(ticket);
 const waiting=request({op:'listen',seq:0,ticket},device);
 const pending=request(job);
 const task=await waiting;
 assert.deepEqual(task.job,job);
 const receipt=reply(job,{code:'ok',output:'',rev:digest(write.text),exit:-1,ms:4,more:false});
 assert.equal((await request({...receipt,signature:hex(64)},device)).code,406);
 assert.equal((await request({...receipt,result:{...receipt.result,output:write.text}},device)).code,422);
 assert.equal((await request(receipt,device)).status,'delivered');
 assert.deepEqual((await pending).answer,receipt);
 assert.equal((await discover()).seq,1);
 assert.deepEqual((await request(job)).answer,receipt);
 assert.equal((await request(call(ticket))).code,409);
 assert.equal(store.records.size,1);
 const stored=JSON.stringify([...store.records.values()]);
 assert.ok(!stored.includes(write.text)&&!stored.includes(device)&&!stored.includes(job.proof));
 assert.equal((await request({op:'cancel',ticket},device)).status,'cancelled');
 assert.equal((await discover()).code,410);
 assert.equal((await open()).status,'invite_used');
 assert.equal((await request(call(ticket,1))).code,410);
});
test('v3 isolates new agents, rejects reuse, old protocols, and forged or expired invitations',async()=>{
 const {request,owner,work,until,gtk,call,open,advance,discover}=rig();
 const other=keys();
 const reg={op:'open',pub:gtk.pub,until};
 assert.equal((await request(reg)).code,403);
 assert.equal((await request(reg,hex(32))).code,401);
 assert.equal((await request({...reg,work:'wrong'},owner)).code,400);
 assert.equal((await request({...reg,until:until-605},owner)).code,410);
 assert.equal((await request({...reg,until:until+300},owner)).code,410);
 const race=await Promise.all([open(),open()]);
 assert.deepEqual(race.map(r=>r.code).sort(),[201,409]);
 const {ticket,device}=race.find(r=>r.code===201);
 const two=await request({...reg,work:other.pub},owner);
 assert.equal(two.code,201);
 assert.notEqual(ticket,two.ticket);
 assert.equal((await discover()).ticket,ticket);
 assert.equal((await request({...call(ticket),work:other.pub})).code,401);
 assert.equal((await request(call(two.ticket))).code,410);
 const original=call(ticket);
 assert.equal((await request({...original,proof:work.sign(callBytes(host,original))})).code,401);
 assert.equal((await request({op:'cancel',ticket},two.device)).code,403);
 assert.equal((await request({op:'cancel',ticket:two.ticket,work:other.pub},device)).code,403);
 advance(605000);
 assert.equal((await request({...reg,work:keys().pub},owner)).code,410);
 assert.equal((await discover()).ticket,ticket);
 advance(300000);
 assert.equal((await request(call(ticket))).code,410);
});

test('v3 recovers when receipt instance briefly cannot find a read job',async()=>{
 const {open,request,discover,call,reply,miss,third}=rig();
 const {ticket,device}=await open();
 const file='a'.repeat(131071)+'🌕 跨块校验通过\n';
 const action={tool:'read',file:'draft.txt',preset:'',base:'',text:'',offset:131071,more:false};
 const job=call(ticket,0,action);
 const pending=request(job);
 const task=await request({op:'listen',ticket,seq:0},device);
 assert.deepEqual(task.job,job);
 const answer=reply(job,{code:'ok',output:'🌕 跨块校验通过\n',rev:digest(file),exit:-1,ms:0,more:false});
 miss(2);
 const res=await request(answer,device,third);
 assert.equal(res.code,200);
 assert.deepEqual((await pending).answer,answer);
 assert.equal((await discover()).seq,1);
});
test('v3 handles eviction before read receipt without re-executing a request',async()=>{
 const {open,request,discover,call,reply,evict,third}=rig();
 const {ticket,device}=await open();
 const payload='Shadow Agent 0.12.0 012345abcdef\n你好，Arch 与 Windows！\n';
 assert.equal(Buffer.byteLength(payload),62);
 const job=call(ticket,0,{tool:'read',file:'draft.txt',base:'',text:'',offset:0,more:false,preset:''});
 const pending=request(job);
 const task=await request({op:'listen',ticket,seq:0},device);
 assert.deepEqual(task.job,job);
 const res=reply(job,{code:'ok',output:payload,rev:digest(payload),exit:-1,ms:0,more:false});
 assert.equal((await request({...res,nonce:hex(16)},device,third)).code,412);
 const changed=reply(job,{...res.result,rev:digest('different')});
 assert.equal((await request(changed,device,third)).code,424);
 assert.equal((await discover()).seq,0);
 evict();
 assert.equal((await request(res,device,third)).status,'delivered');
 assert.deepEqual((await pending).answer,res);
 assert.equal((await discover()).seq,1);
 assert.equal((await request(res,device)).status,'delivered');
 assert.equal((await discover()).seq,1);
});
test('v3 never accepts an unbound receipt when the original request is absent',async()=>{
 const {open,request,discover,call,reply}=rig();
 const {ticket,device}=await open();
 const fake=reply(call(ticket),{code:'ok',output:'',rev:digest(write.text),exit:-1,ms:4,more:false});
 const res=await request(fake,device);
 assert.equal(res.status,'request_unavailable');
 assert.equal(res.code,503);
 assert.equal((await discover()).seq,0);
});
test('project paths and fixed job presets are only available on paired API',()=>{
 const a={...write,file:'project/src/样例.cpp'};
 assert.ok(validAction(a,true));assert.ok(!validAction(a,false));
 for(const file of ['project/..','project/../x.py','project/.env','project/src//x.py','/x','project/CON.txt','project/aux.h','project/a.txt\n','project/a\\b.py','project/a '])
  assert.ok(!validAction({...a,file},true),file);
 for(const preset of ['build','test','job']){
  const job={...a,tool:'run',preset,file:'',text:'',base:''};
  assert.ok(validAction(job,true));assert.ok(!validAction(job,false));
  assert.ok(!validAction({...job,file:'project/run.py'},true));
  assert.ok(!validAction({...job,argv:['ls']},true));
 }
});
test('only the device renews a live session, past 15 minutes, cancel is final',async()=>{
 const {request,discover,call,reply,gtk,until,owner,advance}=rig();
 const {ticket,device,live}=await request({op:'open',pub:gtk.pub,until,live:true},owner)
 assert.ok(live);
 for(let seq=0;seq<8;seq++){
  advance(161000);
  const listen={op:'listen',ticket,seq};
  assert.equal((await request(listen,hex(32))).code,403);
  const job=call(ticket,seq),listening=request(listen,device),pending=request(job);
  assert.equal((await listening).status,'task');
  const r=reply(job,{code:'ok',output:'',rev:digest(write.text),exit:-1,ms:1,more:false});
  assert.equal((await request(r,device)).code,200);
  assert.equal((await pending).code,200);
  assert.equal((await discover()).seq,seq+1);
 }
 assert.equal((await request({op:'cancel',ticket},device)).code,200);
 assert.equal((await request({op:'listen',ticket,seq:8},device)).code,410);
 assert.equal((await discover()).code,410);
});
test('sender cannot keep an offline device alive by discovering',async()=>{
 const {request,discover,call,gtk,until,owner,advance}=rig();
 const {ticket,device}=await request({op:'open',pub:gtk.pub,until,live:true},owner);
 advance(210000);assert.equal((await discover()).ticket,ticket);
 advance(91000);assert.equal((await request(call(ticket))).code,410);
 assert.equal((await request({op:'listen',ticket,seq:0},device)).code,410);
});
test('media is read-only and bound to a device-selected identifier',()=>{
 const a={...write,tool:'media',file:'m1',text:'',base:'',preset:'raw'};
 assert.ok(validAction(a,true));assert.ok(!validAction(a,false));
 for(const item of [{file:'project/x.png'},{file:'../photo.png'},{file:'/etc/passwd'},{file:'m1\n'},{offset:9},{preset:'open'},{text:'write'},{file:'m0'},{preset:'audio',offset:-1},{preset:'frame',offset:604800001}]){
  assert.ok(!validAction({...a,...item},true),JSON.stringify(item));
 }
});

test('media directory uses session IDs and signed pages only on paired protocol',()=>{
 const base={...write,tool:'media',file:'d'+hex(12),preset:'info',base:'',text:''};
 assert(validAction(base,true));
 assert(!validAction(base,false));
 assert(validAction({...base,preset:'checksum'},true));
 for(const file of ['d','../photo.jpg','/tmp/video.mp4','m1','d'+hex(13)])
   assert(!validAction({...base,file},true));
 assert(!validAction({...base,offset:1},true));
 const page={...base,tool:'run',file:'',preset:'media',offset:131072};
 assert(validAction(page,true));
 assert(!validAction(page,false));
 assert(!validAction({...page,file:'project/foo'},true));
});

test('folder selectors and bounded batched tool calls are paired-only',()=>{
 const read={...write,tool:'read',base:'',file:'@r2/project/main.py',text:''};
 const list={...read,tool:'list',file:'@r1/'};
 const media={...read,tool:'media',file:'@r3/d'+hex(12),preset:'frame',offset:3000};
 const batch={...read,tool:'batch',file:'',text:JSON.stringify([list,read,media])};
 for(const a of [list,read,media,batch]){
  assert(validAction(a,true));
  assert(!validAction(a,false));
 }
 for(const file of ['@r0/project/a.py','@r01/project/main.py','@r1/@r2/project/main.py','@r2/project/../file.py','/tmp/main.py'])
  assert(!validAction({...read,file},true));
 for(const calls of [[],[batch],[list,{...read,offset:1}],[{...write,more:true}],Array(33).fill(read)])
  assert(!validAction({...batch,text:JSON.stringify(calls)},true));
 assert(validAction({...batch,offset:12,base:hex(32),text:''},true));
 assert(!validAction({...batch,offset:12},true));
});
test('media upload frames are signed, bounded and never executable tool requests',()=>{
 const bytes=Buffer.from('fixture');
 const put={...write,tool:'put',file:'@r2/新图/样图 (1).png',base:digest(bytes),text:bytes.toString('base64')};
 assert(validAction(put,true));assert(!validAction(put,false));
 for(const file of ['../file.png','@r1//x.jpg','@r1/.ssh/a.jpg','script.sh','folder/hello.ts','@r2/bad\\img.png'])
   assert(!validAction({...put,file},true));
 for(const a of [{text:'bad'},{offset:1},{more:true},{base:'new'},{preset:'raw'}])assert(!validAction({...put,...a},true));
 assert(!validAction({...put,tool:'batch',file:'',base:'',text:JSON.stringify([put])},true));
 for(const tool of ['admin','sudo','exec','polkit'])assert(!validAction({...put,tool},true));
});

test('admin requests are paired, unscoped and non-batchable',()=>{
 const a={...write,tool:'admin',file:hex(16),preset:'verify-admin',base:'',text:''};
 assert(!validAction(a,false));
 for(const preset of ['verify-admin','cancel','status'])assert(validAction({...a,preset},true));
 for(const bad of [{file:'@r1/'+a.file},{preset:'shell'},{text:'cmd'},{base:'new'},{offset:1},{more:true},{args:[]}])
   assert(!validAction({...a,...bad},true));
 assert(!validAction({...a,tool:'batch',file:'',preset:'',text:JSON.stringify([a])},true));
});

test('proposals are inert, isolated signed documents',()=>{
 const draft={...write,tool:'admin',file:hex(16),preset:'propose',base:'',text:JSON.stringify(['/usr/bin/uname','-r'])};
 assert(validAction(draft,true));assert(!validAction(draft,false));
 for(const bad of [{preset:'status'},{preset:'verify-admin'},{file:'@r2/'+draft.file},{base:'new'},{more:true},{offset:1}])
   assert(!validAction({...draft,...bad},true));
 for(const argv of [[],['uname'],['/usr/bin/../bin/uname'],['/usr/bin/uname',null],['/usr/bin/uname','\n'],['/usr/bin/uname','a'.repeat(4096)]])
   assert(!validAction({...draft,text:JSON.stringify(argv)},true));
 assert(!validAction({...draft,tool:'batch',file:'',preset:'',text:JSON.stringify([draft])},true));
});

test('project file removal needs a project name and a reviewed revision',()=>{
 const a={...write,tool:'remove',file:'@r2/project/sub/a.txt',base:hex(32),text:''};
 assert(validAction(a,true));assert(!validAction(a,false));
 for(const b of [{file:'draft.txt'},{file:'project/../a.txt'},{text:'extra'},{base:'new'},{more:true},{offset:2}])
  assert(!validAction({...a,...b},true));
});


test('only standalone paired calls can submit a project program',()=>{
 const p={...write,tool:'process',file:'@r2/'+hex(16),base:'',preset:'start',text:JSON.stringify(['python3','main.py'])};
 assert(validAction(p,true));assert(!validAction(p,false));
 for(const preset of ['status','cancel'])assert(validAction({...p,preset,text:''},true));
 for(const o of [{preset:'cancel'},{more:true},{offset:1},{base:'new'},{file:'../path'},{text:'[null]'},{text:'[]'},{text:'[""]'}])
  assert(!validAction({...p,...o},true));
 assert(!validAction({...p,tool:'batch',file:'',preset:'',text:JSON.stringify([p])},true));
});
test('two live agents use one relay without crossing tasks, receipts or cancellation',async()=>{
 const shared={owner:hex(32),store:simulated(),map:new Map()};
 const agents=[rig(shared),rig(shared)];
 const grants=await Promise.all(agents.map(a=>a.open()));
 assert.notEqual(grants[0].ticket,grants[1].ticket);
 const round=async(i,seq)=>{
  const a=agents[i],{ticket,device}=grants[i];
  const text='agent '+i+' round '+seq;
  const job=a.call(ticket,seq,{...write,text});
  const listen=a.request({op:'listen',ticket,seq},device);
  const pending=a.request(job);
  assert.deepEqual((await listen).job,job);
  const receipt=a.reply(job,{code:'ok',output:'',rev:digest(text),exit:-1,ms:4,more:false});
  assert.equal((await a.request(receipt,device)).status,'delivered');
  assert.deepEqual((await pending).answer,receipt);
 };
 await Promise.all([round(0,0),round(1,0)]);
 assert.equal((await agents[0].request({op:'cancel',ticket:grants[0].ticket},grants[0].device)).status,'cancelled');
 assert.equal((await agents[0].discover()).code,410);
 assert.equal((await agents[1].discover()).seq,1);
 await round(1,1);
 assert.equal((await agents[1].discover()).seq,2);
});
