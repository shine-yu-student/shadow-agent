import test from 'node:test';
import assert from 'node:assert/strict';
import {randomBytes, createHash} from 'node:crypto';
import {makeApp} from '../server/index.js';
import {home} from '../server/lib/home.js';
import {simulated} from './memory.mjs';
import {allowsRelay} from '../server/lib/peer.js';

const url='https://relay.example.org';
function setup(extra={}) {
  const env={PROBE_KEY:randomBytes(32).toString('hex'),...extra};
  const app=makeApp({store:simulated(),env,cache:{},defer:()=>{}});
  return {env,get:(base,path)=>app.fetch(new Request(base+path))};
}
test('fresh deployment accepts SA1 but has no built-in legacy sender', async()=>{
  const {get,env}=setup();
  const base='https://tenant-one.vercel.app';
  const state=await (await get(base,'/health.json')).json();
  assert.equal(state.pairedReady,true);
  assert.equal(state.legacyEnabled,false);
  assert.equal((await get(base,'/api/text/v3')).status,200);
  for(const path of ['/api/probe','/api/text','/api/text/v2']) {
    assert.equal((await get(base,path)).status,503);
  }
  const page=await (await get(base,'/')).text();
  assert.ok(!page.includes(env.PROBE_KEY));
  assert.ok(page.includes('SA1 配对中继已配置'));
  assert.match(page, /<button id="checkReady"/);
  assert.match(page, /<section id="setup" hidden>/);
  assert.equal((await get(url,'/api/text/v3')).status,403);
});
test('explicit origin binds all interfaces and rejects other hosts',async()=>{
  const {get}=setup({SHADOW_RELAY_URL:url.toUpperCase()+'/',WORK_PUBLIC_KEY:randomBytes(32).toString('hex')});
  for(const path of ['/','/health.json','/api/probe','/api/text','/api/text/v2','/api/text/v3']){
    assert.equal((await get(url,path)).status,200);
    assert.equal((await get('https://alternate.vercel.app',path)).status,403);
  }
  for(const invalid of ['','http://relay.example.org',url+'?key',url+'//',url+'#','https://127.0.0.1','https://relay.local','https://user@relay.example.org']){
    assert.equal(allowsRelay(url,{SHADOW_RELAY_URL:invalid}),false);
  }
});
test('browser diagnostics retain a matching script hash',()=>{
  const source=home.match(/<script>([\s\S]*?)<\/script>/)[1];
  const digest=createHash('sha256').update(source).digest('base64');
  assert.ok(home.includes("script-src 'sha256-"+digest+"'"));
});
