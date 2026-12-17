package engine

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// InspectionOptions limits the whole report unless noted. Nonpositive limits
// select defaults; larger values are clamped to the indicated maximum.
type InspectionOptions struct {
	IncludeLocals    bool
	IncludeArguments bool
	MaxTasks         int // 16, maximum 128
	MaxFrames        int // 32, maximum 256
	MaxRequests      int // 16, maximum 128
	MaxLocals        int // per frame: 16, maximum 128
	MaxEntries       int // per container: 8, maximum 64
	MaxDepth         int // container levels: 3, maximum 8
	MaxValues        int // locals and descendants: 128, maximum 1024
	MaxStringBytes   int // per string, including labels and argument JSON: 256, maximum 4096
}

type Inspection struct {
	Status                         Status
	RunID                          string
	Revision                       uint64
	UnixMilli                      int64
	Instructions, Allocated, Calls int
	Limits                         Limits
	Location                       InspectionLocation
	TaskCount, RequestCount        int
	Tasks                          []InspectionTask
	Requests                       []InspectionRequest
	Truncated                      bool
}

// InspectionTask identifies the promise this task produces and the one
// blocking it. IDs are local to the snapshot; zero means none.
type InspectionTask struct {
	Promise, Wait int
	Stack         []InspectionFrame
}

type InspectionLocation struct{ Cell, Line, Column int }

type InspectionFrame struct {
	InspectionLocation
	Function  string
	Locals    []ValuePreview
	Truncated bool
}

type InspectionRequest struct {
	ID, Name  string
	Promise   int
	ArgsJSON  string // possibly incomplete JSON prefix
	Truncated bool
}

// ValuePreview represents one named binding, property or array slot. Text is
// the raw string or primitive spelling; objects never undergo JS coercion.
type ValuePreview struct {
	Name, Kind, Text string
	Promise          int
	Children         []ValuePreview
	Cycle, Truncated bool
}

type inspector struct {
	InspectionOptions
	m    *machine
	out  Inspection
	path map[int]bool
}

func inspectionLimit(n, fallback, ceiling int) int {
	if n <= 0 {
		return fallback
	}
	return min(n, ceiling)
}

// InspectWith previews a session without executing user code or getters.
func (s *Session) InspectWith(opts InspectionOptions) (Inspection, error) {
	if err := s.acquire(); err != nil {
		return Inspection{}, err
	}
	defer s.busy.Store(false)
	m := s.vm
	i := inspector{m: m, path: make(map[int]bool), InspectionOptions: opts}
	i.MaxTasks = inspectionLimit(opts.MaxTasks, 16, 128)
	i.MaxFrames = inspectionLimit(opts.MaxFrames, 32, 256)
	i.MaxRequests = inspectionLimit(opts.MaxRequests, 16, 128)
	i.MaxLocals = inspectionLimit(opts.MaxLocals, 16, 128)
	i.MaxEntries = inspectionLimit(opts.MaxEntries, 8, 64)
	i.MaxDepth = inspectionLimit(opts.MaxDepth, 3, 8)
	i.MaxValues = inspectionLimit(opts.MaxValues, 128, 1024)
	i.MaxStringBytes = inspectionLimit(opts.MaxStringBytes, 256, 4096)
	i.out = Inspection{Status: m.status(), Revision: m.Session.Revision, UnixMilli: m.Session.UnixMilli,
		Instructions: m.Instructions, Allocated: m.Allocated, Calls: m.Calls, Limits: m.limits,
		TaskCount: len(m.Tasks), RequestCount: len(m.Pending),
		Truncated: len(m.Tasks) > i.MaxTasks || len(m.Pending) > i.MaxRequests}
	i.out.RunID = i.clip(m.ID, &i.out.Truncated)
	for _, c := range m.Pending[:min(len(m.Pending), i.MaxRequests)] {
		r := InspectionRequest{Promise: c.Promise}
		r.Name = i.clip(c.Name, &r.Truncated)
		r.ID = i.clip(m.callID(c.ID), &r.Truncated)
		if opts.IncludeArguments {
			// Don't decode an unbounded JSON tree just to display a prefix.
			r.ArgsJSON = i.clip(string(c.Args[:min(len(c.Args), i.MaxStringBytes+1)]), &r.Truncated)
		}
		i.out.Requests = append(i.out.Requests, r)
	}
	i.tasks()
	return i.out, nil
}

func (i *inspector) clip(s string, truncated *bool) string {
	if len(s) > i.MaxStringBytes {
		*truncated, i.out.Truncated = true, true
		n := i.MaxStringBytes
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n]
	}
	return strings.Clone(strings.ToValidUTF8(s, "?"))
}

