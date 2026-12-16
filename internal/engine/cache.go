package engine

import (
	"container/list"
	"strings"
	"sync"
)

// Script contains only immutable data. VM state belongs to each Program.
type Script struct {
	builders map[int]*numericLoop
	kernels  map[int]*scalarKernel
	source   string
	code     []instruction
}

// Bound retained source and bytecode separately: short, dense scripts can
// produce many instructions. Large programs still compile and execute.
const (
	maxScripts      = 64
	maxSource       = 128 << 10
	maxInstructions = 32 << 10
)

type Cache struct {
	mu           sync.Mutex
	entries      map[string]*list.Element
	recent       list.List
	instructions int
}

func (c *Cache) lookup(source string) *Script {
	if e := c.entries[source]; e != nil {
		c.recent.MoveToFront(e)
		return e.Value.(*Script)
	}
	return nil
}

func (c *Cache) Compile(source string) (*Script, error) {
	cacheable := c != nil && len(source) <= maxSource
	if cacheable {
		c.mu.Lock()
		s := c.lookup(source)
		c.mu.Unlock()
		if s != nil {
			return s, nil
		}
		// Tokens may retain substrings. Don't pin a caller's larger buffer.
		source = strings.Clone(source)
	}
	// Parsing a miss must not block concurrent hits.
	code, err := compile(source)
	if err != nil {
		return nil, err
	}
	s := &Script{source: source, code: code}
	s.planKernels()
	if !cacheable || cap(code) > maxInstructions {
		return s, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if existing := c.lookup(source); existing != nil {
		return existing, nil
	}
	if c.entries == nil {
		c.entries = make(map[string]*list.Element)
	}
	for len(c.entries) >= maxScripts || c.instructions+cap(code) > maxInstructions {
		old := c.recent.Remove(c.recent.Back()).(*Script)
		delete(c.entries, old.source)
		c.instructions -= cap(old.code)
	}
	c.entries[source] = c.recent.PushFront(s)
	c.instructions += cap(code)
	return s, nil
}
