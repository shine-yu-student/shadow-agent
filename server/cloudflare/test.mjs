import assert from "node:assert/strict";
import {generateKeyPairSync,randomBytes,sign,createHash} from "node:crypto";
import {Miniflare,convertV4MiniflareOptions} from "miniflare";
import {fileURLToPath} from "node:url";
import {callBytes,answerBytes,pairPrefix} from "../lib/stream-protocol.js";

const host="https://relay.example.org", secret=randomBytes(32).toString("hex");
const bundle=process.env.SHADOW_CF_BUNDLE || fileURLToPath(new URL("build/worker/worker.js",import.meta.url));
const base={modules:true,compatibilityDate:"2026-04-07",compatibilityFlags:["nodejs_compat"]};
const relay={...base,name:"relay",scriptPath:bundle,bindings:{SHADOW_RELAY_URL:host,PROBE_KEY:secret},durableObjects:{RELAY:{className:"Relay",useSQLite:true}}};
const pages=process.env.SHADOW_CF_PAGES_BUNDLE;
const mf=new Miniflare(convertV4MiniflareOptions(pages?{workers:[relay,{...base,name:"pages",scriptPath:pages,routes:[host+"/*"],bindings:{SHADOW_RELAY_URL:host},durableObjects:{RELAY:{className:"Relay",scriptName:"relay"}}}]}:relay));
const dispatch=(url,opts)=>mf.dispatchFetch(url,opts);
const key=()=>{const p=generateKeyPairSync("ed25519");return {pub:Buffer.from(p.publicKey.export({format:"jwk"}).x,"base64url").toString("hex"),priv:p.privateKey}};
const sig=(k,text)=>sign(null,Buffer.from(text),k.priv).toString("hex");
const nonce=()=>randomBytes(16).toString("hex"),at=()=>Math.floor(Date.now()/1000),hash=v=>createHash("sha256").update(v).digest("hex");
const wsURL=(role,k)=>host+"/api/text/v3/ws?role="+role+"&work="+k.pub;
const json=v=>JSON.stringify(v);
async function socket(role,k,token=""){
 const t=at(),n=nonce(),headers=new Headers({Upgrade:"websocket"});
 if(role==="device"){headers.set("origin",host);headers.set("authorization","Bearer "+token)}
 else {headers.set("x-shadow-at",t);headers.set("x-shadow-nonce",n);headers.set("x-shadow-proof",sig(k,[pairPrefix+"ws",host,k.pub,"work",t,n].join("\n")))}
 const r=await dispatch(wsURL(role,k),{headers});if(r.status!==101)throw Error("upgrade "+r.status+" "+await r.text());
 const ws=r.webSocket, pending=new Map(),buffer=new Map();
 ws.addEventListener("message",e=>{let m=JSON.parse(e.data);const p=pending.get(m.id);if(p){pending.delete(m.id);p(m)}else buffer.set(m.id,m)});
 ws.accept();
 return {ws,send(body,auth=""){let id=nonce();ws.send(json({id,auth,body}));return id},get(id){if(buffer.has(id)){const m=buffer.get(id);buffer.delete(id);return Promise.resolve(m)}return new Promise((res,rej)=>{let timer=setTimeout(()=>{pending.delete(id);rej(Error("timed out "+id))},6000);pending.set(id,v=>{clearTimeout(timer);res(v)})})},close(){ws.close(1000,"done")}};
}
function discover(k){let t=at(),n=nonce();return {op:"discover",at:t,nonce:n,proof:sig(k,[pairPrefix+"discover",host,t,n].join("\n"))}}
function call(k,ticket,seq,action){let x={op:"call",ticket,seq,at:at(),nonce:nonce(),action,proof:""};x.proof=sig(k,callBytes(host,x,pairPrefix));return x}
function reply(k,j,result){let x={op:"reply",ticket:j.ticket,seq:j.seq,nonce:j.nonce,proof:j.proof,result,signature:""};x.signature=sig(k,answerBytes(host,x,pairPrefix));return x}
const action=(tool,preset="",file="",offset=0)=>({tool,file,preset,base:"",text:"",offset,more:false});
async function post(k,x){const r=await dispatch(host+"/api/text/v3",{method:"POST",headers:{"content-type":"application/json"},body:json({...x,work:k.pub})});return {status:r.status,body:await r.json()}}
try{
 const h=await dispatch(host+"/health.json");assert.equal(h.status,200);assert.equal((await h.json()).pairedReady,true);
 const bad=await dispatch("https://wrong.example.org/health.json");assert.equal(bad.status,403);
 const w=key(),d=key(),other=key();
 const dev=await socket("device",w,secret),agent=await socket("work",w);
 let r=await dev.get(dev.send({op:"open",pub:d.pub,until:at()+500,live:true},secret));assert.equal(r.status,201);const {ticket,device} = r.body;
 r=await agent.get(agent.send(discover(w)));assert.equal(r.status,200);assert.equal(r.body.ticket,ticket);assert.equal(r.body.seq,0);
 r=await post(other,discover(other));assert.equal(r.body.status,"idle");
 const first=dev.send({op:"listen",ticket,seq:0},device);
 const j0=call(w,ticket,0,action("run","version")),c0=agent.send(j0);
 let task=await dev.get(first);assert.equal(task.body.job.proof,j0.proof);
 let wrong=reply(other,j0,{code:"ok",output:"Shadow Agent 0.21.0\n",rev:hash("Shadow Agent 0.21.0\n"),exit:0,ms:0,more:false});
 r=await dev.get(dev.send(wrong,device));assert.equal(r.status,406);
 const output="Shadow Agent 0.21.0\n";const result0={code:"ok",output,rev:hash(output),exit:0,ms:0,more:false};
 let a0=reply(d,j0,result0);
 r=await dev.get(dev.send(a0,device));assert.equal(r.status,200);
 r=await agent.get(c0);assert.deepEqual(r.body.answer,a0);
 r=await agent.get(agent.send(j0));assert.equal(r.status,200);assert.deepEqual(r.body.answer,a0);
 const again=dev.send({op:"listen",ticket,seq:1},device);
 // The caller can be an HTTPS-only agent. The device still has its live WS.
 const j1=call(w,ticket,1,action("media","raw","d"+"1".repeat(24)));
 const c1=post(w,j1);task=await dev.get(again);assert.equal(task.body.job.proof,j1.proof);
 const binary=randomBytes(393216),encoded=binary.toString("base64");
 const a1=reply(d,j1,{code:"ok",output:encoded,rev:hash(binary),exit:-1,ms:1,more:false});
 r=await dev.get(dev.send(a1,device));assert.equal(r.status,200);
 r=await c1;assert.equal(r.status,200);assert.equal(r.body.answer.result.output,encoded);
 // A retry with a different proof for a consumed sequence cannot execute.
 r=await post(w,call(w,ticket,1,action("run","version")));assert.equal(r.status,409);
 // Simulate an idle hibernation window; subscription is attachment-backed.
 const idle=dev.send({op:"listen",ticket,seq:2},device);
 await new Promise(resolve=>setTimeout(resolve,12000));
 const j2=call(w,ticket,2,action("run","version")),c2=agent.send(j2);
 task=await dev.get(idle);assert.equal(task.body.job.seq,2);
 r=await dev.get(dev.send(reply(d,j2,result0),device));assert.equal(r.status,200);
 r=await agent.get(c2);assert.equal(r.status,200);
 r=await dev.get(dev.send({op:"cancel",ticket},device));assert.equal(r.status,200);
 r=await post(w,discover(w));assert.equal(r.status,410);
 dev.close();agent.close();
 console.log("PASS: actual workerd "+(pages?"via Pages":"via Worker")+", WSS pairing/signature checks, dedup, isolated identity, 384 KiB transfer over HTTPS+WSS, idle subscription, cancellation.");
} finally {await mf.dispose()}
