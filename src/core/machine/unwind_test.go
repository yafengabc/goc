package machine

import (
	"strings"
	"testing"
)

func TestUnwindInfoValidate(t *testing.T) {
	if err := (*UnwindInfo)(nil).Validate(); err != nil {
		t.Fatalf("nil unwind info: %v", err)
	}
	if err := (&UnwindInfo{}).Validate(); err != nil {
		t.Fatalf("zero unwind info: %v", err)
	}
	good := &UnwindInfo{
		Present:     true,
		CFARegister: 2,
		CFAOffset:   16,
		CodeAlign:   4,
		DataAlign:   4,
		Rules: []UnwindRule{
			{Register: 1, Kind: UnwindRuleCFAOffset, Offset: -12},
			{Register: 8, Kind: UnwindRuleCFAOffset, Offset: -8},
		},
	}
	if err := good.Validate(); err != nil {
		t.Fatalf("good unwind info rejected: %v", err)
	}
	bad := []struct {
		name string
		in   UnwindInfo
		want string
	}{
		{"negative cfa reg", UnwindInfo{Present: true, CFARegister: -1}, "negative CFA register"},
		{"negative align", UnwindInfo{Present: true, CFARegister: 2, CodeAlign: -4}, "negative code/data align"},
		{"negative rule reg", UnwindInfo{Present: true, CFARegister: 2, Rules: []UnwindRule{{Register: -1}}}, "negative register"},
		{"bad rule kind", UnwindInfo{Present: true, CFARegister: 2, Rules: []UnwindRule{{Register: 1, Kind: UnwindRuleKind(9)}}}, "invalid kind"},
		{"duplicate rule", UnwindInfo{Present: true, CFARegister: 2, Rules: []UnwindRule{
			{Register: 1, Kind: UnwindRuleSameValue}, {Register: 1, Kind: UnwindRuleSameValue},
		}}, "duplicate rule"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.in.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() error = %v, want %q", err, tc.want)
			}
		})
	}

	// The module verifier rejects malformed unwind metadata.
	fn := &Function{Name: "f", Entry: 0, Blocks: []*Block{{
		Name: "entry", Instrs: []*Instr{{Op: OpRet, Dst: -1}},
	}}, Unwind: &UnwindInfo{Present: true, CFARegister: -1}}
	m := &Module{Target: "test", Functions: []*Function{fn}}
	if err := m.VerifyLevel(VerifyLight); err == nil || !strings.Contains(err.Error(), "unwind") {
		t.Fatalf("VerifyLight bad unwind error = %v", err)
	}
	fn.Unwind = good
	if err := m.VerifyLevel(VerifyLight); err != nil {
		t.Fatalf("VerifyLight good unwind: %v", err)
	}
}
