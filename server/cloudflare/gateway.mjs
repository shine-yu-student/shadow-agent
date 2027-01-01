import {allowsRelay} from '../lib/peer.js';
import {hex,WIRE,bounded} from '../lib/stream-protocol.js';

export function failure(status,tag) {
  return Response.json({v:12,status:tag},{status,headers:{"Cache-Control":"private, no-store","X-Content-Type-Options":"nosniff"}});
}
// Pages and Workers both use this small, stateless gateway. A configured
// canonical HTTPS origin is required; no public default or alternate route.
export async function gateway(req,env) {
  try {
    const u=new URL(req.url);
    if (!env.SHADOW_RELAY_URL || !allowsRelay(u.origin,env)) return failure(403,"wrong_origin");
    const origin=req.headers.get("origin");
    if(origin!==null && origin!==u.origin)return failure(403,"wrong_origin");
    if(!env.RELAY)return failure(503,"relay_binding_missing");
    if (u.pathname==="/health.json" || (u.pathname==="/api/text/v3" && req.method==="GET")) {
      if(req.method!=="GET")return failure(405,"get_required");
      return await env.RELAY.get(env.RELAY.idFromName(u.origin+":health")).fetch(req);
    }
    let work;
    if(u.pathname==="/api/text/v3/ws" && req.method==="GET") {
      if(req.headers.get("upgrade")?.toLowerCase()!=="websocket")return failure(426,"websocket_required");
      work=u.searchParams.get("work");
      const role=u.searchParams.get("role");
      if(!["work","device"].includes(role) || u.searchParams.size!==2)return failure(400,"bad_upgrade");
    } else if(u.pathname==="/api/text/v3" && req.method==="POST") {
      if(Number(req.headers.get("content-length"))>WIRE)return failure(413,"frame_too_large");
      const body=await bounded(req.clone());
      if(!body)return failure(400,"bad_request");
      work=body.work;
    } else return failure(404,"not_found");
    if(!hex(work,64)||/^0+$/.test(work))return failure(400,"invalid_agent");
    return await env.RELAY.get(env.RELAY.idFromName(u.origin+":"+work)).fetch(req);
  } catch {
    console.warn("shadow_cf gateway_error"); // never log payloads or credentials
    return failure(503,"relay_unavailable");
  }
}
