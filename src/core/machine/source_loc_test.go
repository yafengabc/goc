package machine

import (
	"strings"
	"testing"
)

func TestSourceLocString(t *testing.T) {
	if (SourceLoc{}).IsValid() {
		t.Fatal("zero SourceLoc should be invalid")
	}
	if got := (SourceLoc{File: "a.c", Line: 7, Col: 3}).String(); got != "a.c:7:3" {
		t.Fatalf("SourceLoc.String = %q", got)
	}
	if got := (SourceLoc{Line: 7}).String(); got != "7" {
		t.Fatalf("SourceLoc.String line = %q", got)
	}
}

func TestVerifyErrorIncludesIndexAndSourceLoc(t *testing.T) {
	f := &Function{Name: "f", Entry: 0, Blocks: []*Block{{
		Name: "e",
		Instrs: []*Instr{{
			Op: OpBr, Target: 99, Loc: SourceLoc{File: "a.c", Line: 7},
		}},
	}}}
	m := &Module{Target: "x86_64", Functions: []*Function{f}}
	err := m.Verify()
	if err == nil {
		t.Fatal("expected verify error")
	}
	msg := err.Error()
	for _, want := range []string{"func @f", "b0:0", "(a.c:7)"} {
		if !strings.Contains(msg, want) {
			t.Errorf("verify error %q missing %q", msg, want)
		}
	}
}
