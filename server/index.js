import {allowsRelay,legacyPeer} from './lib/peer.js';
import {createStreamService} from './lib/stream.js';
import {createTextService} from './lib/text.js';
import { Hono } from 'hono';
import { createHandler } from './lib/service.js';
import { storage } from './lib/storage.js';
import { home } from './lib/home.js';

function instructions(needs) {
  const blob=needs.includes('private_blob'),key=needs.includes('PROBE_KEY');
  const step=(pending,n,body)=>`<div class="check"><div class="n ${pending?'':'ok'}">${pending?n:'✓'}</div><div>${body}</div></div>`;
  const a=step(blob,1,blob?
    '<h3>连接私有存储</h3><p>在 Vercel 的 Storage 新建 Blob，选择 Private，连接到本项目的 Production 环境。</p>':
    '<h3>已检测到 Blob 配置</h3>');
  const b=step(key,2,key?
    '<h3>设置专用口令</h3><p>在 Environment Variables 中新建 <code>PROBE_KEY</code>，选 Production，填入下方生成的口令并保存。</p><button id="issueKey" class="soft">生成随机口令</button><input id="newKey" aria-label="本地生成的口令" readonly hidden autocomplete="off" spellcheck="false"><p id="preserve" hidden>请存入自己的密码管理器，连接时还要用。勿发送给 Work。</p>':
    '<h3>已检测到 PROBE_KEY 配置</h3>');
  const other='<p>SA1 配对只需要私有 Blob 和 PROBE_KEY。WORK_PUBLIC_KEY 用于旧版自检和旧版接口。</p>';
  const c=step(true,3,'<h3>重新部署</h3><p>在 Deployments 中找到生产部署，点击 ⋯ → Redeploy。完成后回到生产首页。</p>');
  return `<section id="first"><h2>完成首次配置</h2><p>请在 Vercel 控制台打开这个新项目。</p>${a}${b}${other}${c}<button id="checkReady" class="primary">重新检查配置</button></section>`;
}

export function makeApp({store=storage,env=process.env,cache,defer}={}) {
  const app=new Hono();
  const probe=createHandler({store,env,cache,defer});
  const pairing=createStreamService({store,env,cache,defer,paired:true});
  app.all('/api/text/v3',c=>pairing(c.req.raw));
  const stream=createStreamService({store,env,cache,defer});
  app.all('/api/text/v2',c=>stream(c.req.raw));
  const text=createTextService({store,env,cache,defer});
  app.all('/api/text',c=>text(c.req.raw));
  app.all('/api/probe',c=>probe(c.req.raw));
  app.get('/health.json',c=>{
    if(!allowsRelay(new URL(c.req.url).origin,env))return c.json({status:'wrong_origin'},403);
    const pairedReady=!!store.configured && typeof env.PROBE_KEY==='string' && /^[a-f0-9]{64}$/.test(env.PROBE_KEY);
    return c.json({version:"0.21.0",pairedReady,legacyEnabled:!!legacyPeer(env),textTools:3,pairing:1,projects:1,media:1,mediaFolders:1,mediaPut:1,adminRequests:1,adminProposals:1,projectRemove:1,projectPrograms:1,externalRead:1,multiRoot:1,batch:1,live:1,frameBytes:131072,protocol:"0.7.0",checks:1,status:"running"});
  });
  app.get('/',async c=>{
    c.header("Cache-Control","private, no-store");
    const r=await probe(new Request(new URL('/api/probe',c.req.url)));
    const info=await r.json();
    if(info.status==='configuration_required'){
      const needs=info.needs.filter(n=>n!=='WORK_PUBLIC_KEY');
      const ready='<section id="first"><h2>SA1 配对中继已配置</h2><p>在 Shadow Agent 的「设置」中填写当前 HTTPS 地址，并将同一地址告诉在线 Agent。仅在本机填写 PROBE_KEY。</p><p>普通配对无需验证公钥。旧版自检需另行配置自己的 WORK_PUBLIC_KEY。</p><button id="checkReady" class="primary">重新检查配置</button></section>';
      const html=home.replace('<!--CHECK-LIST-->',()=>needs.length?instructions(needs):ready)
                     .replace('<section id="setup">','<section id="setup" hidden>')
                     .replace('等待开始',needs.length?'等待配置':'配对可用');
      return c.html(html);
    }
    if(!r.ok)return c.text('请核对中继的 HTTPS 生产地址及 SHADOW_RELAY_URL。',403);
    return c.html(home);
  });
  return app;
}
export default makeApp();
