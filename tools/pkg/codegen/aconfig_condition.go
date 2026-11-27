package codegen

import (
	"strings"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
)

// aconfigConditionPrefix marks a Java-wire field written only when a build-time
// aconfig flag is enabled, e.g. "aconfig:android.security.prevent_intent_redirect".
const aconfigConditionPrefix = "aconfig:"

// aconfigConditionFlag returns the fully qualified flag of an aconfig condition.
func aconfigConditionFlag(condition string) (string, bool) {
	flag, ok := strings.CutPrefix(condition, aconfigConditionPrefix)
	return flag, ok && flag != ""
}

// aconfigGate wraps flag-gated Java-wire fields in a runtime flag check.
//
// The generated check reads the parcel's flag snapshot; an unknown flag
// returns an error naming it instead of guessing the wire layout.
type aconfigGate struct {
	f          *GoFile
	structName string
	open       bool
	flag       string
}

// enter closes any open gate, opens one when wf is flag-gated, and returns wf
// without the aconfig condition so the caller emits it unconditionally inside.
func (g *aconfigGate) enter(wf parser.JavaWireField) parser.JavaWireField {
	g.close()
	flag, ok := aconfigConditionFlag(wf.Condition)
	if !ok {
		return wf
	}
	g.f.AddImport("fmt", "")
	g.f.P("\tif _aconfigOn, _aconfigKnown := p.AconfigFlag(%q); !_aconfigKnown {", flag)
	g.f.P("\t\treturn fmt.Errorf(%q)", g.structName+"."+AIDLToGoName(wf.Name)+": aconfig flag "+flag+" state is unknown")
	g.f.P("\t} else if _aconfigOn {")
	g.open = true
	g.flag = flag
	wf.Condition = ""
	return wf
}

// readLiteral emits a read of a gated constant that errors on any other value.
//
// Example: Intent's creator-token marker must read 0; a token is unsupported.
func (g *aconfigGate) readLiteral(readMethod, literal string) {
	g.f.AddImport("fmt", "")
	g.f.P("\t{")
	g.f.P("\t\t_v, _vErr := p.%s()", readMethod)
	g.f.P("\t\t_err = _vErr")
	g.f.P("\t\tif _err != nil {")
	g.f.P("\t\t\treturn _err")
	g.f.P("\t\t}")
	g.f.P("\t\tif _v != %s {", literal)
	g.f.P("\t\t\treturn fmt.Errorf(%q, _v)", g.structName+": value %v gated on aconfig flag "+g.flag+" is unsupported, want "+literal)
	g.f.P("\t\t}")
	g.f.P("\t}")
}

// close ends an open gate and reports whether one was open.
func (g *aconfigGate) close() bool {
	if !g.open {
		return false
	}
	g.f.P("\t}")
	g.open = false
	return true
}
