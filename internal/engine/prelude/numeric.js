function __numericSumItems(source) {
 const items=[]
 for(const x of source){
  if(typeof x!=="number")throw new TypeError("Math.sumPrecise expects an iterable of numbers.")
  items.push(x)
 }
 return items
}
