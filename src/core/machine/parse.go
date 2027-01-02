package machine

import (
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
)

// ParseModule parses the limited textual MachineIR printed by Module.String().
// It is intentionally a readback format for tooling/debugging, not a general
// assembly language: only the forms emitted by the printer are accepted, and
// malformed input returns an error rather than being silently dropped. It is
// used by cmd/mirtool and round-trip tests; full-fidelity source parsing is not
// a prerequisite for any compiler phase.
func ParseModule(text string) (*Module, error) {
	return parseModule(text, nil)
}

// ParseModuleWithTargetInfo parses a module using an explicit target
// descriptor (including its private opcode names). The target name in the
// module header must match ti.Name.
func ParseModuleWithTargetInfo(text string, ti *TargetInfo) (*Module, error) {
	if ti == nil {
		return nil, fmt.Errorf("nil target info")
	}
	return parseModule(text, ti)
}

func parseModule(text string, ti *TargetInfo) (*Module, error) {
	lines := strings.Split(text, "\n")
	var m *Module
	var fn *Function
	var blk *Block
	wordBits := 32
	for ln, raw := range lines {
		lineNo := ln + 1
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "; vreg ") {
			if fn == nil {
				return nil, fmt.Errorf("line %d: vreg declaration outside function", lineNo)
			}
			if err := parseVRegDecl(fn, line); err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNo, err)
			}
			continue
		}
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "//") {
			continue
		}
		if m == nil {
			mod, err := parseModuleHeader(line)
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNo, err)
			}
			if ti != nil {
				if mod.Target != ti.Name {
					return nil, fmt.Errorf("line %d: module target %q does not match target table %q", lineNo, mod.Target, ti.Name)
				}
				mod.Info = ti
			}
			m = mod
			if m.Info != nil && m.Info.WordBits() > 0 {
				wordBits = m.Info.WordBits()
			}
			continue
		}
		if fn == nil {
			if strings.HasPrefix(line, "global @") {
				g, err := parseGlobal(line)
				if err != nil {
					return nil, fmt.Errorf("line %d: %w", lineNo, err)
				}
				m.Globals = append(m.Globals, g)
				continue
			}
			if !strings.HasPrefix(line, "func @") {
				return nil, fmt.Errorf("line %d: expected func declaration, got %q", lineNo, line)
			}
			f, err := parseFunctionHeader(line)
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNo, err)
			}
			if err := addFunction(m, f); err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNo, err)
			}
			fn = f
			blk = nil
			if f.External {
				fn = nil
			}
			continue
		}
		if line == "}" {
			fn = nil
			blk = nil
			continue
		}
		if strings.HasPrefix(line, "b") && strings.HasSuffix(line, ":") {
			parts := strings.SplitN(strings.TrimSuffix(line, ":"), " ", 2)
			idx, err := strconv.Atoi(strings.TrimPrefix(parts[0], "b"))
			if err != nil {
				return nil, fmt.Errorf("line %d: bad block label %q", lineNo, parts[0])
			}
			name := ""
			if len(parts) == 2 {
				name = strings.TrimSpace(parts[1])
			}
			if idx != len(fn.Blocks) {
				return nil, fmt.Errorf("line %d: block label b%d out of order (want b%d)", lineNo, idx, len(fn.Blocks))
			}
			blk = fn.NewBlock(name)
			continue
		}
		if blk == nil {
			return nil, fmt.Errorf("line %d: instruction outside block: %q", lineNo, line)
		}
		in, err := parseInstr(fn, line, wordBits, m.OpTable())
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNo, err)
		}
		blk.Instrs = append(blk.Instrs, in)
	}
	if m == nil {
		return nil, fmt.Errorf("empty machine module")
	}
	if fn != nil {
		return nil, fmt.Errorf("func @%s: missing closing brace", fn.Name)
	}
	return m, nil
}

