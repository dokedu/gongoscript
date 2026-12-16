// User callbacks run on normal VM frames. In particular a host call may
// suspend the run with a partially filled map or merge still on the stack.
function __typedCollect(src, method) {
  return __collect(__directIterable(method.call(src)))
}

function __typedfrom(src) {
  const fn = arguments[1], ctx = arguments[2]
  const input = __typedInput(this, src, fn)
  if (fn === undefined) return __typedMake(this, input)
  const out = __typedMake(this, input.length, true)
  for (let i = 0; i < out.length; i++) out[i] = fn.call(ctx, input[i], i)
  return out
}

function __typedmap(fn) {
  const n = __typedCheck(this, "map", fn), ctx = arguments[1]
  const out = __typedMake(this, n, true)
  for (let i = 0; i < n; i++) out[i] = fn.call(ctx, this[i], i, this)
  return out
}

function __typedfilter(fn) {
  const n = __typedCheck(this, "filter", fn), ctx = arguments[1], out = []
  for (let i = 0; i < n; i++) {
    const x = this[i]
    if (fn.call(ctx, x, i, this)) out.push(x)
  }
  return __typedMake(this, out)
}

function __typedforEach(fn) {
  const n = __typedCheck(this, "forEach", fn), ctx = arguments[1]
  for (let i = 0; i < n; i++) fn.call(ctx, this[i], i, this)
}

function __typedSearch(src, method, fn, ctx, reverse, index) {
  const n = __typedCheck(src, method, fn)
  for (let j = 0; j < n; j++) {
    const i = reverse ? n - 1 - j : j, x = src[i]
    if (fn.call(ctx, x, i, src)) return index ? i : x
  }
  return index ? -1 : undefined
}
function __typedfind(fn) {
  return __typedSearch(this, "find", fn, arguments[1], false, false)
}
function __typedfindIndex(fn) {
  return __typedSearch(this, "findIndex", fn, arguments[1], false, true)
}
function __typedfindLast(fn) {
  return __typedSearch(this, "findLast", fn, arguments[1], true, false)
}
function __typedfindLastIndex(fn) {
  return __typedSearch(this, "findLastIndex", fn, arguments[1], true, true)
}
function __typedsome(fn) {
  return __typedSearch(this, "some", fn, arguments[1], false, true) >= 0
}
function __typedevery(fn) {
  const n = __typedCheck(this, "every", fn), ctx = arguments[1]
  for (let i = 0; i < n; i++) if (!fn.call(ctx, this[i], i, this)) return false
  return true
}

function __typedFold(src, method, fn, acc, supplied, reverse) {
  const n = __typedCheck(src, method, fn, supplied)
  for (let j = 0; j < n; j++) {
    const i = reverse ? n - 1 - j : j
    acc = supplied || j > 0 ? fn(acc, src[i], i, src) : src[i]
  }
  return acc
}
function __typedreduce(fn) {
  return __typedFold(this, "reduce", fn, arguments[1], arguments.length > 1, false)
}
function __typedreduceRight(fn) {
  return __typedFold(this, "reduceRight", fn, arguments[1], arguments.length > 1, true)
}

// A comparator can throw or mutate the source. Sort a copy before committing.
function __typedMerge(a, tmp, lo, hi, fn) {
  if (hi - lo < 2) return
  const mid = (lo + hi) >>> 1
  __typedMerge(a, tmp, lo, mid, fn)
  __typedMerge(a, tmp, mid, hi, fn)
  for (let i = lo; i < mid; i++) tmp[i] = a[i]
  let left = lo, right = mid
  for (let dst = lo; left < mid; dst++) {
    if (right < hi && +fn(tmp[left], a[right]) > 0) a[dst] = a[right++]
    else a[dst] = tmp[left++]
  }
}
function __typedSortImpl(src, method, fn) {
  const n = __typedCheck(src, method, fn)
  if (fn === undefined) return __typedDefaultSort(src, method)
  const sorted = __typedMake(src, src)
  __typedMerge(sorted, [], 0, n, fn)
  if (method === "toSorted") return sorted
  for (let i = 0; i < n; i++) src[i] = sorted[i]
  return src
}
function __typedsort(fn) {
  return __typedSortImpl(this, "sort", fn)
}
function __typedtoSorted(fn) {
  return __typedSortImpl(this, "toSorted", fn)
}
__typedInstall()