package nilda

import (
	"regexp"
	"strconv"
	"testing"
)

// The bounds Serve holds a call's way back to (MaxWayBackArgsBytes, MaxUndoKindBytes, MaxUndoIDBytes,
// MaxUndoVersionBytes, v0.85.0) are Core's, read from its source: a way back Serve keeps and Core refuses is one the
// ledger lists with no Undo and the plugin's log never mentions, and one Serve takes off that Core would keep is a way
// back lost for nothing.
func TestTheWayBackBoundsAreCores(t *testing.T) {
	agent := coreSource(t, "internal", "agent", "abilityundo.go")
	ledger := coreSource(t, "internal", "aichanges", "aichanges.go")
	read := func(src, where, name string) int {
		t.Helper()
		m := regexp.MustCompile(`\b` + name + `\s*=\s*([0-9]+)(?:\s*<<\s*([0-9]+))?`).FindStringSubmatch(src)
		if m == nil {
			t.Fatalf("%s no longer declares %s as a number — repoint this guard", where, name)
		}
		n, _ := strconv.Atoi(m[1])
		if m[2] != "" {
			shift, _ := strconv.Atoi(m[2])
			n <<= shift
		}
		return n
	}
	if !regexp.MustCompile(`maxWayBackArgsBytes\s*=\s*aichanges\.MaxDetailBytes`).MatchString(agent) {
		t.Fatal("core's way back arguments are no longer bounded by aichanges.MaxDetailBytes — repoint this guard")
	}
	for _, c := range []struct {
		name string
		sdk  int
		core int
	}{
		{"MaxWayBackArgsBytes", MaxWayBackArgsBytes, read(ledger, "core's aichanges.go", "MaxDetailBytes")},
		{"MaxUndoKindBytes", MaxUndoKindBytes, read(agent, "core's agent/abilityundo.go", "maxUndoKindBytes")},
		{"MaxUndoIDBytes", MaxUndoIDBytes, read(agent, "core's agent/abilityundo.go", "maxUndoIDBytes")},
		{"MaxUndoVersionBytes", MaxUndoVersionBytes, read(agent, "core's agent/abilityundo.go", "maxUndoVersionBytes")},
	} {
		if c.sdk != c.core {
			t.Errorf("%s is %d in the SDK and %d in Core", c.name, c.sdk, c.core)
		}
	}
}