func parseModuleHeader(line string) (*Module, error) {
	if !strings.HasPrefix(line, "machine ") {
		return nil, fmt.Errorf("expected machine header, got %q", line)
	}
	rest := strings.TrimPrefix(line, "machine ")
	namePart, targetPart, ok := strings.Cut(rest, " target=")
	if !ok {
		return nil, fmt.Errorf("missing target in header %q", line)
	}
	name, err := strconv.Unquote(strings.TrimSpace(namePart))
	if err != nil {
		return nil, fmt.Errorf("bad module name %q", namePart)
	}
	target, err := strconv.Unquote(strings.TrimSpace(targetPart))
	if err != nil {
		return nil, fmt.Errorf("bad target %q", targetPart)
	}
	m := NewModule(name, target)
	ptr, word := 32, 32
	if target == "x64" {
		ptr, word = 64, 64
	}
	m.Info = NewTargetInfo(target, ptr, word)
	return m, nil
}

func parseRegClass(s string) (RegClass, error) {
	switch s {
	case "gpr32":
		return GPR32, nil
	case "gpr64":
		return GPR64, nil
	case "fpr32":
		return FPR32, nil
	case "fpr64":
		return FPR64, nil
	}
	return 0, fmt.Errorf("unknown register class %q", s)
}

func parseFunctionHeader(line string) (*Function, error) {
	rest := strings.TrimPrefix(line, "func @")
	open := strings.IndexByte(rest, '(')
	if open < 0 {
		return nil, fmt.Errorf("function header missing '(': %q", line)
	}
	f := &Function{Name: rest[:open], Entry: 0}
	closeRel := strings.IndexByte(rest[open:], ')')
	if closeRel < 0 {
		return nil, fmt.Errorf("function header missing ')': %q", line)
	}
	closeIdx := open + closeRel
	params := strings.TrimSpace(rest[open+1 : closeIdx])
	if params != "" {
		for _, p := range strings.Split(params, ",") {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			sp := strings.SplitN(p, ":", 2)
			if len(sp) != 2 || !strings.HasPrefix(sp[0], "v") {
				return nil, fmt.Errorf("bad parameter %q", p)
			}
			id, err := strconv.Atoi(strings.TrimPrefix(sp[0], "v"))
			if err != nil || id < 0 {
				return nil, fmt.Errorf("bad parameter vreg %q", sp[0])
			}
			meta := strings.Fields(sp[1])
			if len(meta) == 0 {
				return nil, fmt.Errorf("bad parameter metadata %q", p)
			}
			clsBits := strings.SplitN(meta[0], "/", 2)
			if len(clsBits) != 2 {
				return nil, fmt.Errorf("bad parameter type %q", meta[0])
			}
			cls, err := parseRegClass(clsBits[0])
			if err != nil {
				return nil, err
			}
			bits, err := strconv.Atoi(clsBits[1])
			if err != nil {
				return nil, fmt.Errorf("bad parameter bits %q", clsBits[1])
			}
			ptr := len(meta) > 1 && meta[1] == "ptr"
			v := ensureParseVReg(f, id, cls, bits, true, ptr, "")
			f.Params = append(f.Params, v.ID)
			f.ParamBits = append(f.ParamBits, bits)
			f.ParamPtr = append(f.ParamPtr, ptr)
		}
	}
	tail := strings.TrimSpace(rest[closeIdx+1:])
	if strings.HasSuffix(tail, "{") {
		tail = strings.TrimSpace(strings.TrimSuffix(tail, "{"))
	}
	for {
		if strings.HasSuffix(tail, "external") {
			f.External = true
			tail = strings.TrimSpace(strings.TrimSuffix(tail, "external"))
			continue
		}
		if strings.HasSuffix(tail, "variadic") {
			f.Variadic = true
			tail = strings.TrimSpace(strings.TrimSuffix(tail, "variadic"))
			continue
		}
		if idx := strings.LastIndex(tail, " import "); idx >= 0 {
			lib, err := strconv.Unquote(strings.TrimSpace(tail[idx+len(" import "):]))
			if err != nil {
				return nil, fmt.Errorf("bad import library %q", tail[idx+1:])
			}
			f.ImportLibrary = lib
			tail = strings.TrimSpace(tail[:idx])
			continue
		}
		break
	}
	if strings.HasPrefix(tail, "->") {
		tail = strings.TrimSpace(strings.TrimPrefix(tail, "->"))
		flds := strings.Fields(tail)
		if len(flds) == 0 {
			return nil, fmt.Errorf("missing return width")
		}
		bits, err := strconv.Atoi(flds[0])
		if err != nil {
			return nil, fmt.Errorf("bad return width %q", flds[0])
		}
		f.RetBits = bits
		for _, fld := range flds[1:] {
			if fld == "ptr" {
				f.RetPtr = true
			} else if strings.HasPrefix(fld, "words=") {
				w, err := strconv.Atoi(strings.TrimPrefix(fld, "words="))
				if err != nil || w < 0 {
					return nil, fmt.Errorf("bad return words %q", fld)
				}
				f.RetWords = w
			}
		}
	}
	return f, nil
}

