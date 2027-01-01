// Test-only storage. No network calls or credentials.
export function simulated(){
  const records=new Map();
  let rev=0;
  const conflict=()=>{throw Object.assign(Error("conflict"),{code:"CONFLICT"});};
  return {
    records,configured:true,
    async read(id){return structuredClone(records.get(id));},
    async write(id,data,etag){
      if(records.get(id)?.etag!==etag)conflict();
      const next=String(++rev);
      records.set(id,{data:structuredClone(data),etag:next});
      return next;
    },
    async remove(id,etag){if(records.get(id)?.etag!==etag)conflict();records.delete(id);}
  };
}
