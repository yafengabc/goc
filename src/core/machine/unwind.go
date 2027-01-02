package machine

import "fmt"

// Unwind metadata reserved for future DWARF CFI / CodeView / .eh_frame /
// .pdata generation. Emitters currently ignore it and produce no unwind
// sections, but attaching it to Function lets frame layout populate a
// target-independent description without changing IR/MIR/emitter signatures.

// UnwindRuleKind describes how a physical register is recovered during stack
// unwinding.
type UnwindRuleKind uint8

const (
	// UnwindRuleUndefined means no rule is available (caller-saved register
	// whose value is not preserved by the callee).
	UnwindRuleUndefined UnwindRuleKind = iota
	// UnwindRuleSameValue means the register is unchanged in this frame.
	UnwindRuleSameValue
	// UnwindRuleCFAOffset means the register value is saved at memory address
	// CFA + Offset (Offset is typically negative for a stack frame below CFA).
	UnwindRuleCFAOffset
)

func (k UnwindRuleKind) String() string {
	switch k {
	case UnwindRuleUndefined:
		return "undefined"
	case UnwindRuleSameValue:
		return "same"
	case UnwindRuleCFAOffset:
		return "cfa_offset"
	}
	return fmt.Sprintf("rule%d", k)
}

// UnwindRule is one register recovery rule relative to the Canonical Frame
// Address (CFA = CFARegister + CFAOffset).
type UnwindRule struct {
	Register int
	Kind     UnwindRuleKind
	Offset   int64 // CFA-relative saved offset for UnwindRuleCFAOffset
}

// UnwindInfo describes a function's frame unwind rules. Present=false means
// no unwind description is available (zero value).
type UnwindInfo struct {
	Present     bool
	Personality string
	// CFARegister is the physical register holding the CFA base (for example
	// sp on RV32) and CFAOffset its byte offset. CFA = CFARegister + CFAOffset.
	CFARegister int
	CFAOffset   int64
	// CodeAlign/DataAlign follow the common CFI code/data alignment factors in
	// bytes; 0 means unspecified.
	CodeAlign int
	DataAlign int
	Rules     []UnwindRule
}

// Validate checks the basic structural invariants of unwind metadata.
func (u *UnwindInfo) Validate() error {
	if u == nil || !u.Present {
		return nil
	}
	if u.CFARegister < 0 {
		return fmt.Errorf("unwind info has negative CFA register %d", u.CFARegister)
	}
	if u.CodeAlign < 0 || u.DataAlign < 0 {
		return fmt.Errorf("unwind info has negative code/data align %d/%d", u.CodeAlign, u.DataAlign)
	}
	seen := map[int]bool{}
	for i, r := range u.Rules {
		if r.Register < 0 {
			return fmt.Errorf("unwind rule %d has negative register %d", i, r.Register)
		}
		if r.Kind > UnwindRuleCFAOffset {
			return fmt.Errorf("unwind rule %d has invalid kind %d", i, r.Kind)
		}
		if seen[r.Register] {
			return fmt.Errorf("unwind info has duplicate rule for register %d", r.Register)
		}
		seen[r.Register] = true
	}
	return nil
}

// UnwindFDE is a reserved function-descriptor-entry shape for future unwind
// table emitters (PC range plus frame rules). The current emitters leave
// UnwindTable empty and emit no unwind sections.
type UnwindFDE struct {
	Function string
	PCStart  uint64
	PCLength uint64
	Info     UnwindInfo
}

// UnwindTable groups per-function unwind entries for an output artifact.
// Format is intentionally a free-form target/container hint ("none" currently).
type UnwindTable struct {
	Format string
	FDEs   []UnwindFDE
}