func parseVRegDecl(fn *Function, line string) error {
	rest := strings.TrimSpace(strings.TrimPrefix(line, "; vreg "))
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return fmt.Errorf("empty vreg declaration")
	}
	name, typ, ok := strings.Cut(fields[0], ":")
	if !ok || !strings.HasPrefix(name, "v") {
		return fmt.Errorf("bad vreg declaration %q", fields[0])
	}
	id, err := strconv.Atoi(strings.TrimPrefix(name, "v"))
	if err != nil || id < 0 {
		return fmt.Errorf("bad vreg id %q", name)
	}
	clsBits := strings.SplitN(typ, "/", 2)
	if len(clsBits) != 2 {
		return fmt.Errorf("bad vreg type %q", typ)
	}
	cls, err := parseRegClass(clsBits[0])
	if err != nil {
		return err
	}
	bits, err := strconv.Atoi(clsBits[1])
	if err != nil || bits < 0 {
		return fmt.Errorf("bad vreg bits %q", clsBits[1])
	}
	ptr := len(fields) > 1 && fields[1] == "ptr"
	for len(fn.VRegs) <= id {
		i := len(fn.VRegs)
		fn.VRegs = append(fn.VRegs, &VReg{ID: i})
	}
	v := fn.VRegs[id]
	v.Class, v.Bits, v.Ptr = cls, bits, ptr
	if v.Signed == false && bits > 0 {
		// Signedness is not part of the printed metadata; default to signed
		// integers, matching the parser's default for operands.
		v.Signed = true
	}
	return nil
}

func parseGlobal(line string) (*Global, error) {
	fields := strings.Fields(line)
	if len(fields) < 3 || fields[0] != "global" {
		return nil, fmt.Errorf("bad global declaration %q", line)
	}
	name := strings.TrimPrefix(fields[1], "@")
	if name == "" || !strings.HasPrefix(fields[1], "@") {
		return nil, fmt.Errorf("bad global name %q", fields[1])
	}
	g := &Global{Name: name}
	for _, fld := range fields[2:] {
		switch {
		case fld == "internal":
			g.Internal = true
		case fld == "external":
			g.External = true
		case strings.HasPrefix(fld, "size="):
			n, err := strconv.ParseInt(strings.TrimPrefix(fld, "size="), 0, 64)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("bad global size %q", fld)
			}
			g.Size = n
		case strings.HasPrefix(fld, "align="):
			n, err := strconv.ParseInt(strings.TrimPrefix(fld, "align="), 0, 64)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("bad global align %q", fld)
			}
			g.Align = n
		case strings.HasPrefix(fld, "init="):
			data, err := hex.DecodeString(strings.TrimPrefix(fld, "init="))
			if err != nil {
				return nil, fmt.Errorf("bad global init hex: %w", err)
			}
			g.Init = data
		case strings.HasPrefix(fld, "reloc="):
			offPart, symPart, ok := strings.Cut(strings.TrimPrefix(fld, "reloc="), ":")
			if !ok {
				return nil, fmt.Errorf("bad reloc %q", fld)
			}
			off, err := strconv.ParseInt(offPart, 0, 64)
			if err != nil || off < 0 {
				return nil, fmt.Errorf("bad reloc offset %q", offPart)
			}
			sym, addend := splitSymbolAddend(symPart)
			if sym == "" {
				return nil, fmt.Errorf("bad reloc symbol %q", symPart)
			}
			g.Relocs = append(g.Relocs, Reloc{Offset: off, Symbol: sym, Addend: addend})
		default:
			return nil, fmt.Errorf("unknown global field %q", fld)
		}
	}
	return g, nil
}

