"use strict";
class Test262Error {
  constructor(message) {
    this.name = "Test262Error";
    this.message = message === undefined ? "" : String(message);
  }
  static thrower(message) { throw new Test262Error(message); }
}
function $DONOTEVALUATE() { throw "Test262: This statement should not be evaluated."; }
let $262done = false, $262error;
function $DONE(error) {
  if (!$262done) { $262done = true; $262error = error; }
}
function isPrimitive(value) {
  return !value || (typeof value !== "object" && typeof value !== "function");
}
const $262same = Object.is;
function $262array(a) {
  return Array.isArray(a) || (ArrayBuffer.isView(a) && !(a instanceof DataView));
}
function compareArray(a, b) {
  if (!$262array(a) || !$262array(b) || a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (!$262same(a[i], b[i])) return false;
  }
  return true;
}
compareArray.format = function (a) { return "[" + a.join(", ") + "]"; };
function $262fail(reason, message) {
  throw new Test262Error("assert: " + reason + (message === undefined ? "" : ": " + message));
}
function assert(value, message) {
  if (value !== true) $262fail("expected true", message);
}
assert.sameValue = function (a, b, message) {
  if (!$262same(a, b)) $262fail("SameValue failed", message);
};
assert.notSameValue = function (a, b, message) {
  if ($262same(a, b)) $262fail("notSameValue failed", message);
};
assert.compareArray = function (a, b, message) {
  if (!compareArray(a, b)) $262fail("compareArray failed", message);
};
assert.throws = function (expected, func, message) {
  try { func(); } catch (thrown) {
    if (isPrimitive(thrown) || thrown.constructor !== expected)
      $262fail("wrong exception", message);
    return;
  }
  $262fail("no exception", message);
};
