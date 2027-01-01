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
  const other=needs.includes('WORK_PUBLIC_KEY')?'<p>请核对 WORK_PUBLIC_KEY。删除无效的覆盖值可恢复包内的配对公钥。</p>':'';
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
  app.get('/health.json',c=>c.json({version:"0.19.0",textTools:3,pairing:1,projects:1,media:1,mediaFolders:1,mediaPut:1,adminRequests:1,adminProposals:1,projectRemove:1,projectPrograms:1,externalRead:1,multiRoot:1,batch:1,live:1,frameBytes:131072,protocol:"0.7.0",checks:1,status:"running"}));
  app.get('/',async c=>{
    c.header("Cache-Control","private, no-store");
    const r=await probe(new Request(new URL('/api/probe',c.req.url)));
    const info=await r.json();
    if(info.status==='configuration_required'){
      const html=home.replace('<!--CHECK-LIST-->',()=>instructions(info.needs))
                     .replace('<section id="setup">','<section id="setup" hidden>')
                     .replace('等待开始','等待配置');
      return c.html(html);
    }
    if(!r.ok)return c.text('请用本项目的 https://项目名.vercel.app 生产地址打开验证页。',403);
    return c.html(home);
  });
  return app;
}
export default makeApp();
