async function __translate(v){
 if(v instanceof Promise)return __translate(await v)
 if(typeof v==="function")return undefined
 if(v==null||typeof v!=="object")return v
 const copy=Array.isArray(v)?[]:{}
 for(const k of Object.keys(v))copy[k]=await __translate(v[k])
 return copy
}
async function __translateCall(fn,args){const translated=await __translate(args);return await fn(...translated)}


function __argumentValues() {
  const items = Object.values(this)
  let i = 0
  return { next: () => i < items.length ? { value: items[i++], done: false } : { done: true } }
}
