// Local-only tests, two independent handlers emulate separate Vercel instances.
import http from "node:http";
import {makeApp} from "../server/index.js";
import {simulated} from "./memory.mjs";
const store=simulated(),defer=p=>p.catch(()=>{});
const env={SHADOW_RELAY_URL:process.env.TEST_RELAY_URL,PAGES_ORIGIN:"https://probe-test.pages.dev",PROBE_KEY:process.env.TEST_PROBE_KEY,WORK_PUBLIC_KEY:process.env.TEST_PUBLIC_KEY,VERCEL_REGION:"sim"};
const data=new Map();
const cache={
  async set(k,v){if(process.env.NOCACHE!=="1")data.set(k,structuredClone(v));},
  async get(k){return data.get(k);}
};
const app=makeApp({store,env,cache,defer});
const second=process.env.SPLIT==="1"?makeApp({store,env,cache,defer}):app;
const serve=http.createServer(async(req,res)=>{
  try {
    const chunks=[];
    for await(const x of req)chunks.push(x);
    const body=chunks.length?Buffer.concat(chunks):undefined;
    const ctl=new AbortController();
    res.on("close",()=>ctl.abort());
    const actual=req.headers.origin?second:app;
    const r=await actual.fetch(new Request((process.env.TEST_RELAY_URL||"https://test-probe.vercel.app")+req.url,{method:req.method,headers:req.headers,body,signal:ctl.signal}));
    res.writeHead(r.status,Object.fromEntries(r.headers));
    res.end(Buffer.from(await r.arrayBuffer()));
  }catch(e){console.error(e.message);res.writeHead(500);res.end();}
});
serve.listen(0,"127.0.0.1",()=>console.log("http://127.0.0.1:"+serve.address().port));
