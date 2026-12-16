function __takeItem(s,rest){
 if(s.finished)return rest?[]:undefined
 const out=[]
 while(true){
  const r=__read(s)
  if(r.done){s.finished=true;return rest?out:undefined}
  s.active=true
  if(!rest)return r.value
  out.push(r.value)
 }
}
function __iterator(v,asynchronous,error){
 if(!__canIterate(v))__notIterable(v,error)
 let method,nativeAsync=false
 if(asynchronous){
  method=v[Symbol.asyncIterator]
  nativeAsync=method!=null
 }
 if(!nativeAsync)method=v[Symbol.iterator]
 if(method==null)__notIterable(v,error)
 if(typeof method!=="function")throw new TypeError("Iterator method must be a function.")
 let iter=method.call(v)
 if(Array.isArray(iter))iter=iter.values()
 if(iter==null||(typeof iter!=="object"&&typeof iter!=="function"))throw new TypeError("Iterator method result must be an object.")
 const next=iter.next
 if(typeof next!=="function")throw new TypeError("Iterator next must be a function.")
 return {iter,next,nativeAsync,active:false}
}
function __result(x,op){
 if(x==null||(typeof x!=="object"&&typeof x!=="function"))throw new TypeError("Iterator "+(op||"next")+"() result must be an object.")
 return x
}
function __read(s){
 s.active=false
 return __result(s.next.call(s.iter))
}
function __asyncRead(s){s.active=false;if(s.nativeAsync)return s.next.call(s.iter);return __adapt(s)}
async function __adapt(s){
 const r=__read(s),done=r.done
 let value
 try{value=await r.value}catch(e){if(!done&&s.iter.return!=null)s.iter.return();throw e}
 return {done,value}
}
function __close(s){
 if(!s.active)return
 const fn=s.iter.return
 if(fn==null)return
 if(typeof fn!=="function")throw new TypeError("Iterator return must be a function.")
 return __result(fn.call(s.iter),"return")
}
async function __asyncClose(s){
 if(!s.active)return
 const fn=s.iter.return
 if(fn==null)return
 if(typeof fn!=="function")throw new TypeError("Iterator return must be a function.")
 if(s.nativeAsync)__result(await fn.call(s.iter),"return")
 else await __result(fn.call(s.iter),"return").value
}
function __collect(v){
 __spreadSize(v)
 const out=[]
 for(const x of v)out.push(x)
 return out
}
function __delegate(v,asynchronous){
 if(v==null||typeof v!=="object"&&typeof v!=="string"&&typeof v!=="function")throw new TypeError("yield* requires a compatible iterable value.")
 let s=__iterator(v,asynchronous,"yield* requires a compatible iterable value.")
 let cmd={op:"next",value:undefined}
 while(true){
  const fn=cmd.op==="next"?s.next:s.iter[cmd.op]
  if(fn==null){
   if(cmd.op==="return")return __delegateReturn(cmd.value)
   __close({active:true,iter:s.iter})
   throw new TypeError("The delegated iterator does not provide a throw() method.")
  }
  if(typeof fn!=="function")throw new TypeError("Iterator "+cmd.op+" must be a function.")
  let r=fn.call(s.iter,cmd.value)
  if(s.nativeAsync)r=await r
  __result(r,cmd.op)
  const done=r.done
  let val;try{val=asynchronous&&!s.nativeAsync?await r.value:r.value}catch(e){if(!done&&cmd.op!=="return"&&s.iter.return!=null)s.iter.return();throw e}
  if(done)return cmd.op==="return"?__delegateReturn(val):val
  cmd=yield val
 }
}
function __directIterable(it){return {[Symbol.iterator]:()=>it}}
function __iteratorRecord(it,label){
 const next=it.next
 let closed=false
 return __wrapIterator({
  next(){
   if(closed)return {done:true}
   closed=true
   if(typeof next!=="function")throw new TypeError(label+" is not a function.")
   const r=__result(next.call(it))
   closed=!!r.done
   if(closed)return {done:true}
   return {done:false,value:r.value}
  },
  return(){
   if(!closed){
    closed=true
    __close({active:true,iter:it})
   }
   return {done:true}
  }
 })
}
function __iteratorFrom(source){
 if(__isNamespace(source)||source===null||source===undefined||typeof source!=="object"&&typeof source!=="string"&&typeof source!=="function")
  throw new TypeError("Iterator.from expects an iterable or iterator, received "+__describe(source)+".")
 const method=source[Symbol.iterator]
 if(method==null&&typeof source==="function"||method!=null&&typeof method!=="function")throw new TypeError("Iterator.from is not a function.")
 let it=method==null?source:method.call(source)
 if(Array.isArray(it))it=it.values()
 if(it==null||typeof it!=="object")throw new TypeError("Iterator method result must be an object.")
 if(__isIterator(it))return it
 return __iteratorRecord(it,__iteratorCallName("Iterator.from"))
}
Iterator.from=__iteratorFrom