func splitSymbolAddend(s string) (string, int64) {
	for i := len(s) - 1; i > 0; i-- {
		if s[i] == '+' || s[i] == '-' {
			if n, err := strconv.ParseInt(s[i:], 0, 64); err == nil {
				return strings.TrimSpace(s[:i]), n
			}
			break
		}
		if s[i] < '0' || s[i] > '9' {
			break
		}
	}
	return s, 0
}

func addFunction(m *Module, f *Function) error {
	for _, old := range m.Functions {
		if old != nil && old.Name == f.Name {
			return fmt.Errorf("duplicate function @%s", f.Name)
		}
	}
	m.Functions = append(m.Functions, f)
	return nil
}

func ensureParseVReg(f *Function, id int, cls RegClass, bits int, signed, ptr bool, name string) *VReg {
	for len(f.VRegs) <= id {
		i := len(f.VRegs)
		f.VRegs = append(f.VRegs, &VReg{ID: i})
	}
	v := f.VRegs[id]
	if v.Class == 0 && v.Bits == 0 {
		v.Class, v.Bits, v.Signed, v.Ptr, v.Name = cls, bits, signed, ptr, name
	}
	return v
}

func parseInstr(fn *Function, line string, wordBits int, ops *OpTable) (*Instr, error) {
	in := &Instr{Op: OpNop, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1}
	rest := line
	if strings.HasPrefix(rest, "v") {
		if eq := strings.Index(rest, " = "); eq > 0 {
			dstPart := rest[:eq]
			cls := GPR32
			if wordBits == 64 {
				cls = GPR64
			}
			parseDstID := func(tok string) (int, error) {
				tok = strings.TrimSpace(tok)
				if !strings.HasPrefix(tok, "v") {
					return 0, fmt.Errorf("bad destination %q", tok)
				}
				id, err := strconv.Atoi(strings.TrimPrefix(tok, "v"))
				if err != nil || id < 0 {
					return 0, fmt.Errorf("bad destination %q", tok)
				}
				ensureParseVReg(fn, id, cls, wordBits, true, false, "")
				return id, nil
			}
			if comma := strings.IndexByte(dstPart, ','); comma >= 0 {
				id, err := parseDstID(dstPart[:comma])
				if err != nil {
					return nil, err
				}
				id2, err := parseDstID(dstPart[comma+1:])
				if err != nil {
					return nil, err
				}
				in.Dst, in.DstHi, in.HasDstHi = id, id2, true
			} else {
				id, err := parseDstID(dstPart)
				if err != nil {
					return nil, err
				}
				in.Dst = id
			}
			rest = strings.TrimSpace(rest[eq+3:])
		}
	}
	opTok, argStr := rest, ""
	if sp := strings.IndexAny(rest, " \t"); sp >= 0 {
		opTok = rest[:sp]
		argStr = strings.TrimSpace(rest[sp:])
	}

	if opTok == "phi" {
		in.Op = OpPhi
		if argStr == "" {
			return in, nil
		}
		for _, part := range strings.Split(argStr, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			bi, val, ok := strings.Cut(part, ":")
			if !ok {
				return nil, fmt.Errorf("bad phi incoming %q", part)
			}
			b, err := parseBlockRef(bi)
			if err != nil {
				return nil, err
			}
			op, err := parseOperand(fn, wordBits, val)
			if err != nil {
				return nil, err
			}
			in.Phi = append(in.Phi, PhiIncoming{Block: b, Value: op})
		}
		return in, nil
	}
	if opTok == "cmp" || strings.HasPrefix(opTok, "cmp.") {
		in.Op = OpCmp
		if strings.HasPrefix(opTok, "cmp.") {
			c, err := parseCond(strings.TrimPrefix(opTok, "cmp."))
			if err != nil {
				return nil, err
			}
			in.Cond = c
		}
		ops, err := parseOperands(fn, wordBits, argStr)
		if err != nil {
			return nil, err
		}
		in.Args = ops
		return in, nil
	}
	var op Op
	if strings.HasPrefix(opTok, "load.") {
		spec := strings.TrimPrefix(opTok, "load.")
		if len(spec) < 2 || (spec[0] != 's' && spec[0] != 'u') {
			return nil, fmt.Errorf("bad load opcode %q", opTok)
		}
		w, err := strconv.Atoi(spec[1:])
		if err != nil || w != 8 && w != 16 && w != 32 && w != 64 {
			return nil, fmt.Errorf("bad load width in %q", opTok)
		}
		in.Op, in.Width, in.Signed = OpLoad, w, spec[0] == 's'
	} else if strings.HasPrefix(opTok, "store.") {
		w, err := strconv.Atoi(strings.TrimPrefix(opTok, "store."))
		if err != nil || w != 8 && w != 16 && w != 32 && w != 64 {
			return nil, fmt.Errorf("bad store width in %q", opTok)
		}
		in.Op, in.Width = OpStore, w
	} else {
		var ok bool
		op, ok = ops.LookupName(opTok)
		if !ok {
			return nil, fmt.Errorf("unknown opcode %q for target table %q", opTok, ops.Name())
		}
		in.Op = op
	}
	if strings.HasSuffix(argStr, "[unsigned]") {
		in.Unsigned = true
		argStr = strings.TrimSpace(strings.TrimSuffix(argStr, "[unsigned]"))
	}
	switch in.Op {
	case OpBr:
		t, err := parseBlockRef(argStr)
		if err != nil {
			return nil, err
		}
		in.Target = t
	case OpCondBr:
		parts := strings.Split(argStr, ",")
		if len(parts) != 3 {
			return nil, fmt.Errorf("condbr needs cond, true, false: %q", argStr)
		}
		ops, err := parseOperands(fn, wordBits, parts[0])
		if err != nil {
			return nil, err
		}
		if len(ops) != 1 {
			return nil, fmt.Errorf("condbr needs one condition operand")
		}
		in.Args = ops
		if in.True, err = parseBlockRef(parts[1]); err != nil {
			return nil, err
		}
		if in.False, err = parseBlockRef(parts[2]); err != nil {
			return nil, err
		}
	case OpSwitch:
		fields := strings.Fields(argStr)
		if len(fields) == 0 {
			return nil, fmt.Errorf("switch missing value")
		}
		ops, err := parseOperands(fn, wordBits, fields[0])
		if err != nil {
			return nil, err
		}
		if len(ops) != 1 {
			return nil, fmt.Errorf("switch needs one value operand")
		}
		in.Args = ops
		for i := 1; i < len(fields); i++ {
			fld := fields[i]
			switch {
			case strings.HasPrefix(fld, "default="):
				if in.Default, err = parseBlockRef(strings.TrimPrefix(fld, "default=")); err != nil {
					return nil, err
				}
			case fld == "case":
				if i+1 >= len(fields) {
					return nil, fmt.Errorf("switch case missing value")
				}
				i++
				val, dst, ok := strings.Cut(fields[i], ":")
				if !ok {
					return nil, fmt.Errorf("bad switch case %q", fields[i])
				}
				v, err := strconv.ParseInt(val, 0, 64)
				if err != nil {
					return nil, fmt.Errorf("bad switch case value %q", val)
				}
				d, err := parseBlockRef(dst)
				if err != nil {
					return nil, err
				}
				in.Cases = append(in.Cases, SwitchCase{Value: v, Dest: d})
			default:
				return nil, fmt.Errorf("unexpected switch token %q", fld)
			}
		}
	case OpCall:
		if argStr == "" {
			return nil, fmt.Errorf("call missing callee")
		}
		if strings.HasPrefix(argStr, "*") {
			in.Indirect = true
			argStr = strings.TrimSpace(strings.TrimPrefix(argStr, "*"))
			ops, err := parseCallArgs(fn, wordBits, argStr)
			if err != nil {
				return nil, err
			}
			in.Args = ops
		} else {
			name := argStr
			if lp := strings.IndexByte(argStr, '('); lp >= 0 {
				name = strings.TrimSpace(argStr[:lp])
				ops, err := parseCallArgs(fn, wordBits, argStr[lp:])
				if err != nil {
					return nil, err
				}
				in.Args = ops
			}
			in.Callee = name
			if in.Callee == "" {
				return nil, fmt.Errorf("empty callee name")
			}
		}
	case OpAlloca:
		for _, fld := range strings.Fields(argStr) {
			k, v, ok := strings.Cut(fld, "=")
			if !ok {
				return nil, fmt.Errorf("bad alloca field %q", fld)
			}
			n, err := strconv.ParseInt(v, 0, 64)
			if err != nil {
				return nil, fmt.Errorf("bad alloca %s=%q", k, v)
			}
			switch k {
			case "size":
				in.Size = n
			case "align":
				in.Align = n
			default:
				return nil, fmt.Errorf("unknown alloca field %q", k)
			}
		}
	case OpVaStart:
		for _, fld := range strings.Fields(argStr) {
			k, v, ok := strings.Cut(fld, "=")
			if !ok || k != "words" {
				return nil, fmt.Errorf("bad va_start field %q", fld)
			}
			n, err := strconv.ParseInt(v, 0, 64)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("bad va_start words %q", v)
			}
			in.Size = n
		}
	case OpRet:
		if argStr != "" {
			ops, err := parseOperands(fn, wordBits, argStr)
			if err != nil {
				return nil, err
			}
			in.Args = ops
		}
	case OpNop, OpUnreachable:
		if argStr != "" {
			return nil, fmt.Errorf("%s takes no operands", in.Op)
		}
	default:
		if argStr != "" {
			ops, err := parseOperands(fn, wordBits, argStr)
			if err != nil {
				return nil, err
			}
			in.Args = ops
		}
	}
	return in, nil
}

