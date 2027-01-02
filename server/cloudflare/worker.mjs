import {DurableObject} from "cloudflare:workers";
import {randomBytes} from "node:crypto";
import {allowsRelay} from "../lib/peer.js";
import {hex,hash,equal,fields,seq,WIRE,fresh,resultOK,authentic,bounded,pairPrefix,validAction,callBytes,answerBytes} from "../lib/stream-protocol.js";
import {gateway,failure} from "./gateway.mjs";

const now=()=>Date.now(), INITIAL_LEASE_MS=300000, DEFAULT_LEASE_MINUTES=30;
// Existing online senders reject discover.expires over 910 seconds. Expose
// only a short observation window to them; they rediscover as it approaches.
// 825s leaves clock-skew headroom for the signed request freshness window.
const WORK_DISCOVERY_WINDOW_MS=825000;
function rollingLeaseMs(env){
  // Environment values are administered on the relay, never by the sender.
  // Reject fractional, negative, zero, oversized or malformed values.
  const value=String(env.SHADOW_LEASE_MINUTES??DEFAULT_LEASE_MINUTES);
  const minutes=/^[0-9]+$/.test(value)?Number(value):NaN;
  return (Number.isSafeInteger(minutes)&&minutes>=5&&minutes<=1440?minutes:DEFAULT_LEASE_MINUTES)*60000;
}
const goodKey=x=>hex(x,64)&&!/^0+$/.test(x);
const response=(status,tag,extra={})=>({status,body:{v:12,status:tag,...extra}});
const jsonReply=r=>Response.json(r.body,{status:r.status,headers:{"Cache-Control":"private, no-store","X-Content-Type-Options":"nosniff"}});
const compact=a=>({tool:a.tool,file:a.file,preset:a.preset,base:a.base,offset:a.offset,more:a.more,textHash:hash(a.text)});
const validFrame=(x)=>fields(x,"id","auth","body")&&hex(x.id,32)&&typeof x.auth==="string"&&x.auth.length<=64&&x.body&&typeof x.body==="object"&&!Array.isArray(x.body);
const same=(x,y)=>x&&y&&x.seq===y.seq&&x.nonce===y.nonce&&x.proof===y.proof;
const upgradeProof=(host,work,at,nonce)=>[pairPrefix+"ws",host,work,"work",at,nonce].join("\n");
function send(ws,id,r) { try {ws.send(JSON.stringify({id,status:r.status,body:r.body}));return true;}catch{return false;} }
function attachment(ws){try{return ws.deserializeAttachment()}catch{return null}}
function closed(ws,code=1008,reason="session closed"){try{ws.close(code,reason)}catch{}}

