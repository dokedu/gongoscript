function __promise(executor) {
 const d=Promise.withResolvers()
 try {executor(d.resolve,d.reject)}catch(e){d.reject(e)}
 return d.promise
}
async function __then(ok,bad){
 let x
 try{x=await this}catch(e){if(typeof bad==="function")return bad(e);throw e}
 if(typeof ok==="function")return ok(x)
 return x
}
function __catch(fn){return this.then(undefined,fn)}
async function __finally(fn){
 let x
 try{x=await this}catch(e){await fn();await null;throw e}
 await fn();await null
 return x
}
function __combine(op, values) {
 const d=Promise.withResolvers()
 if(!Array.isArray(values)&&typeof values!=="string"){
 if(values!=null&&__promiseIterable(values)&&values[Symbol.iterator]!=null){try{values=__collect(values)}catch(e){d.reject(e);return d.promise}}else{
 d.reject(new TypeError("Promise."+op+" expects a synchronous iterable, received "+__describe(values)+"."))
 return d.promise
 }}
 const out=[]
 let remaining=values.length
 const failed=()=>{
   const e=new AggregateError("All promises were rejected")
   e.errors=out
   d.reject(e)
 }
 if(!remaining){
  if(op==="race")d.reject(new TypeError("Promise.race([]) would never settle; provide at least one promise or value."))
  else if(op==="any")failed()
  else d.resolve(out)
 }
 for(let i=0;i<values.length;i++){
  Promise.resolve(values[i]).then(v=>{
   if(op==="any"||op==="race"){d.resolve(v);return}
   out[i]=op==="allSettled"?{status:"fulfilled",value:v}:v
   if(--remaining===0)d.resolve(out)
  },e=>{
   if(op==="all"||op==="race"){d.reject(e);return}
   out[i]=op==="allSettled"?{status:"rejected",reason:e}:e
   if(--remaining===0){if(op==="any")failed();else d.resolve(out)}
  })
 }
 return d.promise
}
Promise.all=v=>__combine("all",v)
Promise.allSettled=v=>__combine("allSettled",v)
Promise.race=v=>__combine("race",v)
Promise.any=v=>__combine("any",v)
Promise.try=async (fn,...args)=>{
 if(typeof fn!=="function")throw new TypeError("Promise.try expects a function, received "+__describe(fn)+".")
 const v=fn(...args)
 if(v&&typeof v==="object"&&!(v instanceof Promise)&&typeof v.then==="function")return new Promise(v.then)
 return v
}
