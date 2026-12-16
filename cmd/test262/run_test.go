package main

import "testing"

func TestHarness(t *testing.T) {
	rt := newRuntime()
	for _, tc := range []struct{ code, phase, want string }{
		{`assert(true); assert.sameValue(NaN, NaN); assert.notSameValue(-0,0); assert.compareArray([1],[1]);`, "", "pass"},
		{`assert.sameValue(1,2)`, "", "assert"},
		{`assert(1)`, "", "assert"},
		{`assert.throws(TypeError, function(){throw new TypeError()})`, "", "pass"},
		{`assert.throws(Test262Error, function(){throw new Test262Error()})`, "", "pass"},
		{`assert.throws(TypeError, function(){throw new RangeError()})`, "", "assert"},
		{`assert.compareArray(new Uint8Array([1]),[1])`, "", "pass"},
		{`$DONE(); $DONE(1)`, "async", "pass"},
		{`$DONE(null)`, "async", "async"},
		{`1`, "async", "async"},
		{`let = ;`, "parse", "pass"},
		{`$DONOTEVALUATE()`, "parse", "ExecutionFailure"},
		{`throw 1`, "runtime", "pass"},
		{`1`, "runtime", "unexpected completion"},
	} {
		c := fixture{source: tc.code}
		if tc.phase == "async" {
			c.meta.flags = []string{"async"}
		} else {
			c.meta.phase = tc.phase
		}
		o := runCase(rt, c, nil)
		if o.Status != tc.want {
			t.Errorf("%s: got %s (%s), want %s", tc.code, o.Status, o.Diagnostic, tc.want)
		}
	}
}

func TestSelection(t *testing.T) {
	m := manifest{Directories: []string{"language"}, Features: []string{"Proxy"}, Sources: []string{"nans.js"}}
	for _, tc := range []struct {
		source string
		want   bool
	}{
		{"/*---\rfeatures:\r  - Proxy\r---*/", false},
		{"/*---\rincludes: [unknown.js]\r---*/", false},
		{"/*---\nincludes: [nans.js]\ndescription: Symbol\n---*/ Symbol.iterator; Symbol.asyncIterator", true},
		{"Symbol.iterator; Symbol.for('x')", false},
	} {
		meta, code := parse(tc.source)
		if m.accepts("language/test.js", meta, code) != tc.want {
			t.Errorf("unexpected selection: %q", tc.source)
		}
	}
}