function __itermap(fn){return __lazy(this,"map",fn)}
function __iterfilter(fn){return __lazy(this,"filter",fn)}
function __iterflatMap(fn){return __lazy(this,"flatMap",fn)}
function __itertake(n){return __lazy(this,"take",n)}
function __iterdrop(n){return __lazy(this,"drop",n)}
function __lazy(source,op,arg){
 if(op==="take"||op==="drop"){
  const n=Math.trunc(Number(arg))
  if(!(n>=0))throw new RangeError("Iterator.prototype."+op+" expects a non-negative count, received "+arg+".")
  arg=n
 }else if(typeof arg!=="function")throw new TypeError("Iterator.prototype."+op+" expects a function callback.")
 const record=__iteratorRecord(source,__iteratorCallName("Iterator.prototype."+op+".call"))
 return __iteratorHelper(__lazyGenerator(record,op,arg))
}
function __helperNext(){return __helperSource(this,"next").next()}
function __helperReturn(){return __helperSource(this,"return").return()}
function* __lazyGenerator(record,op,arg){
 let i=0
 if(op==="take"&&arg===0){record.return();return}
 for(const x of record){
  if(op==="map")yield arg(x,i)
  if(op==="filter"&&arg(x,i))yield x
  if(op==="flatMap"){
   const inner=arg(x,i)
   if(inner==null||typeof inner!=="object")throw new TypeError("Expected an iterable or iterator.")
   const it=inner[Symbol.iterator]==null?__iteratorRecord(inner,"The called value"):inner
   for(const y of it)yield y
  }
  if(op==="drop"&&i>=arg)yield x
  if(op==="take"){yield x;if(i+1>=arg)return}
  i++
 }
}
function __itertoArray(){return __eager(this,"toArray")}
function __iterforEach(fn){return __eager(this,"forEach",fn)}
function __itersome(fn){return __eager(this,"some",fn)}
function __iterevery(fn){return __eager(this,"every",fn)}
function __iterfind(fn){return __eager(this,"find",fn)}
function __iterreduce(fn,acc){return __eager(this,"reduce",fn,acc,arguments.length>1)}
function __eager(source,op,fn,acc,supplied){
 if(op!=="toArray"&&typeof fn!=="function")throw new TypeError("Iterator.prototype."+op+" expects a function callback.")
 const record=__iteratorRecord(source,__iteratorCallName("Iterator.prototype."+op+".call"))
 const out=[]
 let i=0
 for(const x of record){
  if(op==="toArray")out.push(x)
  else if(op==="reduce"){
   if(supplied)acc=fn(acc,x,i)
   else {acc=x;supplied=true}
  }else{
   const result=fn(x,i)
   if(op==="some"&&result)return true
   if(op==="every"&&!result)return false
   if(op==="find"&&result)return x
  }
  i++
 }
 if(op==="toArray")return out
 if(op==="reduce"){
  if(!supplied)throw new TypeError("Iterator.reduce of an empty iterator with no initial value.")
  return acc
 }
 if(op==="some")return false
 if(op==="every")return true
}
__installCollections()