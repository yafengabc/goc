package core

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// String renders a stable, LLVM-like textual form of the module for
// debugging, tests and future -emit-ir support.
func (m *Module) String() string {
	var sb strings.Builder
	if m.Name != "" {
		fmt.Fprintf(&sb, "module %q", m.Name)
	} else {
		sb.WriteString("module")
	}
	if m.Target != nil {
		fmt.Fprintf(&sb, " target %q", m.Target.Name)
	}
	sb.WriteString("\n")
	for _, g := range m.Globals {
		sb.WriteString("\n")
		sb.WriteString(formatGlobal(g))
		sb.WriteString("\n")
	}
	for _, f := range m.Functions {
		sb.WriteString("\n")
		sb.WriteString(formatFunction(f))
		sb.WriteString("\n")
	}
	return sb.String()
}

func formatGlobal(g *Global) string {
	var sb strings.Builder
	if g.External {
		fmt.Fprintf(&sb, "declare global @%s : %s", g.Name, g.Type)
		return sb.String()
	}
	fmt.Fprintf(&sb, "global @%s : %s", g.Name, g.Type)
	if g.Align > 0 {
		fmt.Fprintf(&sb, " align %d", g.Align)
	}
	if len(g.InitBytes) > 0 {
		parts := make([]string, len(g.InitBytes))
		for i, b := range g.InitBytes {
			parts[i] = fmt.Sprintf("%d", b)
		}
		fmt.Fprintf(&sb, " = bytes [%s]", strings.Join(parts, ", "))
	} else if len(g.InitElems) > 0 {
		leafTypes, err := ArrayLeafTypes(g.Type)
		parts := make([]string, len(g.InitElems))
		for i, v := range g.InitElems {
			if v == nil {
				if err == nil && i < len(leafTypes) && leafTypes[i].IsPtr() {
					parts[i] = "null"
				} else {
					parts[i] = "0"
				}
			} else {
				parts[i] = formatOperand(v)
			}
		}
		fmt.Fprintf(&sb, " = [%s]", strings.Join(parts, ", "))
	} else if g.Init != nil {
		fmt.Fprintf(&sb, " = %s", formatOperand(g.Init))
	} else {
		sb.WriteString(" = zeroinitializer")
	}
	return sb.String()
}

func formatFunction(f *Function) string {
	var sb strings.Builder
	if f.External {
		fmt.Fprintf(&sb, "declare func @%s(", f.Name)
		for i, pt := range f.Type.Params {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(pt.String())
		}
		if f.Type.Variadic {
			if len(f.Type.Params) > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString("...")
		}
		ret := VoidType
		if f.Type.Ret != nil {
			ret = f.Type.Ret
		}
		fmt.Fprintf(&sb, ") -> %s", ret)
		if f.ImportLibrary != "" {
			fmt.Fprintf(&sb, " import %q", f.ImportLibrary)
		}
		return sb.String()
	}
	fmt.Fprintf(&sb, "func @%s(", f.Name)
	for i, p := range f.Params {
		if i > 0 {
			sb.WriteString(", ")
		}
		fmt.Fprintf(&sb, "%s %s", p.Type, valueRef(p))
	}
	if f.Type != nil && f.Type.Variadic {
		if len(f.Params) > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString("...")
	}
	ret := VoidType
	if f.Type != nil && f.Type.Ret != nil {
		ret = f.Type.Ret
	}
	fmt.Fprintf(&sb, ") -> %s {\n", ret)
	for _, b := range f.Blocks {
		fmt.Fprintf(&sb, "%s:\n", b.Name)
		for _, in := range b.Instrs {
			line := formatInstr(in)
			if line != "" {
				sb.WriteString("  ")
				sb.WriteString(line)
				sb.WriteString("\n")
			}
		}
	}
	sb.WriteString("}")
	return sb.String()
}

func valueRef(v *Value) string {
	if v == nil {
		return "<null>"
	}
	if v.Name != "" {
		return "%" + v.Name
	}
	if v.Kind == VParam {
		return fmt.Sprintf("%%arg%d", v.ID)
	}
	return fmt.Sprintf("%%t%d", v.ID)
}

func formatOperand(v *Value) string {
	if v == nil {
		return "null"
	}
	switch v.Kind {
	case VConstInt:
		return strconv.FormatInt(v.Int, 10)
	case VConstFloat:
		if math.IsNaN(v.Float) {
			return "nan"
		}
		if math.IsInf(v.Float, 1) {
			return "+inf"
		}
		if math.IsInf(v.Float, -1) {
			return "-inf"
		}
		return strconv.FormatFloat(v.Float, 'g', -1, 64)
	case VConstNull:
		return "null"
	case VGlobal:
		if v.Global != nil {
			if v.Offset != 0 {
				return fmt.Sprintf("@%s+%d", v.Global.Name, v.Offset)
			}
			return "@" + v.Global.Name
		}
		return "@<nil>"
	case VFunc:
		if v.Func != nil {
			return "@" + v.Func.Name
		}
		return "@<nil>"
	default:
		return valueRef(v)
	}
}

func formatResult(in *Instr) string {
	if in.Result == nil {
		return ""
	}
	return valueRef(in.Result) + " = "
}

func formatArgs(vs []*Value) string {
	parts := make([]string, len(vs))
	for i, v := range vs {
		parts[i] = formatOperand(v)
	}
	return strings.Join(parts, ", ")
}

