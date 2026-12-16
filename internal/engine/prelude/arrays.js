function __fromEntries(input) {
 const result={}
 for(const pair of input){
  if(__isNamespace(pair)||pair===null||pair===undefined||typeof pair!=="object"&&typeof pair!=="function")throw new TypeError("Object.fromEntries expects [key, value] entry objects.")
  const k=__entryKey(pair[0])
  result[k]=pair[1]
 }
 return result
}
function __arrayLikeLength(input){
 const n=Math.trunc(Number(input.length))
 if(n>16777216)throw new RangeError("Invalid array length.")
 return n
}
function __from(input,fn,receiver){
 const result=[]
 let i=0
 if(fn!==undefined)__checkCallback("Array.from",fn)
 __checkFrom(input,false)
 const method=input[Symbol.iterator]
 if(method==null){
  const n=__arrayLikeLength(input)
  while(i<n){
   const v=input[i]
   result.push(fn===undefined?v:fn.call(receiver,v,i))
   i++
  }
 }else{
  if(typeof method!=="function")throw new TypeError("Iterator method must be a function.")
  for(const v of input){
   result.push(fn===undefined?v:fn.call(receiver,v,i))
   i++
  }
 }
 return result
}
async function __fromAsync(input,...args){
 const out=[]
 let i=0
 if(args[0]!==undefined)__checkCallback("Array.fromAsync",args[0])
 __checkFrom(input,true)
 if(input[Symbol.asyncIterator]==null&&input[Symbol.iterator]==null){
  const n=__arrayLikeLength(input)
  while(i<n){
   const v=await input[i]
   out.push(args[0]===undefined?v:await args[0].call(args[1],v,i))
   i++
  }
 }else{
  for await(const v of input){
   out.push(args[0]===undefined?v:await args[0].call(args[1],v,i))
   i++
  }
 }
 return out
}
Array.from=__from
Array.fromAsync=__fromAsync
Object.fromEntries=__fromEntries
function __map(fn,ctx){
 const n=__checkArray(this,"map",fn),out=new Array(n)
 for(let i=0;i<n;i++)if(i in this)out[i]=fn.call(ctx,this[i],i,this)
 return out
}
function __filter(fn,ctx){
 const n=__checkArray(this,"filter",fn),out=[]
 for(let i=0;i<n;i++)if(i in this){
  const v=this[i]
  if(fn.call(ctx,v,i,this))out.push(v)
 }
 return out
}
function __reduce(fn,acc){
 let supplied=arguments.length>1
 const n=__checkArray(this,"reduce",fn)
 for(let i=0;i<n;i++)if(i in this){
  if(supplied)acc=fn(acc,this[i],i,this)
  else {acc=this[i];supplied=true}
 }
 if(!supplied)throw new TypeError("Array.reduce of an empty array with no initial value.")
 return acc
}
function __reduceRight(fn,acc){
 let supplied=arguments.length>1
 const n=__checkArray(this,"reduceRight",fn)
 for(let i=n-1;i>=0;i--)if(i in this){
  if(supplied)acc=fn(acc,this[i],i,this)
  else {acc=this[i];supplied=true}
 }
 if(!supplied)throw new TypeError("Array.reduceRight of an empty array with no initial value.")
 return acc
}
function __forEach(fn,ctx){const n=__checkArray(this,"forEach",fn);for(let i=0;i<n;i++)if(i in this)fn.call(ctx,this[i],i,this)}
function __some(fn,ctx){const n=__checkArray(this,"some",fn);for(let i=0;i<n;i++)if(i in this&&fn.call(ctx,this[i],i,this))return true;return false}
function __every(fn,ctx){const n=__checkArray(this,"every",fn);for(let i=0;i<n;i++)if(i in this&&!fn.call(ctx,this[i],i,this))return false;return true}
function __find(fn,ctx){
 const n=__checkArray(this,"find",fn)
 for(let i=0;i<n;i++){const v=this[i];if(fn.call(ctx,v,i,this))return v}
}
function __findLast(fn,ctx){
 const n=__checkArray(this,"findLast",fn)
 for(let i=n-1;i>=0;i--){const v=this[i];if(fn.call(ctx,v,i,this))return v}
}
function __findIndex(fn,ctx){const n=__checkArray(this,"findIndex",fn);for(let i=0;i<n;i++)if(fn.call(ctx,this[i],i,this))return i;return -1}
function __findLastIndex(fn,ctx){const n=__checkArray(this,"findLastIndex",fn);for(let i=n-1;i>=0;i--)if(fn.call(ctx,this[i],i,this))return i;return -1}
function __flatMap(fn,ctx){
 const n=__checkArray(this,"flatMap",fn),out=[]
 for(let i=0;i<n;i++)if(i in this){
  const v=fn.call(ctx,this[i],i,this)
  if(Array.isArray(v)){
   for(let j=0;j<v.length;j++)if(j in v)out.push(v[j])
  }else out.push(v)
 }
 return out
}
function __copyIndex(x){
 if(x!==null&&typeof x==="object"&&typeof x.valueOf==="function")return x.valueOf()
 return x
}
function __copyWithin(target,start,end){
 const n=__checkArray(this,"copyWithin")
 return __arrayCopyWithin(this,__copyIndex(target),__copyIndex(start),__copyIndex(end),n)
}
function __arraytoString(){
 __checkStringReceiver(this)
 const join=this.join
 if(typeof join==="function")return join.call(this)
 return Object.prototype.toString.call(this)
}
function __arraytoLocaleString(){
 const locales=arguments[0],options=arguments[1]
 const n=__checkArray(this,"toLocaleString")
 const out=[]
 for(let i=0;i<n;i++){
  const x=this[i]
  out.push(x===null||x===undefined?"":typeof x.toLocaleString==="function"?x.toLocaleString(locales,options):String(x))
 }
 return out.join()
}
function __toSorted(fn){
 __checkArray(this,"toSorted")
 if(fn!==undefined)__checkCallback("Array.toSorted",fn)
 const copy=__denseArrayCopy(this)
 if(fn===undefined)return __defaultSort(copy,"toSorted")
 return __sort.call(copy,fn)
}
function __sort(fn){
 const length=__checkArray(this,"sort")
 if(fn===undefined)return __defaultSort(this)
 __checkCallback("Array.sort",fn)
 let a=[],total=0
 for(let i=0;i<length;i++)if(i in this){
  total++
  const item=this[i]
  if(item!==undefined)a.push(item)
 }
 const n=a.length
 let tmp=new Array(n)
 for(let width=1;width<n;width*=2){
  for(let start=0;start<n;start+=2*width){
   let i=start,j=start+width
   const middle=Math.min(j,n),end=Math.min(start+2*width,n)
   for(let k=start;k<end;k++)tmp[k]=i<middle&&(j>=end||!(fn(a[i],a[j])>0))?a[i++]:a[j++]
  }
  const swap=a;a=tmp;tmp=swap
 }
 for(let i=0;i<n;i++)this[i]=a[i]
 for(let i=n;i<total;i++)this[i]=undefined
 for(let i=total;i<length;i++)delete this[i]
 return this
}