// One Durable Object per canonical origin and Agent public key. File payloads
// never enter SQLite; only session/cursor and compact pending/receipt metadata
// persist. All protocol actions and receipts remain end-to-end signed.
export class Relay extends DurableObject {
  constructor(ctx,env){
    super(ctx,env);this.ctx=ctx;this.env=env;this.lock=Promise.resolve();this.last=null;this.waiters=new Map();
    ctx.setWebSocketAutoResponse(new WebSocketRequestResponsePair("ping","pong"));
  }
  serial(fn){const p=this.lock.then(fn,fn);this.lock=p.catch(()=>{});return p}
  async slot(){return await this.ctx.storage.get("slot")}
  async save(s){await this.ctx.storage.put("slot",s)}
  async alarm(){
    await this.serial(async()=>{const s=await this.slot();if(!s)return;
      const t=Math.max(s.expires,s.until*1000);
      if(t>now())await this.ctx.storage.setAlarm(t+1000);
      else {for(const w of this.ctx.getWebSockets())closed(w,1000,"expired"); await this.ctx.storage.deleteAll();}
    });
  }
  ready(){return goodKey(this.env.PROBE_KEY)&&!!this.env.SHADOW_RELAY_URL}
  async fetch(req){
    try{
      const u=new URL(req.url),host=u.origin,origin=req.headers.get("origin");
      if(!allowsRelay(host,this.env)||!this.env.SHADOW_RELAY_URL||origin!==null&&origin!==host)return failure(403,"wrong_origin");
      if(u.pathname==="/health.json")return Response.json({version:"0.21.0",transport:"cloudflare",pairedReady:this.ready(),textTools:3,pairing:1,live:1,ws:true,status:"running"},{headers:{"Cache-Control":"no-store"}});
      if(!this.ready())return failure(503,"not_configured");
      if(u.pathname==="/api/text/v3"&&req.method==="GET")return jsonReply(response(200,"ready",{pairing:1,live:true,ws:true}));
      if(u.pathname==="/api/text/v3/ws"){
        const work=u.searchParams.get("work"),role=u.searchParams.get("role"),token=(req.headers.get("authorization")||"").replace(/^Bearer /,"");
        if(req.headers.get("upgrade")?.toLowerCase()!=="websocket"||!goodKey(work)||!["device","work"].includes(role))return failure(400,"bad_upgrade");
        if(role==="device"){
          const s=await this.slot();
          if(origin!==host||!hex(token,64)||!(equal(token,this.env.PROBE_KEY)||s&&!s.closed&&s.expires>now()&&equal(hash(token),s.device)))return failure(403,"device_only");
        }else{
          const at=Number(req.headers.get("x-shadow-at")),nonce=req.headers.get("x-shadow-nonce"),proof=req.headers.get("x-shadow-proof");
          if(origin!==null||token||!fresh(at,now())||!hex(nonce,32)||!authentic(work,upgradeProof(host,work,at,nonce),proof))return failure(401,"bad_proof");
        }
        const sockets=this.ctx.getWebSockets(role);
        // Limit connections; a second authenticated socket may replace an idle
        // one, but cannot steal an active request. Device resume uses its token.
        if(sockets.length>=4)return failure(429,"socket_limit");
        const pair=new WebSocketPair(),client=pair[0],server=pair[1];
        this.ctx.acceptWebSocket(server,[role]);
        server.serializeAttachment({id:randomBytes(16).toString("hex"),host,work,role});
        return new Response(null,{status:101,webSocket:client});
      }
      if(u.pathname!=="/api/text/v3"||req.method!=="POST")return failure(404,"not_found");
      const body=await bounded(req);
      if(!body||!goodKey(body.work))return failure(400,"bad_request");
      const work=body.work;delete body.work;
      // HTTP remains an option for restricted online runtimes; device side
      // uses the hibernatable socket. No HTTP polling of the device.
      if(origin!==null||req.headers.has("authorization")||!["discover","call"].includes(body.op))return failure(403,"work_only");
      const r=await this.handle({role:"work",host,work,http:true},body,"",null,null,req.signal);
      return jsonReply(r??response(503,"missing_response"));
    }catch{console.warn("shadow_cf fetch_error");return failure(503,"relay_unavailable")}
  }
  async webSocketMessage(ws,message){
    let id=null;
    try{
      const a=attachment(ws);
      if(!a||!this.ready()||!allowsRelay(a.host,this.env)){closed(ws);return}
      if(typeof message!=="string"||Buffer.byteLength(message)>WIRE){closed(ws,1009,"invalid frame");return}
      let m;try{m=JSON.parse(message)}catch{closed(ws,1007,"bad json");return}
      if(!validFrame(m)){closed(ws,1008,"invalid frame");return}
      id=m.id;
      const r=await this.handle(a,m.body,m.auth,ws,id,null);
      if(r)send(ws,id,r);
    }catch{console.warn("shadow_cf message_error");if(id)send(ws,id,response(503,"relay_unavailable"));else closed(ws,1011,"relay error")}
  }
  async webSocketClose(ws){ /* Attachments are automatically discarded. The signed session lease still applies. */ }
  async webSocketError(ws){closed(ws,1011,"socket error")}
  async handle(a,x,token,ws,id,signal){
    const {host,work,role}=a;
    if(!x||Object.hasOwn(x,"work"))return response(400,"bad_request");
    const device=["open","listen","reply","cancel"].includes(x.op);
    if(device!== (role==="device") || device&&!hex(token,64) || !device&&token)return response(403,"wrong_role");
    if(x.op==="open"){
      if(!equal(token,this.env.PROBE_KEY))return response(401,"bad_key");
      if(!fields(x,"op","pub","until","live")||x.live!==true||!goodKey(x.pub)||x.pub===work||!Number.isSafeInteger(x.until)||x.until<=Math.floor(now()/1000)||x.until>Math.floor(now()/1000)+615)return response(400,"bad_invite");
      return this.serial(async()=>{
        if(await this.slot())return response(409,"invite_used");
        const ticket=randomBytes(32).toString("hex"),bearer=randomBytes(32).toString("hex"),expires=now()+INITIAL_LEASE_MS;
        const s={host,work,ticket,pub:x.pub,device:hash(bearer),expires,until:x.until,seq:0,closed:false,pending:null,last:null};
        await this.save(s);await this.ctx.storage.setAlarm(Math.max(expires,x.until*1000)+1000);
        ws.serializeAttachment({...a,authorized:true});
        return response(201,"open",{ticket,device:bearer,expires,work,live:true});
      });
    }
    if(x.op==="discover"){
      if(!fields(x,"op","at","nonce","proof")||!hex(x.nonce,32)||!fresh(x.at,now())||!authentic(work,[pairPrefix+"discover",host,x.at,x.nonce].join("\n"),x.proof))return response(401,"bad_proof");
      const s=await this.slot();
      if(s&&(s.closed||s.expires<=now()))return response(410,"closed");
      if(!s)return response(200,"idle");
      return response(200,"open",{ticket:s.ticket,pub:s.pub,seq:s.seq,
        expires:Math.min(s.expires,now()+WORK_DISCOVERY_WINDOW_MS)});
    }
    if(!hex(x.ticket,64)||x.op!=="cancel"&&!seq(x.seq))return response(400,"bad_request");
    if(x.op==="call"){
      if(!fields(x,"op","ticket","seq","at","nonce","action","proof")||!hex(x.nonce,32)||!validAction(x.action,true))return response(400,"bad_action");
      if(!fresh(x.at,now())||!authentic(work,callBytes(host,x,pairPrefix),x.proof))return response(401,"bad_proof");
      return this.call(a,x,ws,id,signal);
    }
    if(!device)return response(403,"work_only");
    return this.serial(async()=>{
      const s=await this.slot();
      if(!s||s.closed||s.expires<=now()||s.host!==host||s.work!==work||!equal(s.ticket,x.ticket))return response(410,"gone");
      if(!equal(s.device,hash(token)))return response(403,"device_only");
      if(x.op==="cancel"){
        if(!fields(x,"op","ticket"))return response(400,"bad_request");
        s.closed=true;s.pending=null;s.last=null;this.last=null;
        await this.save(s);await this.ctx.storage.setAlarm(Math.max(now(),s.until*1000)+1000);
        for(const w of this.ctx.getWebSockets("device"))if(w!==ws)closed(w,1000,"cancelled");
        return response(200,"cancelled");
      }
      if(x.op==="listen"){
        if(!fields(x,"op","ticket","seq")||x.seq!==s.seq)return response(409,"sequence_conflict");
        const lease=rollingLeaseMs(this.env),renewed=s.expires-now()<lease*2/3;
        if(renewed){s.expires=now()+lease;await this.save(s);await this.ctx.storage.setAlarm(Math.max(s.expires,s.until*1000)+1000);}
        // An attachment is only a small subscription/cursor, not file data.
        // Confirm actual expiry on the first valid subscription of this socket
        // and after each renewal. Legacy clients already understand "waiting"
        // and may immediately resubscribe once; subsequent idle subscriptions
        // get no response until a task or the client's own idle timeout.
        const acknowledge=renewed||!a.leaseAcked;
        ws.serializeAttachment({...a,authorized:true,leaseAcked:true,listen:{id,seq:x.seq}});
        // Send the acknowledgement under the same serialization lock, so a
        // queued task cannot be dispatched before its expiry information. Keep
        // the idle subscription installed: a task can arrive on the earlier ID
        // while a legacy client is issuing a fresh listen for the same cursor.
        if(acknowledge&&!send(ws,id,response(202,"waiting",{expires:s.expires})))closed(ws,1011,"listen acknowledgement failed");
        return null;
      }
      if(x.op!=="reply"||!fields(x,"op","ticket","seq","nonce","proof","result","signature"))return response(400,"bad_request");
      const p=s.pending;
      // Same signed receipt may be acknowledged again, but never execute a
      // different job under an already consumed sequence.
      if(!p){
        if(same(s.last,x)&&s.last.signature===x.signature&&authentic(s.pub,answerBytes(host,x,pairPrefix),x.signature))return response(200,"delivered");
        return response(409,"no_pending_call");
      }
      if(!same(p,x)||!fresh(p.at,now()))return response(412,"request_mismatch");
      if(!resultOK(x.result,p.action,true,p.action.textHash))return response(422,"invalid_result");
      if(!authentic(s.pub,answerBytes(host,x,pairPrefix),x.signature))return response(406,"invalid_receipt_signature");
      s.seq=p.seq+1;s.pending=null;s.last={seq:p.seq,nonce:p.nonce,proof:p.proof,signature:x.signature};
      await this.save(s);
      const answer={...x};this.last={seq:p.seq,proof:p.proof,answer,until:now()+75000};
      const value=response(200,"result",{answer});
      for(const w of this.ctx.getWebSockets("work")){
        const a2=attachment(w);if(a2?.pending?.seq===p.seq&&a2.pending.proof===p.proof){
          send(w,a2.pending.id,value);delete a2.pending;w.serializeAttachment(a2);
        }
      }
      this.waiters.get(p.seq)?.(value);
      return response(200,"delivered");
    });
  }
  readyDevice(n){
    for(const w of this.ctx.getWebSockets("device")){
      const a=attachment(w);if(a?.authorized&&a.listen?.seq===n&&w.readyState===1)return {w,a};
    }
    return null;
  }
  async call(a,x,ws,id,signal){
    const cutoff=now()+1200;
    // Existing signed state may complete while a previous HTTP response was
    // lost. No request is resent under a used cursor.
    let result,resolve;
    const promise=ws?null:new Promise(r=>{resolve=r});
    if(!this.readyDevice(x.seq)){
      const s=await this.slot();
      if(s&&!s.pending&&x.seq===s.seq)while(!this.readyDevice(x.seq)&&now()<cutoff){if(signal?.aborted)return response(499,"client_closed");await new Promise(r=>setTimeout(r,40));}
    }
    result=await this.serial(async()=>{
      const s=await this.slot();
      if(!s||s.closed||s.expires<=now()||!equal(s.ticket,x.ticket)||s.work!==a.work||s.host!==a.host)return response(410,"gone");
      if(this.last&&this.last.until>now()&&this.last.seq===x.seq&&this.last.proof===x.proof)return response(200,"result",{answer:this.last.answer});
      if(s.seq!==x.seq)return response(409,"sequence_conflict");
      if(s.pending&&!same(s.pending,x))return response(409,"busy");
      if(!s.pending){
        const d=this.readyDevice(x.seq);
        if(!d)return response(409,"device_not_waiting");
        // Commit the signed intent before delivering it. If a runtime
        // crashes at this boundary the call remains uncertain, not repeated.
        s.pending={seq:x.seq,at:x.at,nonce:x.nonce,proof:x.proof,action:compact(x.action)};
        await this.save(s);
        const listen=d.a.listen.id;delete d.a.listen;d.w.serializeAttachment(d.a);
        if(!send(d.w,listen,response(200,"task",{job:x})))return response(503,"delivery_uncertain");
      }
      // Attach receipt routing before releasing the same object lock.
      if(ws){const state=attachment(ws);ws.serializeAttachment({...state,pending:{id,seq:x.seq,proof:x.proof}})}
      else {if(this.waiters.has(x.seq))return response(409,"busy");this.waiters.set(x.seq,resolve)}
      return null;
    });
    if(result||ws)return result;
    let timer,abort;
    try{
      return await Promise.race([promise,new Promise(r=>{
        timer=setTimeout(()=>r(response(504,"timeout")),24000);
        abort=()=>r(response(499,"client_closed"));
        signal?.addEventListener("abort",abort,{once:true});
      })]);
    }finally{clearTimeout(timer);signal?.removeEventListener("abort",abort);if(this.waiters.get(x.seq)===resolve)this.waiters.delete(x.seq)}
  }
}
export default {fetch:gateway};
