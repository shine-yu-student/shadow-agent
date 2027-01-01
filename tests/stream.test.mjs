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
function rig(){
 let ms=Date.now();
 const work=keys(),gtk=keys(),owner=hex(32),store=simulated(),map=new Map();
 const cache={async get(k){return map.get(k);},async set(k,v){map.set(k,v);}};
 const handler=()=>createStreamService({env:{PROBE_KEY:owner,WORK_PUBLIC_KEY:work.pub},
  store,cache,defer:p=>p.catch(()=>{}),now:()=>ms});
 const left=handler(),right=handler();
 async function request(body,token,target=token?right:left){
  const headers={'Content-Type':'application/json'};
  if(token){headers.Origin=host;headers.Authorization='Bearer '+token;}
  const res=await target(new Request(host+'/api/text/v2',{method:'POST',headers,body:JSON.stringify(body)}));
  const data=await res.json();
  assert.equal(data.v,11);
  assert.equal(JSON.stringify(data).includes(owner),false);
  return {code:res.status,...data};
 }
 const open=()=>request({op:'open',pub:gtk.pub},owner);
 const discover=()=>{
  const nonce=hex(16),at=Math.floor(ms/1000);
  return request({op:'discover',at,nonce,proof:work.sign(['shadow-text/2/discover',host,at,nonce].join('\n'))});
 };
 const call=(ticket,seq=0,action=write)=>{
  const job={op:'call',ticket,seq,nonce:hex(16),at:Math.floor(ms/1000),action};
  return {...job,proof:work.sign(callBytes(host,job))};
 };
 const reply=({ticket,seq,nonce,proof},result)=>{
  const a={op:'reply',ticket,seq,nonce,proof,result};
  return {...a,signature:gtk.sign(answerBytes(host,a))};
 };
 return {request,open,discover,call,reply,store,gtk,advance:n=>ms+=n};
}
test('Only bounded text slots and declared presets, no paths or arguments',()=>{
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
test('Separate service instances exchange signed requests and results, Blob stores metadata only',async()=>{
 const {open,request,discover,call,reply,store}=rig();
 assert.equal((await discover()).status,'idle');
 const {ticket,device}=await open();
 const job=call(ticket);
 const waiting=request({op:'listen',seq:0,ticket},device);
 const pending=request(job);
 const task=await waiting;
 assert.deepEqual(task.job,job);
 const receipt=reply(job,{code:'ok',output:'',rev:digest(write.text),exit:-1,ms:4,more:false});
 assert.equal((await request({...receipt,signature:hex(64)},device)).code,400);
 assert.equal((await request({...receipt,result:{...receipt.result,output:write.text}},device)).code,400);
 assert.equal((await request(receipt,device)).status,'delivered');
 assert.deepEqual((await pending).answer,receipt);
 assert.equal((await discover()).seq,1);
 assert.deepEqual((await request(job)).answer,receipt);
 assert.equal((await request(call(ticket))).code,409);
 assert.equal(store.records.size,1);
 const stored=JSON.stringify([...store.records.values()]);
 assert.ok(!stored.includes(write.text)&&!stored.includes(device)&&!stored.includes(job.proof));
 assert.equal((await request({op:'cancel',ticket},device)).status,'cancelled');
 assert.equal((await discover()).status,'idle');
 assert.equal((await request(call(ticket,1))).code,410);
});
test('Invalid inputs, stale calls, session replacement and expiry',async()=>{
 const {request,open,discover,call,advance,gtk}=rig();
 assert.equal((await request({op:'open',pub:gtk.pub},hex(32))).code,401);
 const {ticket,device}=await open();
 const job=call(ticket);
 assert.equal((await request({...job,action:{...write,text:'changed'}})).code,401);
 assert.equal((await request({...job,seq:-1})).code,400);
 assert.equal((await request(call(ticket,0,{...write,file:'bad.txt'}))).code,400);
 assert.equal((await request(job,device)).code,403);
 assert.equal((await request({op:'listen',ticket,seq:0},hex(32))).code,403);
 advance(76000);
 assert.equal((await request(job)).code,401);
 const other=await open();
 assert.notEqual(other.ticket,ticket);
 assert.equal((await request(call(ticket))).code,410);
 advance(900001);
 assert.equal((await discover()).status,'idle');
 assert.equal((await request(call(other.ticket))).code,410);
});
