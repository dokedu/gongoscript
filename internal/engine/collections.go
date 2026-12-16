package engine

import "math"

// The index maps keys to insertion-ordered slots. Deleted slots remain
// tombstones so a live iterator can continue from its current position.
type collection struct {
	Slots        map[value]int
	Keys, Values []value
}

func collectionKey(v value) value {
	if math.IsNaN(v.N) {
		return value{K: "nan"}
	}
	return v
}
func (m *machine) collectionMethod(name string, self value, args []value) value {
	o := m.Heap[self.R]
	c := o.Collection
	if c == nil {
		m.fail("TypeError", "Incompatible collection receiver")
	}
	key, x := arg(args, 0), arg(args, 1)
	if key.N == 0 {
		key.N = 0
	}
	id := collectionKey(key)
	i, ok := c.Slots[id]
	switch name {
	case "has":
		return boolean(ok)
	case "get":
		if ok {
			return c.Values[i]
		}
		return value{}
	case "delete":
		if ok {
			delete(c.Slots, id)
			c.Keys[i] = value{K: "hole"}
			c.Values[i] = value{}
		}
		return boolean(ok)
	case "clear":
		for i := range c.Keys {
			c.Keys[i] = value{K: "hole"}
		}
		clear(c.Values)
		clear(c.Slots)
		return value{}
	case "set", "add", "getOrInsert":
		if name == "add" {
			x = key
		}
		if ok && name == "getOrInsert" {
			return c.Values[i]
		}
		if !ok {
			m.charge(192)
			i = len(c.Keys)
			c.Slots[id] = i
			c.Keys = append(c.Keys, key)
			c.Values = append(c.Values, x)
		} else {
			c.Values[i] = x
		}
		if name == "getOrInsert" {
			return x
		}
		return self
	case "keys", "values", "entries":
		out := m.array(nil)
		dest := m.Heap[out.R]
		m.charge(64 * len(c.Slots))
		for i, k := range c.Keys {
			if k.K == "hole" {
				continue
			}
			v := c.Values[i]
			if name == "entries" {
				v = m.array([]value{k, v})
			} else if name == "keys" {
				v = k
			}
			dest.Items = append(dest.Items, v)
		}
		return out
	}
	m.fail("TypeError", "Invalid collection method")
	return value{}
}
