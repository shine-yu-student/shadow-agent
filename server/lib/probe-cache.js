// Protocol-specific key spaces. The text workspace uses volatile messages:
 // only the slot metadata is ever persisted in private Blob for these sessions.
import {getCache,waitUntil} from '@vercel/functions';
import {createHmac,timingSafeEqual} from 'node:crypto';

export const runtimeCache=getCache({namespace:"shadow07"});
export const background=p=>waitUntil(p.catch(()=>{}));
const mac=(k,s)=>createHmac('sha256',k).update(s).digest('hex');
function equal(a,b) {
  return typeof a==='string' && /^[a-f0-9]{64}$/.test(a) && timingSafeEqual(Buffer.from(a,'hex'),Buffer.from(b,'hex'));
}
function limit(p,ms){
  let t;
  return Promise.race([p.catch(()=>null),new Promise(r=>{t=setTimeout(()=>r(null),ms);})]).finally(()=>clearTimeout(t));
}

export function makeCache({cache=runtimeCache,store,defer=background,now=Date.now,volatile=false,stream=false}) {
  const listeners=new Map(),recent=new Map();
  // A promise can be woken directly when both requests land on the same instance.
  function notify(id,v) {
    if(recent.size>=80)recent.delete(recent.keys().next().value);
    recent.set(id,v);
    for(const callback of listeners.get(id)||[])callback(v);
  }
  return function scope(key){
    const path=name=>mac(key,"path:"+name);
    const encode=(id,value,until)=>{
      const data=JSON.stringify({until,value});
      return {data,tag:mac(key,id+'|'+data)};
    };
    const decode=(id,x)=>{
      if(!x||typeof x.data!=="string"||x.data.length>(stream?1048576:volatile?32768:1500)||!equal(x.tag,mac(key,id+'|'+x.data)))return null;
      const {until,value}=JSON.parse(x.data);
      return until>now()?value:null;
    };
    const regional=(id,raw,ttl)=>limit(Promise.resolve().then(()=>cache.set(id,raw,{name:'shadow-signature',ttl})),350);
    async function fetchCache(id){
      return decode(id,await limit(Promise.resolve().then(()=>cache.get(id)),160));
    }
    async function session(ticket){
      const id=path("slot");
      const cached=ticket&&await fetchCache(id);
      if(cached&&ticket===cached.ticket)return cached;
      return decode(id,(await store.read(id))?.data);
    }
    async function replace(current,etag){
      const id=path('slot'), raw=encode(id,current,current.expires);
      await store.write(id,raw,etag);
      await regional(id,raw,Math.max(1,Math.ceil((current.expires-now())/1000)));
    }
    async function activate(record){
      const existing=await store.read(path('slot'));
      await replace(record,existing?.etag);
    }
    // Only for a fresh per-agent slot. Never update or recycle its ETag here.
    // An expired or cancelled pair remains reserved through the invite lifetime.
    async function activateOnce(record){
      const id=path("slot");
      if(await store.read(id))return false;
      try { await replace(record,undefined); return true; }
      catch(e){
        if(e?.code==="CONFLICT"||await store.read(id))return false;
        throw e;
      }
    }
    // Only a currently authorized device can extend the visible session. A
    // conditional write cannot replace a cancellation or revive an expired slot.
    async function renew(ticket,device,seq,until){
      const id=path('slot'),last=await store.read(id),current=decode(id,last?.data);
      if(!current?.live||current.ticket!==ticket||current.device!==device||!last.etag)return null;
      const cursor=await latest(ticket);
      if(cursor!==null&&cursor!==seq)return null;
      if(current.expires<=now())return null;
      if(current.expires<until){
        current.expires=until;
        await replace(current,last.etag);
      }
      await progress(ticket,seq,current.expires);
      return current;
    }
    async function cancel(ticket){
      const id=path('slot'),last=await store.read(id);
      if(decode(id,last?.data)?.ticket===ticket){
        // The tombstone contains neither public nor private credentials.
        await replace({closed:true,expires:now()+300000},last.etag);
      }
    }
    // Never consult this process's memory for the mutable active slot.
    // Challenge and proof records are immutable by session and sequence number.
    function publish(name,value,until){
      const id=path(name),raw=encode(id,value,until);
      notify(id,raw);
      const ttl=Math.max(1,Math.ceil((until-now())/1000));
      defer(regional(id,raw,ttl));
      if(!volatile)defer(store.write(id,raw).catch(()=>{}));
      else {
        const gc=setTimeout(()=>{if(recent.get(id)===raw)recent.delete(id);}, Math.max(1,until-now()));
        gc.unref?.();
      }
    }
    // Keep a verified request on the instance that served the device. Only
    // refresh the regional cache, not the device queue, on a slow roundtrip.
    function remember(name,value,until){
      const id=path(name);
      if(!decode(id,recent.get(id))){
        const raw=encode(id,value,until);
        notify(id,raw);
        const gc=setTimeout(()=>{if(recent.get(id)===raw)recent.delete(id);},Math.max(1,until-now()));
        gc.unref?.();
      }
    }
    async function refresh(name,value,until){
      if(until<=now())return;
      const id=path(name);
      const existing=await fetchCache(id);
      if(existing||until<=now())return;
      await regional(id,encode(id,value,until),Math.max(1,Math.ceil((until-now())/1000)));
    }
    async function lookup(name){
      const id=path(name);
      return decode(id,recent.get(id))||await fetchCache(id);
    }
    async function latest(ticket,wanted){
      const id=path('next:'+ticket);
      const cached=await fetchCache(id)|| (volatile && decode(id,recent.get(id)));
      if(cached&&Number.isInteger(cached.seq)){
        if(cached.seq+1===wanted&&await lookup('a:'+ticket+':'+cached.seq))return wanted;
        return cached.seq;
      }
      // A missing stream cursor must never reset an active multi-frame transfer.
      if(stream)return null;
      // Recover after eviction. Results are numbered consecutively.
      let lo=0,hi=10;
      while(lo<hi){
        const seq=(lo+hi)>>1, k=path('a:'+ticket+':'+seq);
        if(volatile ? await lookup("a:"+ticket+":"+seq) : decode(k,(await store.read(k))?.data))lo=seq+1;
        else hi=seq;
      }
      return lo;
    }
    async function progress(ticket,seq,until){
      const id=path('next:'+ticket);
      const raw=encode(id,{seq},until);
      if(volatile)notify(id,raw);
      await regional(id,raw,Math.max(1,Math.ceil((until-now())/1000)));
    }
    async function wait(name,ms,period,signal) {
      const id=path(name);
      const ready=decode(id,recent.get(id));
      if(ready)return {data:ready,via:'memory'};
      let stop=false,wakeup;
      return new Promise((resolve,reject)=>{
        function finish(data,via,err) {
          if(stop)return;
          stop=true;
          clearTimeout(timer);
          clearTimeout(next);
          clearTimeout(rescue);
          signal?.removeEventListener("abort",abort);
          group.delete(wakeup);
          if(!group.size)listeners.delete(id);
          if(err)reject(err);else resolve({data,via});
        }
        const group=listeners.get(id)||new Set();
        listeners.set(id,group);
        const abort=()=>finish(null,"aborted");
        wakeup=raw=>{const value=decode(id,raw);if(value)finish(value,'memory');};
        group.add(wakeup);
        let next,rescue;
        const timer=setTimeout(()=>finish(null,'timeout'),Math.max(1,ms));
        if(signal?.aborted)return abort();
        signal?.addEventListener("abort",abort,{once:true});
        async function check(){
          if(stop)return;
          const data=await fetchCache(id);
          if(stop)return;
          if(data)return finish(data,'region');
          next=setTimeout(check,period);
        }
        async function fallback(){
          if(stop)return;
          try{
            const data=decode(id,(await store.read(id))?.data);
            if(data)return finish(data,'blob');
          }catch{}
          if(!stop)rescue=setTimeout(fallback,2400);
        }
        if(!volatile)rescue=setTimeout(fallback,name.startsWith("a:")?950:1750);
        check().catch(e=>finish(null,'failure',e));
      });
    }
    return {session,activate,activateOnce,renew,cancel,publish,lookup,latest,progress,wait,remember,refresh};
  };
}
