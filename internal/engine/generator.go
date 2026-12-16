package engine

// Abrupt completions must survive suspension in a finally block.
type completionRecord struct {
	Op            string
	Value         value
	PC, Env, Keep int
}
type generator struct {
	Task                          *task
	Async, Running, Started, Done bool
	Requests                      []generatorRequest
}
type generatorRequest struct {
	Op      string
	Value   value
	Promise int
}

func (m *machine) transfer(t *task, r completionRecord) error {
	for len(t.Frames) > 0 {
		f := t.frame()
		for len(f.Handlers) > r.Keep {
			i := len(f.Handlers) - 1
			h := f.Handlers[i]
			f.Handlers = f.Handlers[:i]
			if !h.Finally && r.Op != "throw" {
				continue
			}
			f.PC = h.PC
			f.Env = h.Env
			t.Stack = t.Stack[:h.Stack]
			f.Pending = f.Pending[:h.Pending]
			if h.Finally {
				f.Pending = append(f.Pending, r)
			} else {
				t.push(r.Value)
			}
			return nil
		}
		if r.Op == "jump" {
			f.PC = r.PC
			f.Env = r.Env
			return nil
		}
		if r.Op == "return" {
			if f.Override != nil {
				r.Value = *f.Override
			}
			if f.Instance != 0 && r.Value.R == 0 {
				if f.Derived && r.Value.K != "" {
					m.fail("TypeError", "Derived constructors may only return object or undefined")
				}
				this := m.Heap[f.Local].Props["this"]
				if this.K == "uninitializedThis" {
					m.fail("ReferenceError", beforeSuper)
				}
				r.Value = this
			}
			if f.SuperCall {
				caller := &t.Frames[len(t.Frames)-2]
				m.Heap[caller.Local].Props["this"] = r.Value
			}
		}
		if f.Recycle {
			m.releaseScope(f.Local)
		}
		t.Stack = t.Stack[:f.Base]
		t.Frames = t.Frames[:len(t.Frames)-1]
		if r.Op == "return" {
			if len(t.Frames) == 0 {
				if t.Generator == 0 && r.Value.K == "promise" {
					t.Wait = r.Value.R
					t.Frames = []frame{{PC: len(library) + len(m.code) - 1}}
					return nil
				}
				return m.finish(t, r.Value, false)
			}
			t.push(r.Value)
			return nil
		}
	}
	return m.finish(t, r.Value, true)
}

func (m *machine) generatorCall(t *task, receiver value, op string, v value) {
	if receiver.K != "generator" {
		m.fail("TypeError", "incompatible generator receiver")
	}
	g := m.Heap[receiver.R].Generator
	if g.Running && !g.Async {
		m.fail("TypeError", "Generator is already running")
	}
	p := m.alloc("promise")
	if g.Async {
		t.push(p)
	} else {
		t.Wait = p.R
	}
	if !g.Started && !g.Done && !g.Running {
		g.Task.frame().Depth = t.frame().Depth + 1
	}
	g.Requests = append(g.Requests, generatorRequest{op, v, p.R})
	if !g.Running {
		m.startGenerator(g)
	}
}
func (m *machine) startGenerator(g *generator) {
	if len(g.Requests) == 0 {
		return
	}
	g.Running = true
	t := g.Task
	t.Resume = true
	m.Tasks = append([]*task{t}, m.Tasks...)
}
func (m *machine) resumeGenerator(t *task) error {
	g := m.Heap[t.Generator].Generator
	req := g.Requests[0]
	if g.Async && req.Op == "return" && req.Value.K == "promise" {
		p := m.Heap[req.Value.R]
		if !p.Settled {
			t.Wait = req.Value.R
			return nil
		}
		req.Value = p.Result
		if p.Rejected {
			req.Op = "throw"
		}
	}
	t.Resume = false
	if g.Done || !g.Started && req.Op != "next" {
		if req.Op == "next" {
			req.Value = value{}
		}
		return m.endGenerator(t, req.Value, true, req.Op == "throw")
	}
	if !g.Started {
		g.Started = true
		return nil
	}
	if t.Delegating {
		cmd := m.alloc("object")
		m.set(cmd, "op", str(req.Op))
		m.set(cmd, "value", req.Value)
		t.push(cmd)
		t.Delegating = false
		return nil
	}
	if req.Op == "next" {
		t.push(req.Value)
		return nil
	}
	return m.transfer(t, completionRecord{Op: req.Op, Value: req.Value})
}
func (m *machine) endGenerator(t *task, v value, done, rejected bool) error {
	g := m.Heap[t.Generator].Generator
	g.Running = false
	g.Done = done
	req := g.Requests[0]
	g.Requests = g.Requests[1:]
	m.Tasks = m.Tasks[1:]
	if !rejected {
		result := m.alloc("object")
		m.set(result, "value", v)
		m.set(result, "done", boolean(done))
		v = result
	}
	m.settle(req.Promise, v, rejected)
	m.startGenerator(g)
	return nil
}
