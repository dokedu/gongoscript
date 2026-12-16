// Keep user callbacks in VM frames so their effects and exceptions have
// the same ordering as ordinary calls, including across suspension.
function __webStringValue(x) {
 if (x != null && typeof x === "object" && typeof x.toString === "function") return String(x.toString())
 return String(x)
}
function __webPattern(x){
 if(x===undefined || x instanceof RegExp)return x
 return __webStringValue(x)
}
function __webmatch(p){return __webMatches(this,__webPattern(p),"match")}
function __websearch(p){return __webMatches(this,__webPattern(p),"search")}
function __webmatchAll(p){return __webMatches(this,__webPattern(p),"matchAll")}
function __webreplace(p,fn){return __webReplaceImpl(this,p,fn,"replace")}
function __webreplaceAll(p,fn){return __webReplaceImpl(this,p,fn,"replaceAll")}
function __webReplaceImpl(s,p,fn,op){
 const matches=__webMatches(s,p,op,fn)
 const out=[]
 for(const match of matches){
  if(typeof fn==="function"){
   const a=[...match,match.index,s]
   if(match.groups!==undefined)a.push(match.groups)
   out.push(__webCoerce(fn.apply(undefined,a)))
  }else out.push(__webSub(match,fn))
 }
 return __webReplace(s,matches,out)
}
function __webEach(fn,ctx){
 if(typeof fn!=="function")throw new TypeError(this.constructor.name+".forEach expects a function callback.")
 for(const [k,v] of this.entries())fn.call(ctx,v,k,this)
}
function __weblocaleCompare(other,locales,opts){
 if(opts==null)return __webCompare(this,other,locales,opts)
 const options={}
 for(const key of ["usage","localeMatcher","collation","numeric","caseFirst","sensitivity","ignorePunctuation"]){
  const v=opts[key]
  if(v!==undefined)options[key]=typeof v==="object"&&v!==null?__webStringValue(v):v
 }
 return __webCompare(this,other,locales,options)
}

__webInstall()
