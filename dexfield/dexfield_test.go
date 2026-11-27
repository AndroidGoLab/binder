package dexfield

import (
	"errors"
	"testing"
)

func TestHasCachesAndReportsUnknown(t *testing.T) {
	calls := map[string]int{}
	lookup = func(class, field string) (bool, error) {
		calls[class+"."+field]++
		switch field {
		case "mExtendedFlags":
			return true, nil
		case "gone":
			return false, nil
		default:
			return false, errors.New("unreadable")
		}
	}
	for range 2 {
		if p, k := Has("android.content.Intent", "mExtendedFlags"); !p || !k {
			t.Fatalf("present: %v %v", p, k)
		}
		if p, k := Has("android.content.Intent", "gone"); p || !k {
			t.Fatalf("absent: %v %v", p, k)
		}
		if _, k := Has("android.content.Intent", "broken"); k {
			t.Fatal("unreadable framework reported as known")
		}
	}
	if n := calls["Landroid/content/Intent;.mExtendedFlags"]; n != 1 {
		t.Fatalf("lookups = %d, want 1 (descriptor conversion and per-process cache)", n)
	}
}
