package engine

import (
	"math"
)

type propertyAttributes struct {
	accessor, writable, enumerable, configurable bool
}

func (m *machine) metadataOwn(v value, k string) bool {
	if functionField(v, k) {
		return !m.metadataObject(v, false).Deleted[k]
	}
	if v.K == "string" {
		if k == "length" {
			return true
		}
		i, ok := arrayIndex(k)
		return ok && i < int(m.get(v, "length").N)
	}
	if v.K == "array" && k == "Symbol.iterator" || v.K == "native" && v.R == 0 {
		_, ok := m.metadataObject(v, false).Props[k]
		return ok
	}
	return m.has(v, k)
}

func (m *machine) attributes(v value, k string) propertyAttributes {
	o := m.metadataObject(v, false)
	_, getter := o.Getters[k]
	_, setter := o.Setters[k]
	a := propertyAttributes{accessor: getter || setter, writable: !o.Frozen && !o.Const[k], enumerable: !o.Hidden[k], configurable: !o.Sealed && !o.Fixed[k]}
	if functionField(v, k) {
		if _, ok := o.Const[k]; !ok {
			a.writable = false
		}
		if _, ok := o.Hidden[k]; !ok {
			a.enumerable = false
		}
	}
	if v.K == "string" {
		a.writable = false
		a.configurable = false
		a.enumerable = k != "length"
	}
	if k == "prototype" && (v.K == "native" || v.K == "class") {
		a.writable = false
		a.configurable = false
	}
	if k == "length" && v.K == "array" {
		a.enumerable = false
		a.configurable = false
	}
	return a
}

func (m *machine) descriptor(v value, k string) value {
	if !m.metadataOwn(v, k) {
		return value{}
	}
	o := m.metadataObject(v, false)
	attrs := m.attributes(v, k)
	d := m.alloc("object")
	p := m.Heap[d.R]
	if attrs.accessor {
		p.put("get", o.Getters[k])
		p.put("set", o.Setters[k])
	} else {
		p.put("value", m.get(v, k))
		p.put("writable", boolean(attrs.writable))
	}
	p.put("enumerable", boolean(attrs.enumerable))
	p.put("configurable", boolean(attrs.configurable))
	return d
}

func (m *machine) descriptorFields(d value) map[string]value {
	if d.R == 0 {
		m.fail("TypeError", "Property description must be an object: "+m.collectionDescription(d))
	}
	spec := map[string]value{}
	for _, k := range []string{"enumerable", "configurable", "value", "writable", "get", "set"} {
		if m.ownerOf(d, k) == nil {
			continue
		}
		x := m.boundaryRead(d, k)
		if (k == "get" || k == "set") && x.K != "" && unary("typeof", x).S != "function" {
			title := "Getter"
			if k == "set" {
				title = "Setter"
			}
			m.fail("TypeError", title+" must be a function: "+m.collectionDescription(x))
		}
		spec[k] = x
	}
	_, g := spec["get"]
	_, s := spec["set"]
	_, w := spec["writable"]
	_, x := spec["value"]
	if (g || s) && (w || x) {
		m.fail("TypeError", "Invalid property descriptor. Cannot both specify accessors and a value or writable attribute.")
	}
	return spec
}

func samePropertyValue(a, b value) bool {
	if a.K == "number" && b.K == "number" {
		return math.Float64bits(a.N) == math.Float64bits(b.N) || math.IsNaN(a.N) && math.IsNaN(b.N)
	}
	return a == b
}

func (m *machine) defineProperty(v value, k string, d value) {
	if v.R == 0 && v.K != "native" {
		m.fail("TypeError", "Object.defineProperty called on non-object")
	}
	m.applyDescriptor(v, k, m.descriptorFields(d))
}