func formatInstr(in *Instr) string {
	if in == nil {
		return ""
	}
	pre := formatResult(in)
	switch in.Op {
	case OpAdd, OpSub, OpMul, OpUDiv, OpSDiv, OpURem, OpSRem,
		OpShl, OpLShr, OpAShr, OpAnd, OpOr, OpXor,
		OpFAdd, OpFSub, OpFMul, OpFDiv:
		return fmt.Sprintf("%s%s %s, %s", pre, in.Op, formatOperand(in.Args[0]), formatOperand(in.Args[1]))
	case OpICmp, OpFCmp:
		return fmt.Sprintf("%s%s %s %s, %s", pre, in.Op, in.Pred, formatOperand(in.Args[0]), formatOperand(in.Args[1]))
	case OpTrunc, OpZExt, OpSExt, OpPtrToInt, OpIntToPtr, OpBitCast,
		OpSIToFP, OpUIToFP, OpFPToSI, OpFPToUI, OpFPExt, OpFPTrunc:
		return fmt.Sprintf("%s%s %s to %s", pre, in.Op, formatOperand(in.Args[0]), in.Result.Type)
	case OpAlloca:
		s := fmt.Sprintf("%salloca %s", pre, in.AllocType)
		if in.Align > 0 {
			s += fmt.Sprintf(", align %d", in.Align)
		}
		return s
	case OpVaStart:
		return pre + "va_start"
	case OpInlineAsm:
		s := fmt.Sprintf("%sinline_asm %q", pre, in.Asm)
		if len(in.Args) > 0 {
			parts := make([]string, len(in.Args))
			for i := range in.Args {
				name := ""
				if i < len(in.AsmNames) {
					name = in.AsmNames[i]
				}
				parts[i] = fmt.Sprintf("%s=%s", name, formatOperand(in.Args[i]))
			}
			s += " (" + strings.Join(parts, ", ") + ")"
		}
		return s
	case OpLoad:
		s := fmt.Sprintf("%sload %s, %s", pre, in.Result.Type, formatOperand(in.Args[0]))
		if in.Volatile {
			s += " volatile"
		}
		if in.Align > 0 {
			s += fmt.Sprintf(", align %d", in.Align)
		}
		return s
	case OpStore:
		s := fmt.Sprintf("store %s %s, %s", in.Args[1].Type, formatOperand(in.Args[1]), formatOperand(in.Args[0]))
		if in.Volatile {
			s += " volatile"
		}
		if in.Align > 0 {
			s += fmt.Sprintf(", align %d", in.Align)
		}
		return s
	case OpGEP:
		return fmt.Sprintf("%sgep %s, %s", pre, formatOperand(in.Args[0]), formatArgs(in.Args[1:]))
	case OpPhi:
		parts := make([]string, len(in.Incoming))
		for i, inc := range in.Incoming {
			bname := "<nil>"
			if inc.Block != nil {
				bname = inc.Block.Name
			}
			parts[i] = fmt.Sprintf("[%s, %s]", formatOperand(inc.Value), bname)
		}
		return fmt.Sprintf("%sphi %s %s", pre, in.Result.Type, strings.Join(parts, ", "))
	case OpSelect:
		return fmt.Sprintf("%sselect %s, %s, %s", pre, formatOperand(in.Args[0]), formatOperand(in.Args[1]), formatOperand(in.Args[2]))
	case OpCall:
		callee := ""
		if in.Callee != nil {
			callee = "@" + in.Callee.Name
		} else {
			callee = formatOperand(in.Indirect)
		}
		ret := VoidType
		if in.Result != nil {
			ret = in.Result.Type
		}
		s := fmt.Sprintf("%scall %s %s(%s)", pre, ret, callee, formatArgs(in.Args))
		return s
	case OpBr:
		name := "<nil>"
		if in.Target != nil {
			name = in.Target.Name
		}
		return "br " + name
	case OpCondBr:
		t, f := "<nil>", "<nil>"
		if in.True != nil {
			t = in.True.Name
		}
		if in.False != nil {
			f = in.False.Name
		}
		return fmt.Sprintf("condbr %s, %s, %s", formatOperand(in.Args[0]), t, f)
	case OpSwitch:
		def := "<nil>"
		if in.Default != nil {
			def = in.Default.Name
		}
		s := fmt.Sprintf("switch %s, default %s", formatOperand(in.Args[0]), def)
		for _, c := range in.Cases {
			dest := "<nil>"
			if c.Dest != nil {
				dest = c.Dest.Name
			}
			s += fmt.Sprintf(", case %d: %s", c.Value, dest)
		}
		return s
	case OpRet:
		if len(in.Args) == 0 || in.Args[0] == nil {
			return "ret void"
		}
		return fmt.Sprintf("ret %s %s", in.Args[0].Type, formatOperand(in.Args[0]))
	case OpUnreachable:
		return "unreachable"
	}
	return fmt.Sprintf("<unknown op %d>", in.Op)
}

// Dump returns a compact function text (for tests/debug).
func (f *Function) Dump() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "func @%s(", f.Name)
	for i, p := range f.Params {
		if i > 0 {
			sb.WriteString(", ")
		}
		fmt.Fprintf(&sb, "%s %s", p.Type, valueRef(p))
	}
	ret := VoidType
	if f.Type != nil && f.Type.Ret != nil {
		ret = f.Type.Ret
	}
	fmt.Fprintf(&sb, ") -> %s {\n", ret)
	for _, b := range f.Blocks {
		fmt.Fprintf(&sb, "%s:\n", b.Name)
		for _, in := range b.Instrs {
			fmt.Fprintf(&sb, "  %s\n", formatInstr(in))
		}
	}
	sb.WriteString("}")
	return sb.String()
}