func (i *inspector) tasks() {
	m := i.m
	// Resolve all selected source offsets in a single pass, even for
	// recursive calls near the end of a long script.
	type position struct{ cell, offset, task, frame int }
	var positions []position
	for _, t := range m.Tasks[:min(len(m.Tasks), i.MaxTasks)] {
		task := InspectionTask{Promise: t.Promise, Wait: t.Wait}
		for j := len(t.Frames) - 1; j >= 0; j-- {
			if i.MaxFrames == 0 {
				i.out.Truncated = true
				break
			}
			i.MaxFrames--
			f := t.Frames[j]
			// Generator completion can leave a synthetic frame without a scope.
			if f.Local == 0 || f.PC <= len(library) || f.PC > len(library)+len(m.code) {
				continue
			}
			ins := m.instruction(f.PC - 1)
			frame := InspectionFrame{Function: "<main>"}
			if f.Function != 0 {
				frame.Function = cmp.Or(m.Heap[f.Function].Name, "<anonymous>")
			}
			frame.Function = i.clip(frame.Function, &frame.Truncated)
			if i.IncludeLocals {
				i.locals(f, &frame)
			}
			cell := m.cellIndex(f.PC - 1)
			if ins.start >= 0 && ins.start <= len(m.Session.Sources[cell]) && ins.end > ins.start {
				positions = append(positions, position{cell, ins.start, len(i.out.Tasks), len(task.Stack)})
			}
			task.Stack = append(task.Stack, frame)
		}
		i.out.Tasks = append(i.out.Tasks, task)
	}
	slices.SortFunc(positions, func(a, b position) int { return cmp.Or(cmp.Compare(a.cell, b.cell), cmp.Compare(a.offset, b.offset)) })
	var loc InspectionLocation
	cell := -1
	offset := 0
	for _, p := range positions {
		if cell != p.cell {
			cell = p.cell
			offset = 0
			loc = InspectionLocation{Line: 1, Column: 1, Cell: cell + 1}
		}
		for _, r := range m.Session.Sources[cell][offset:p.offset] {
			switch {
			case r == '\n':
				loc.Line++
				loc.Column = 1
			case r > 0xffff:
				loc.Column += 2
			default:
				loc.Column++
			}
		}
		offset = p.offset
		i.out.Tasks[p.task].Stack[p.frame].InspectionLocation = loc
	}
	for _, t := range i.out.Tasks {
		for _, f := range t.Stack {
			if f.Line != 0 {
				i.out.Location = f.InspectionLocation
				return
			}
		}
	}
}

func (i *inspector) locals(f frame, frame *InspectionFrame) {
	// Default parameters may live one scope outside the function body.
	// Stop before the closure's captured environment.
	stop := i.m.Heap[f.Local].Parent
	if f.Function != 0 {
		stop = i.m.Heap[f.Function].Parent
	}
	seen := make(map[string]bool)
	for id, scopes := f.Env, 0; id > 1 && id != stop; scopes++ {
		if scopes >= 64 {
			frame.Truncated, i.out.Truncated = true, true
			return
		}
		o := i.m.Heap[id]
		for j, k := range o.Keys {
			if k == "this" || k == "arguments" || k == "super" || seen[k] {
				continue
			}
			if len(frame.Locals) >= i.MaxLocals || i.MaxValues == 0 {
				frame.Truncated, i.out.Truncated = true, true
				return
			}
			seen[k] = true
			v := o.Props[k]
			if o.Class == slotClass {
				v = o.Items[j]
			}
			frame.Locals = append(frame.Locals, i.preview(k, v, 0))
		}
		id = o.Parent
	}
}

func (i *inspector) preview(name string, v value, depth int) ValuePreview {
	i.MaxValues--
	p := ValuePreview{Kind: cmp.Or(v.K, "undefined")}
	p.Name = i.clip(name, &p.Truncated)
	switch v.K {
	case "string", "bigint":
		p.Text = i.clip(v.S, &p.Truncated)
	case "number", "boolean":
		p.Text = i.clip(v.text(), &p.Truncated)
	case "promise":
		p.Promise = v.R
		o := i.m.Heap[v.R]
		switch {
		case !o.Settled:
			p.Text = "pending"
		case o.Rejected:
			p.Text = "rejected"
		default:
			p.Text = "fulfilled"
		}
		p.Text = i.clip(p.Text, &p.Truncated)
	case "object", "array":
		if i.path[v.R] {
			p.Cycle = true
			return p
		}
		i.path[v.R] = true
		defer delete(i.path, v.R)
		o := i.m.Heap[v.R]
		n := len(o.Keys)
		if v.K == "array" {
			n = o.arrayLen()
		}
		for j := 0; j < n; j++ {
			if depth >= i.MaxDepth || j >= i.MaxEntries || i.MaxValues == 0 {
				p.Truncated, i.out.Truncated = true, true
				break
			}
			var k string
			var x value
			if v.K == "array" {
				k = strconv.Itoa(j)
				x = o.arraySlot(j)
			} else {
				k = o.Keys[j]
				x = o.Props[k]
			}
			_, get := o.Getters[k]
			_, set := o.Setters[k]
			if get || set {
				x = value{K: "accessor"}
			}
			p.Children = append(p.Children, i.preview(k, x, depth+1))
		}
	}
	return p
}