func (m *machine) applyDescriptor(v value, k string, spec map[string]value) {
	o := m.metadataObject(v, true)
	exists := m.metadataOwn(v, k)
	if !exists && o.NonExtensible {
		m.fail("TypeError", "Cannot define property "+k+", object is not extensible")
	}
	get, g := spec["get"]
	set, s := spec["set"]
	x, has := spec["value"]
	w, hasW := spec["writable"]
	en, hasEn := spec["enumerable"]
	conf, hasConf := spec["configurable"]
	if v.K == "array" {
		if k == "length" {
			if hasW && !w.truth() {
				m.fail("TypeError", "Making an array's length read-only is not supported; use Object.freeze.")
			}
			if g || s || en.truth() || conf.truth() {
				m.fail("TypeError", "Cannot redefine property: length")
			}
			if has {
				m.set(v, k, x)
			}
			return
		}
		if i, ok := arrayIndex(k); ok && i < maxArrayLength {
			if g || s {
				m.fail("TypeError", "Accessor properties are not supported on array elements; store the value or use a plain object.")
			}
			if hasEn && !en.truth() || hasW && w.truth() == o.Frozen || hasConf && conf.truth() == o.Sealed {
				m.fail("TypeError", "Array elements share their attributes; only writable, enumerable and configurable equal to the array's are supported.")
			}
			if has || !exists {
				m.set(v, k, x)
			}
			return
		}
	}
	var old propertyAttributes
	if exists {
		old = m.attributes(v, k)
	}
	accessor := g || s || old.accessor && !has && !hasW
	if exists && !old.configurable {
		invalid := conf.truth() || hasEn && en.truth() != old.enumerable || accessor != old.accessor
		if old.accessor {
			invalid = invalid || g && get != o.Getters[k] || s && set != o.Setters[k]
		} else if !old.writable {
			invalid = invalid || w.truth() || has && !samePropertyValue(x, m.get(v, k))
		}
		if invalid {
			m.fail("TypeError", "Cannot redefine property: "+k)
		}
	}
	if !exists {
		m.charge(128 + len(k))
	}
	if accessor {
		if o.Getters == nil {
			o.Getters = map[string]value{}
		}
		if o.Setters == nil {
			o.Setters = map[string]value{}
		}
		if g || !old.accessor {
			o.Getters[k] = get
		}
		if s || !old.accessor {
			o.Setters[k] = set
		}
		o.put(k, value{})
	} else if has || !exists || old.accessor {
		delete(o.Getters, k)
		delete(o.Setters, k)
		if o.Typed != nil && m.typedSet(v, k, x) {
			return
		}
		o.put(k, x)
	}
	delete(o.Deleted, k)
	if o.Hidden == nil {
		o.Hidden = map[string]bool{}
	}
	if o.Const == nil {
		o.Const = map[string]bool{}
	}
	if o.Fixed == nil {
		o.Fixed = map[string]bool{}
	}
	if hasEn || !exists {
		o.Hidden[k] = !en.truth()
	}
	if hasConf || !exists {
		o.Fixed[k] = !conf.truth()
	}
	if hasW || !exists || old.accessor != accessor {
		o.Const[k] = !w.truth()
	}
}

// Defining multiple properties first reads all descriptors. A throwing
// getter in a later field must not leave the target partially modified.
func (m *machine) defineProperties(v, d value) {
	if v.R == 0 && v.K != "native" {
		m.fail("TypeError", "Object.defineProperties called on non-object")
	}
	m.objectReceiver("Object.defineProperties", d)
	keys := m.enumerableKeys(d)
	fields := make([]map[string]value, len(keys))
	for i, k := range keys {
		fields[i] = m.descriptorFields(m.boundaryRead(d, k))
	}
	for i, k := range keys {
		m.applyDescriptor(v, k, fields[i])
	}
}

func (m *machine) integrity(v value, frozen bool) bool {
	if v.R == 0 && v.K != "native" {
		return true
	}
	o := m.metadataObject(v, false)
	if !o.NonExtensible {
		return false
	}
	if o.Frozen || o.Sealed && !frozen {
		return true
	}
	if v.K == "array" && frozen {
		return false
	}
	for _, k := range m.ownNames(v, false) {
		a := m.attributes(v, k)
		if a.configurable || frozen && !a.accessor && a.writable {
			return false
		}
	}
	return true
}

func (m *machine) deleteProperty(v value, k string) {
	if v.nullish() {
		m.fail("TypeError", "Cannot read properties of "+v.text()+" (reading '"+k+"').")
	}
	if v.K == "host" || v.R == 0 && v.K != "native" {
		m.fail("TypeError", "Only data fields may be deleted.")
	}
	if !m.metadataOwn(v, k) {
		return
	}
	// Integer-indexed exotic objects report configurable descriptors but
	// their backing store does not support deleting an in-range element.
	_, indexed := arrayIndex(k)
	if !m.attributes(v, k).configurable || indexed && m.Heap[v.R].Typed != nil {
		m.fail("TypeError", "Cannot delete property '"+k+"'.")
	}
	o := m.metadataObject(v, true)
	if i, index := arrayIndex(k); index && v.K == "array" && i < len(o.Items) {
		o.Items[i] = value{K: "hole"}
	}
	delete(o.Props, k)
	delete(o.Getters, k)
	delete(o.Setters, k)
	delete(o.Hidden, k)
	delete(o.Const, k)
	delete(o.Fixed, k)
	if functionField(v, k) || v.K == "native" {
		if o.Deleted == nil {
			o.Deleted = map[string]bool{}
		}
		o.Deleted[k] = true
	}
	for i, key := range o.Keys {
		if key == k {
			o.Keys = append(o.Keys[:i], o.Keys[i+1:]...)
			break
		}
	}
}
