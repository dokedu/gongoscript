package gongoscript

import "github.com/dokedu/gongoscript/internal/engine"

type (
	InspectionOptions  = engine.InspectionOptions
	Inspection         = engine.Inspection
	InspectionTask     = engine.InspectionTask
	InspectionFrame    = engine.InspectionFrame
	InspectionRequest  = engine.InspectionRequest
	InspectionLocation = engine.InspectionLocation
	ValuePreview       = engine.ValuePreview
)

// InspectWith restores a trusted suspended workflow into a private image and
// previews its state without advancing it. The zero options omit locals and
// arguments. Bounds apply to previews, not snapshot decoding or compilation.
func (r *Runtime) InspectWith(snapshot []byte, opts InspectionOptions) (Inspection, error) {
	return engine.InspectWith(snapshot, r.limits, r.hosts, r.options, r.bootstrap, opts)
}
