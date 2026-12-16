function __buildCollection(name,input,map){
 const result=__empty(name)
 if(input!==null&&input!==undefined)for(const item of input){
  if(map){
   if(__isNamespace(item)||item===null||item===undefined||(typeof item!=="object"&&typeof item!=="function"))
    throw new TypeError("new "+name+"(...) expects [key, value] pairs as entry objects.")
   result.set(item[0],item[1])
  }else result.add(item)
 }
 return result
}
function __newMap(input){return __buildCollection("Map",input,true)}
function __newSet(input){return __buildCollection("Set",input,false)}
function __newWeakMap(input){return __buildCollection("WeakMap",input,true)}
function __newWeakSet(input){return __buildCollection("WeakSet",input,false)}
function __eachMap(fn,ctx){__each(this,"Map",fn,ctx)}
function __eachSet(fn,ctx){__each(this,"Set",fn,ctx)}
function __each(self,name,fn,ctx){
 __collectionCheck(self,name,"forEach")
 __checkCallback(name+".forEach",fn)
 for(const [k,v] of self.entries())fn.call(ctx,v,k,self)
}
function __insertMap(k,fn){return __insert(this,"Map",k,fn)}
function __insertWeakMap(k,fn){return __insert(this,"WeakMap",k,fn)}
function __insert(self,name,k,fn){
 __collectionCheck(self,name,"getOrInsertComputed",k)
 __checkCallback(name+".getOrInsertComputed",fn)
 if(self.has(k))return self.get(k)
 const v=fn(k===0?0:k)
 self.set(k,v)
 return v
}
function __objectGroupBy(input,fn){
 __checkCallback("Object.groupBy",fn)
 if(input===null||input===undefined)throw new TypeError("Object.groupBy expects an iterable collection.")
 const groups=Object.create(null)
 let i=0
 for(const x of input){
  const key=__entryKey(fn(x,i++))
  if(!Object.hasOwn(groups,key))groups[key]=[]
  groups[key].push(x)
 }
 return groups
}
function __mapGroupBy(input,fn){
 __checkCallback("Map.groupBy",fn)
 if(input===null||input===undefined)throw new TypeError("Map.groupBy expects an iterable collection.")
 const groups=new Map()
 let i=0
 for(const x of input){
  const key=fn(x,i++)
  if(!groups.has(key))groups.set(key,[])
  groups.get(key).push(x)
 }
 return groups
}
Object.groupBy=__objectGroupBy
Map.groupBy=__mapGroupBy

function __setunion(other){return __setOperation("union",this,other)}
function __setintersection(other){return __setOperation("intersection",this,other)}
function __setdifference(other){return __setOperation("difference",this,other)}
function __setsymmetricDifference(other){return __setOperation("symmetricDifference",this,other)}
function __setisSubsetOf(other){return __setOperation("isSubsetOf",this,other)}
function __setisSupersetOf(other){return __setOperation("isSupersetOf",this,other)}
function __setisDisjointFrom(other){return __setOperation("isDisjointFrom",this,other)}
function __setOperation(op,left,right){
 __collectionCheck(left,"Set",op,right)
 if(right===null||right===undefined||(typeof right!=="object"&&typeof right!=="function"))
  throw new TypeError("Set."+op+" expects a Set-like object.")
 let size=right.size
 if(size!==null&&size!==undefined&&typeof size==="object"&&typeof size.valueOf==="function")size=size.valueOf()
 size=__setLikeSize(size,op)
 const has=right.has,keys=right.keys
 if(typeof has!=="function"||typeof keys!=="function")
  throw new TypeError("Set."+op+" expects callable 'has' and 'keys' methods.")
 const subset=op==="isSubsetOf",superset=op==="isSupersetOf",disjoint=op==="isDisjointFrom"
 const diff=op==="difference",intersection=op==="intersection"
 if((subset&&left.size>size)||(superset&&left.size<size))return false
 const out=subset||superset||disjoint?true:intersection?new Set():new Set(left)
 if(subset||((intersection||diff||disjoint)&&left.size<=size)){
  for(const x of diff?out:left){
   const found=has.call(right,x)
   if(subset&&!found||disjoint&&found)return false
   if(diff&&found)out.delete(x)
   if(intersection&&found)out.add(x)
  }
 }else{
  const it=keys.call(right)
  if(!Array.isArray(it)&&(it==null||typeof it.next!=="function"))throw new TypeError("Expected an iterator.")
  for(const x of Array.isArray(it)?it:__directIterable(it)){
   if(superset&&!left.has(x)||disjoint&&left.has(x))return false
   if(diff)out.delete(x)
   if(intersection&&left.has(x))out.add(x)
   if(op==="union")out.add(x)
   if(op==="symmetricDifference"){
    if(left.has(x))out.delete(x)
    else out.add(x)
   }
  }
 }
 return out
}