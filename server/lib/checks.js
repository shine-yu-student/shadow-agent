// Only the four fixed phases of the local check are reportable.
// No command, path, console text, error strings or file bytes are accepted.
import {createPublicKey,verify} from "node:crypto";

export function validCheck(report){
  if(!report||typeof report!=="object"||Array.isArray(report)||
     Object.keys(report).sort().join(",")!=="ms,state")return false;
  const {state,ms}=report;
  if(!Array.isArray(state)||!Array.isArray(ms)||state.length!==4||ms.length!==4)return false;
  for(let i=0;i<4;i++){
    if(![-1,0,1].includes(state[i])||!Number.isSafeInteger(ms[i])||ms[i]<0||ms[i]>30000)return false;
    if(state[i]===0&&ms[i]!==0)return false;
    if(i<3 && ((i===0||state[i-1]===1)!==(state[i]!==0)))return false;
  }
  return state[3]!==0||state[0]===-1;
}

export function verifiedCheck(pub,host,ticket,seq,record){
  const {check,checkSig,nonce}=record;
  if(seq!==0||!validCheck(check)||typeof checkSig!=="string"||!/^[0-9a-f]{128}$/.test(checkSig))return false;
  const bytes=Buffer.from(["shadow-gtk-selfcheck/v1",host,ticket,seq,nonce,check.state.join(","),check.ms.join(",")].join("\n"));
  const key=createPublicKey({format:"jwk",key:{kty:"OKP",crv:"Ed25519",x:Buffer.from(pub,"hex").toString("base64url")}});
  return verify(null,bytes,key,Buffer.from(checkSig,"hex"));
}
