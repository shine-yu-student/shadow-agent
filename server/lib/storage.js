import {put,get,del,BlobPreconditionFailedError} from '@vercel/blob';
const file=id=>'shadow-check/v7/'+id+'.json';
const deadline=()=>AbortSignal.timeout(8000);
export const storage={
  get configured(){return Boolean(process.env.BLOB_STORE_ID||process.env.BLOB_READ_WRITE_TOKEN);},
  async read(id) {
    const b=await get(file(id),{access:'private',useCache:false,abortSignal:deadline()});
    if(!b)return null;
    if(b.statusCode!==200||!b.blob.etag||b.blob.size>2048) throw Error('invalid record');
    return {data:await new Response(b.stream).json(),etag:b.blob.etag};
  },
  async write(id,data,etag) {
    const options={access:'private',addRandomSuffix:false,contentType:'application/json',ttlDays:1,
      abortSignal:deadline(),allowOverwrite:!!etag,...(etag?{ifMatch:etag}:{})};
    try {
      const saved=await put(file(id),JSON.stringify(data),options);
      return saved.etag;
    } catch(e) {
      if(e instanceof BlobPreconditionFailedError) throw Object.assign(Error('conflict'),{code:'CONFLICT'});
      throw e;
    }
  },
  async remove(id,etag) {
    if(!etag)throw Error('missing etag');
    await del(file(id),{ifMatch:etag,abortSignal:deadline()});
  }
};
