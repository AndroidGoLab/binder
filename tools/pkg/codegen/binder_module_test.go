package codegen

import "testing"

// TestDeclaresBinderModule checks module directives in the forms the go.mod
// grammar allows, and that comments and other modules are not mistaken for it.
func TestDeclaresBinderModule(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		data string
		want bool
	}{
		{"bare", "module github.com/AndroidGoLab/binder\n", true},
		{"quoted", "module \"github.com/AndroidGoLab/binder\"\n", true},
		{"block", "module (\n\tgithub.com/AndroidGoLab/binder\n)\n", true},
		{"commented then other", "// module github.com/AndroidGoLab/binder\nmodule example.com/other\n", false},
		{"other", "module example.com/other\n", false},
		{"no module", "go 1.25.0\n", false},
	} {
		got, err := declaresBinderModule([]byte(tc.data))
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
	if _, err := declaresBinderModule([]byte("module \"unterminated\n")); err == nil {
		t.Error("malformed go.mod accepted")
	}
}
