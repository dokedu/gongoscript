package engine

import "strings"

// Install after prelude declarations so callback methods can be ordinary
// JS closures. Accessors stay on the prototype, out of Object.keys.
func (m *machine) webInstall() {
	root := m.Heap[1].Props
	for _, spec := range []struct {
		class                   string
		length                  int
		static, fields, methods string
	}{
		{"RegExp", 2, "escape", "source flags lastIndex hasIndices global ignoreCase multiline sticky unicode unicodeSets dotAll", "exec test toString"},
		{"Date", 7, "now parse UTC", "", "getTime valueOf toISOString toJSON toString toDateString toTimeString toUTCString toGMTString toLocaleString toLocaleDateString toLocaleTimeString getFullYear getMonth getDate getDay getHours getMinutes getSeconds getMilliseconds getUTCFullYear getUTCMonth getUTCDate getUTCDay getUTCHours getUTCMinutes getUTCSeconds getUTCMilliseconds getTimezoneOffset setTime setMilliseconds setUTCMilliseconds setSeconds setUTCSeconds setMinutes setUTCMinutes setHours setUTCHours setDate setUTCDate setMonth setUTCMonth setFullYear setUTCFullYear"},
		{"URL", 1, "canParse parse", webURLKeys, "toString toJSON"},
		{"URLSearchParams", 0, "", "size", "append delete get getAll has set sort keys values entries toString forEach"},
		{"Headers", 0, "", "", "append delete get getSetCookie has set keys values entries forEach"},
		{"String", 1, "fromCharCode fromCodePoint raw", "", "toString valueOf toLowerCase toUpperCase toLocaleLowerCase toLocaleUpperCase trim trimStart trimLeft trimEnd trimRight localeCompare normalize split slice includes startsWith endsWith indexOf lastIndexOf replace replaceAll match matchAll search repeat padStart padEnd charAt at substring substr isWellFormed toWellFormed charCodeAt codePointAt concat"},
	} {
		class := spec.class
		ctor := root[class]
		if ctor.R == 0 {
			continue
		}
		c := m.Heap[ctor.R]
		proto := root["__webProto"+class]
		if class == "String" {
			proto = c.Props["prototype"]
		}
		if proto.R == 0 {
			continue
		}
		p := m.Heap[proto.R]
		c.hidden("length", num(float64(spec.length)))
		c.hidden("name", str(class))
		c.hidden("prototype", proto)
		for _, k := range strings.Fields(spec.static) {
			method, _ := m.webGet(ctor, k)
			if k == "UTC" {
				method.R = m.alloc("object").R
				m.Heap[method.R].hidden("length", num(7))
				m.Heap[method.R].hidden("name", str(k))
			}
			c.hidden(k, method)
		}
		p.hidden("constructor", ctor)
		for _, k := range strings.Fields(spec.fields) {
			m.accessor(proto, k, native("webget."+k), "get", true)
			m.accessor(proto, k, native("webset."+k), "set", true)
		}
		for _, k := range strings.Fields(spec.methods) {
			receiver := proto
			if class == "String" {
				receiver = str("")
			}
			method, ok := m.webGet(receiver, k)
			if !ok {
				switch k {
				case "trimLeft":
					method = native("webstr.trimStart")
				case "trimRight":
					method = native("webstr.trimEnd")
				default:
					method = native("str." + k)
				}
			}
			if method.K == "closure" {
				m.Heap[method.R].Name = k
			}
			p.hidden(k, method)
		}
	}
}
