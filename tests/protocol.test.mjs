import test from 'node:test';
import assert from 'node:assert/strict';
import {generateKeyPairSync,sign,randomBytes} from 'node:crypto';
import {createHandler} from '../server/lib/service.js';
import {simulated} from './memory.mjs';
const rand=n=>randomBytes(n).toString('hex');
const host='https://probe.vercel.app',site='https://desktop.pages.dev';
const keypair=()=> {
 const {publicKey,privateKey}=generateKeyPairSync('ed25519');
 return {pub:Buffer.from(publicKey.export({format:'jwk'}).x,'base64url').toString('hex'),
   proof:bytes=>sign(null,Buffer.from(bytes),privateKey).toString('hex')};
};
function rig(){
 const owner=rand(32),work=keypair(),client=keypair(),store=simulated(),map=new Map();
 const env={PROBE_KEY:owner,WORK_PUBLIC_KEY:work.pub,PAGES_ORIGIN:site};
 let ms=Date.now();
 const cache={async get(k){return map.get(k)||null;},async set(k,v){map.set(k,v);}};
 const handle=createHandler({env,store,cache,defer:p=>p.catch(()=>{}),now:()=>ms});
 async function send(body,secret,origin=secret?site:null){
   const headers={'Content-Type':'application/json'};
   if(secret)headers.Authorization='Bearer '+secret;
   if(origin)headers.Origin=origin;
   const r=await handle(new Request(host+'/api/probe',{method:'POST',headers,body:JSON.stringify(body)}));
   const data=await r.json();
   assert.ok(!JSON.stringify(data).includes(owner));
   return {code:r.status,...data};
 }
 function packet(op,fields={},dest=host){
   const {ticket='',seq='',nonce=''}=fields,at=Math.floor(ms/1000);
   const proof=work.proof(['shadow-check-work/v2',dest,op,at,ticket,seq,nonce].join('\n'));
   return {op,at,proof,...fields};
 }
 function reply(challenge){
   const {ticket,nonce,seq}=challenge;
   const msg=Buffer.concat([Buffer.from('shadow-pages-check/v2\0'),Buffer.from([seq]),Buffer.from(ticket+nonce,'hex')]);
   return {...challenge,op:'reply',signature:client.proof(msg)};
 }
 const open=()=>send({op:'open',pub:client.pub},owner);
 return {send,client,env,store,owner,packet,reply,open,advance:n=>ms+=n};
}
test('Missing setup, invalid origin and malformed messages',async()=>{
 const {send,owner,client,env}=rig();
 const a={op:'open',pub:client.pub};
 assert.equal((await send(a,owner,'https://other.pages.dev')).code,403);
 assert.equal((await send(a,rand(32))).code,401);
 assert.equal((await send({...a,file:'x'},owner)).code,400);
 assert.equal((await send({...a,pub:rand(1024)},owner)).code,400);
 delete env.PROBE_KEY;
 assert.equal((await send(a,owner)).code,503);
});
test('Work authentication, time and host binding',async()=>{
 const {send,packet,advance,open}=rig();
 const {ticket}=await open();
 assert.equal((await send(packet('discover',{},'https://other.vercel.app'))).code,401);
 const d=packet('discover');
 assert.equal((await send(d,null,site)).code,403);
 assert.equal((await send({...d,proof:rand(64)})).code,401);
 assert.equal((await send({...d,data:'x'})).code,400);
 assert.equal((await send({...packet('exchange',{ticket,nonce:rand(16),seq:0}),nonce:rand(16)})).code,401);
 advance(95000);
 assert.equal((await send(d)).code,401);
});
test('One outstanding challenge, signed response, no modified messages or reuse',async()=>{
 const {open,packet,send,reply}=rig();
 const {ticket,device}=await open();
 const request=packet('exchange',{ticket,seq:0,nonce:rand(16)});
 const listener={op:'listen',ticket,seq:0};
 assert.equal((await send(listener,rand(32))).code,403);
 const job=send(request);
 const observed=await send(listener,device);
 assert.equal(observed.nonce,request.nonce);
 assert.equal((await send(request)).code,409);
 assert.equal((await send({...reply(request),proof:rand(64)},device)).code,401);
 assert.equal((await send({...reply(request),signature:rand(64)},device)).code,400);
 assert.equal((await send(reply(request),device)).status,'delivered');
 assert.equal((await job).status,'signed');
 assert.equal((await send(request)).code,409);
 assert.equal((await send(packet('discover'))).seq,1);
});
test('Replacement, cancellation, expiration',async()=>{
 const {send,packet,open,advance}=rig();
 const old=await open(),current=await open();
 assert.equal((await send({op:'cancel',ticket:old.ticket},old.device)).code,410);
 assert.equal((await send({op:'cancel',ticket:current.ticket},current.device)).code,200);
 assert.equal((await send(packet('discover'))).status,'idle');
 await open();advance(300001);
 assert.equal((await send(packet('discover'))).status,'idle');
});
function details(client,challenge,state=[1,1,1,1],ms=[2,0,7,1]){
 const {ticket,seq,nonce}=challenge;
 const body=["shadow-gtk-selfcheck/v1",host,ticket,seq,nonce,state.join(","),ms.join(",")].join("\n");
 return {check:{state,ms},checkSig:client.proof(body)};
}
test("Reports require negotiation and a signature for the exact challenge",async()=>{
 const {owner,send,client,packet,reply}=rig();
 const open=await send({op:"open",pub:client.pub,checks:1},owner);
 const {ticket,device}=open;
 assert.equal((await send(packet("discover"))).checks,1);
 const req=packet("exchange",{ticket,seq:0,nonce:rand(16)});
 const w=send(req);
 const q=await send({op:"listen",ticket,seq:0},device);
 assert.equal(q.nonce,req.nonce);
 const answer=reply(req);
 const good={...answer,...details(client,req)};
 for(const bad of [answer,{...good,checkSig:rand(64)},
       {...good,check:{state:[1,1,1,1],ms:[3,0,7,1]}},
       {...good,check:{...good.check,content:"x"}},
       {...answer,...details(client,{...req,nonce:rand(16)})},
       {...answer,...details(client,req,[1,0,1,1])},
       {...answer,...details(client,req,[1,1,1,1],[0,2,99999,1])}]){
  assert.equal((await send(bad,device)).code,400);
 }
 assert.equal((await send(good,device)).code,200);
 const result=await w;
 assert.equal(result.status,"signed");
 assert.deepEqual(result.check,good.check);
 assert.equal(result.checkSig,good.checkSig);
 const second=packet("exchange",{ticket,seq:1,nonce:rand(16)});
 assert.equal((await send({...reply(second),...details(client,second)},device)).code,400);
});
test("Signed failure stops at the failed step and distinguishes cleanup",async()=>{
 const {owner,send,client,packet,reply}=rig();
 const {ticket,device}=await send({op:"open",pub:client.pub,checks:1},owner);
 const req=packet("exchange",{ticket,seq:0,nonce:rand(16)});
 const job=send(req);
 await send({op:"listen",ticket,seq:0},device);
 const failure={...reply(req),...details(client,req,[1,-1,0,1],[4,1,0,1])};
 assert.equal((await send(failure,device)).code,200);
 assert.equal((await job).status,"selfcheck_failed");
});
test("A legacy client cannot accidentally add a report",async()=>{
 const {send,client,packet,reply,open}=rig();
 const {ticket,device}=await open();
 const req=packet("exchange",{ticket,seq:0,nonce:rand(16)});
 assert.equal((await send({...reply(req),...details(client,req)},device)).code,400);
});
