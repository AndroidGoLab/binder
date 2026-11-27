package codegen

import (
	"strings"

	"github.com/AndroidGoLab/binder/parcel"
	"github.com/AndroidGoLab/binder/tools/pkg/parser"
)

// IsWireFeatureCondition reports whether a Java-wire condition names a
// target wire feature answered at runtime by parcel.Parcel.Feature:
// "aconfig:<package>.<flag>" or "dexfield:<class>.<field>".
//
// TODO: support compound conditions (negation, &&/|| of features, a feature
// with a null check or bitmask); only a single feature name is recognised today.
func IsWireFeatureCondition(condition string) bool {
	for _, prefix := range []string{parcel.FeatureAconfigPrefix, parcel.FeatureDexFieldPrefix} {
		if rest, ok := strings.CutPrefix(condition, prefix); ok && rest != "" {
			return true
		}
	}
	return false
}

// featureGate wraps feature-gated Java-wire fields in a runtime feature check.
//
// The generated check asks the parcel; an unknown feature returns an error
// naming it instead of guessing the wire layout.
type featureGate struct {
	f          *GoFile
	structName string
	open       bool
	feature    string
}

// enter closes any open gate, opens one when wf is feature-gated, and returns
// wf without its condition so the caller emits it unconditionally inside.
func (g *featureGate) enter(wf parser.JavaWireField) parser.JavaWireField {
	g.close()
	if !IsWireFeatureCondition(wf.Condition) {
		return wf
	}
	feature := wf.Condition
	g.f.AddImport("fmt", "")
	g.f.P("\tif _featureOn, _featureKnown := p.Feature(%q); !_featureKnown {", feature)
	g.f.P("\t\treturn fmt.Errorf(%q)", g.structName+"."+AIDLToGoName(wf.Name)+": wire feature "+feature+" state is unknown")
	g.f.P("\t} else if _featureOn {")
	g.open = true
	g.feature = feature
	wf.Condition = ""
	return wf
}

// readLiteral emits a read of a gated constant that errors on any other value.
//
// Example: Intent's creator-token marker must read 0; a token is unsupported.
func (g *featureGate) readLiteral(readMethod, literal string) {
	g.f.AddImport("fmt", "")
	g.f.P("\t{")
	g.f.P("\t\t_v, _vErr := p.%s()", readMethod)
	g.f.P("\t\t_err = _vErr")
	g.f.P("\t\tif _err != nil {")
	g.f.P("\t\t\treturn _err")
	g.f.P("\t\t}")
	g.f.P("\t\tif _v != %s {", literal)
	g.f.P("\t\t\treturn fmt.Errorf(%q, _v)", g.structName+": value %v gated on wire feature "+g.feature+" is unsupported, want "+literal)
	g.f.P("\t\t}")
	g.f.P("\t}")
}

// close ends an open gate and reports whether one was open.
func (g *featureGate) close() bool {
	if !g.open {
		return false
	}
	g.f.P("\t}")
	g.open = false
	return true
}