func parseCallArgs(fn *Function, wordBits int, s string) ([]Operand, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "(") || !strings.HasSuffix(s, ")") {
		return nil, fmt.Errorf("bad call argument list %q", s)
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return nil, nil
	}
	return parseOperands(fn, wordBits, inner)
}

func parseOperands(fn *Function, wordBits int, s string) ([]Operand, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	parts := strings.Split(s, ",")
	out := make([]Operand, 0, len(parts))
	for _, p := range parts {
		op, err := parseOperand(fn, wordBits, p)
		if err != nil {
			return nil, err
		}
		out = append(out, op)
	}
	return out, nil
}

func parseOperand(fn *Function, wordBits int, s string) (Operand, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Operand{}, fmt.Errorf("empty operand")
	}
	if strings.HasPrefix(s, "v") && len(s) > 1 && s[1] >= '0' && s[1] <= '9' {
		i := 1
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		id, err := strconv.Atoi(s[1:i])
		if err != nil || id < 0 {
			return Operand{}, fmt.Errorf("bad vreg operand %q", s)
		}
		cls := GPR32
		if wordBits == 64 {
			cls = GPR64
		}
		ensureParseVReg(fn, id, cls, wordBits, true, false, "")
		if i == len(s) {
			return Reg(id), nil
		}
		off, err := strconv.ParseInt(s[i:], 0, 64)
		if err != nil {
			return Operand{}, fmt.Errorf("bad register offset in %q", s)
		}
		return RegOff(id, off), nil
	}
	if v, err := strconv.ParseInt(s, 0, 64); err == nil {
		return Imm(v), nil
	}
	name, off := s, int64(0)
	for i := len(s) - 1; i > 0; i-- {
		if s[i] == '+' || s[i] == '-' {
			if n, err := strconv.ParseInt(s[i:], 0, 64); err == nil {
				name, off = strings.TrimSpace(s[:i]), n
			}
			break
		}
		if s[i] < '0' || s[i] > '9' {
			break
		}
	}
	if name == "" {
		return Operand{}, fmt.Errorf("bad symbol operand %q", s)
	}
	return Sym(name, off), nil
}

func parseBlockRef(s string) (int, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "b") {
		return 0, fmt.Errorf("bad block reference %q", s)
	}
	n, err := strconv.Atoi(strings.TrimPrefix(s, "b"))
	if err != nil || n < 0 {
		return 0, fmt.Errorf("bad block reference %q", s)
	}
	return n, nil
}

func parseCond(s string) (Cond, error) {
	for c := CondEq; c <= CondGeu; c++ {
		if c.String() == s {
			return c, nil
		}
	}
	return 0, fmt.Errorf("unknown condition %q", s)
}
