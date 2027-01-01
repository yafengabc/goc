package riscv

import (
	"fmt"
	"strconv"
	"strings"
)

// This file implements a small, self-contained RV32IM interpreter for the
// restricted GNU-style assembly emitted by EmitModule. It exists so tests and
// the in-repo rv32run tool can verify generated code deterministically without
// depending on an external QEMU installation. It is not a general RISC-V
// emulator: only the directives, pseudos and instructions produced by the
// emitter (plus a few neighboring RV32IM forms) are accepted.

const (
	emuDataBase  = uint32(0x20000)
	emuStackTop  = uint32(0x40000)
	emuCodeBase  = uint32(0x100000)
	emuMemSize   = 0x50000
	emuDefaultSp = 0x40000
)

type emuInsn struct {
	op   string
	args []string
	line int
}

type emuFixup struct {
	off    int
	sym    string
	addend int64
}

type emuProgram struct {
	code       []emuInsn
	codeLabels map[string]int
	dataLabels map[string]int64
	data       []byte
	fixups     []emuFixup
}

var emuRegNames = map[string]int{
	"zero": 0, "ra": 1, "sp": 2, "gp": 3, "tp": 4,
	"t0": 5, "t1": 6, "t2": 7, "s0": 8, "fp": 8, "s1": 9,
	"a0": 10, "a1": 11, "a2": 12, "a3": 13, "a4": 14, "a5": 15,
	"a6": 16, "a7": 17, "s2": 18, "s3": 19, "s4": 20, "s5": 21,
	"s6": 22, "s7": 23, "s8": 24, "s9": 25, "s10": 26, "s11": 27,
	"t3": 28, "t4": 29, "t5": 30, "t6": 31,
}

func parseEmuReg(s string) (int, error) {
	s = strings.TrimSpace(s)
	if r, ok := emuRegNames[s]; ok {
		return r, nil
	}
	if strings.HasPrefix(s, "x") {
		if n, err := strconv.Atoi(s[1:]); err == nil && n >= 0 && n < 32 {
			return n, nil
		}
	}
	return 0, fmt.Errorf("unknown register %q", s)
}

func splitAsmOperands(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, strings.TrimSpace(p))
	}
	return out
}

func splitSymAddend(s string) (string, int64) {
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
	return strings.TrimSpace(s), 0
}

func parseEmuProgram(text string) (*emuProgram, error) {
	p := &emuProgram{codeLabels: map[string]int{}, dataLabels: map[string]int64{}}
	inData := false
	lines := strings.Split(text, "\n")
	for ln, raw := range lines {
		line := raw
		if i := strings.IndexAny(line, "#;"); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasSuffix(line, ":") && !strings.ContainsAny(line, " \t") {
			name := strings.TrimSuffix(line, ":")
			if inData {
				p.dataLabels[name] = int64(len(p.data))
			} else {
				p.codeLabels[name] = len(p.code)
			}
			continue
		}
		if strings.HasPrefix(line, ".") {
			fields := strings.Fields(line)
			dir := fields[0]
			rest := strings.TrimSpace(strings.TrimPrefix(line, dir))
			switch dir {
			case ".data":
				inData = true
			case ".text":
				inData = false
			case ".globl", ".global", ".type", ".size", ".option", ".section", ".balign", ".align", ".p2align":
				// ignored for interpretation
			case ".zero", ".space", ".skip":
				n, err := strconv.Atoi(strings.TrimSpace(rest))
				if err != nil || n < 0 {
					return nil, fmt.Errorf("line %d: bad %s %q", ln+1, dir, rest)
				}
				if inData {
					p.data = append(p.data, make([]byte, n)...)
				}
			case ".byte":
				for _, tok := range strings.Split(rest, ",") {
					v, err := strconv.ParseInt(strings.TrimSpace(tok), 0, 64)
					if err != nil {
						return nil, fmt.Errorf("line %d: bad .byte %q", ln+1, tok)
					}
					p.data = append(p.data, byte(v))
				}
			case ".word":
				for _, tok := range strings.Split(rest, ",") {
					tok = strings.TrimSpace(tok)
					off := len(p.data)
					p.data = append(p.data, 0, 0, 0, 0)
					if v, err := strconv.ParseInt(tok, 0, 64); err == nil {
						p.fixups = append(p.fixups, emuFixup{off: off, sym: "", addend: v})
					} else {
						sym, add := splitSymAddend(tok)
						if sym == "" {
							return nil, fmt.Errorf("line %d: bad .word %q", ln+1, tok)
						}
						p.fixups = append(p.fixups, emuFixup{off: off, sym: sym, addend: add})
					}
				}
			default:
				return nil, fmt.Errorf("line %d: unsupported directive %s", ln+1, dir)
			}
			continue
		}
		if inData {
			return nil, fmt.Errorf("line %d: instruction in data section: %q", ln+1, line)
		}
		// Instruction: mnemonic and operand list.
		sp := strings.IndexAny(line, " \t")
		var op, rest string
		if sp < 0 {
			op = line
		} else {
			op, rest = line[:sp], line[sp+1:]
		}
		p.code = append(p.code, emuInsn{op: op, args: splitAsmOperands(rest), line: ln + 1})
	}
	return p, nil
}

func (p *emuProgram) symAddr(name string) (uint32, bool) {
	if off, ok := p.dataLabels[name]; ok {
		return emuDataBase + uint32(off), true
	}
	if idx, ok := p.codeLabels[name]; ok {
		return emuCodeBase + uint32(idx), true
	}
	return 0, false
}

type emuMachine struct {
	regs [32]uint32
	mem  []byte
	prog *emuProgram
	code map[string]int
}

func (m *emuMachine) reg(s string) (int, error) {
	r, err := parseEmuReg(s)
	if err != nil {
		return 0, err
	}
	return r, nil
}

func (m *emuMachine) memAddr(s string) (uint32, error) {
	s = strings.TrimSpace(s)
	open := strings.IndexByte(s, '(')
	if open < 0 || !strings.HasSuffix(s, ")") {
		return 0, fmt.Errorf("bad memory operand %q", s)
	}
	offStr := strings.TrimSpace(s[:open])
	regStr := strings.TrimSpace(s[open+1 : len(s)-1])
	off := int64(0)
	if offStr != "" {
		v, err := strconv.ParseInt(offStr, 0, 64)
		if err != nil {
			return 0, fmt.Errorf("bad memory offset %q", offStr)
		}
		off = v
	}
	r, err := m.reg(regStr)
	if err != nil {
		return 0, err
	}
	return uint32(int64(m.regs[r]) + off), nil
}

func (m *emuMachine) load(addr uint32, size int, signed bool) (uint32, error) {
	if int64(addr)+int64(size) > int64(len(m.mem)) || int64(addr) < 0 {
		return 0, fmt.Errorf("load out of bounds at 0x%x", addr)
	}
	var v uint32
	for i := size - 1; i >= 0; i-- {
		v = v<<8 | uint32(m.mem[int(addr)+i])
	}
	if signed {
		switch size {
		case 1:
			v = uint32(int32(int8(v)))
		case 2:
			v = uint32(int32(int16(v)))
		}
	}
	return v, nil
}

func (m *emuMachine) store(addr uint32, size int, v uint32) error {
	if int64(addr)+int64(size) > int64(len(m.mem)) || int64(addr) < 0 {
		return fmt.Errorf("store out of bounds at 0x%x", addr)
	}
	for i := 0; i < size; i++ {
		m.mem[int(addr)+i] = byte(v >> (8 * i))
	}
	return nil
}

func (m *emuMachine) imm(s string) (int64, error) {
	return strconv.ParseInt(strings.TrimSpace(s), 0, 64)
}

func (m *emuMachine) branchTarget(s string) (int, error) {
	if idx, ok := m.code[s]; ok {
		return idx, nil
	}
	return 0, fmt.Errorf("unknown label %q", s)
}

// RunAssembly executes assembly text produced by EmitModule starting at entry
// with optional integer arguments placed in a0..a7, and returns a0 when the
// entry function returns to the sentinel return address 0.
func RunAssembly(text, entry string, args []uint32, maxSteps int) (uint32, error) {
	p, err := parseEmuProgram(text)
	if err != nil {
		return 0, err
	}
	if maxSteps <= 0 {
		maxSteps = 50_000_000
	}
	mem := make([]byte, emuMemSize)
	if int64(len(p.data)) > int64(emuMemSize-int(emuDataBase)) {
		return 0, fmt.Errorf("data section too large (%d bytes)", len(p.data))
	}
	copy(mem[emuDataBase:], p.data)
	for _, fx := range p.fixups {
		if fx.off < 0 || fx.off+4 > len(p.data) {
			return 0, fmt.Errorf("fixup out of range at %d", fx.off)
		}
		val := uint32(int64(0) + fx.addend)
		if fx.sym != "" {
			addr, ok := p.symAddr(fx.sym)
			if !ok {
				return 0, fmt.Errorf("unresolved symbol %q", fx.sym)
			}
			val = uint32(int64(addr) + fx.addend)
		}
		off := int(emuDataBase) + fx.off
		mem[off] = byte(val)
		mem[off+1] = byte(val >> 8)
		mem[off+2] = byte(val >> 16)
		mem[off+3] = byte(val >> 24)
	}
	m := &emuMachine{mem: mem, prog: p, code: p.codeLabels}
	m.regs[2] = emuDefaultSp
	for i, a := range args {
		if i >= 8 {
			break
		}
		m.regs[10+i] = a
	}
	pc, ok := p.codeLabels[entry]
	if !ok {
		return 0, fmt.Errorf("unknown entry label %q", entry)
	}
	for step := 0; step < maxSteps; step++ {
		if pc < 0 || pc >= len(p.code) {
			return 0, fmt.Errorf("pc out of range: %d", pc)
		}
		in := p.code[pc]
		next := pc + 1
		fail := func(format string, a ...any) (uint32, error) {
			return 0, fmt.Errorf("line %d (%s): %s", in.line, in.op, fmt.Sprintf(format, a...))
		}
		need := func(n int) error {
			if len(in.args) != n {
				return fmt.Errorf("%s expects %d operands, got %d", in.op, n, len(in.args))
			}
			return nil
		}
		switch in.op {
		case "li":
			if err := need(2); err != nil {
				return fail("%v", err)
			}
			rd, err := m.reg(in.args[0])
			if err != nil {
				return fail("%v", err)
			}
			v, err := m.imm(in.args[1])
			if err != nil {
				return fail("%v", err)
			}
			m.regs[rd] = uint32(v)
		case "la":
			if err := need(2); err != nil {
				return fail("%v", err)
			}
			rd, err := m.reg(in.args[0])
			if err != nil {
				return fail("%v", err)
			}
			sym, add := splitSymAddend(in.args[1])
			addr, ok := p.symAddr(sym)
			if !ok {
				return fail("unknown symbol %q", sym)
			}
			m.regs[rd] = uint32(int64(addr) + add)
		case "mv":
			if err := need(2); err != nil {
				return fail("%v", err)
			}
			rd, err := m.reg(in.args[0])
			if err != nil {
				return fail("%v", err)
			}
			rs, err := m.reg(in.args[1])
			if err != nil {
				return fail("%v", err)
			}
			m.regs[rd] = m.regs[rs]
		case "j":
			if err := need(1); err != nil {
				return fail("%v", err)
			}
			t, err := m.branchTarget(in.args[0])
			if err != nil {
				return fail("%v", err)
			}
			next = t
		case "call":
			if err := need(1); err != nil {
				return fail("%v", err)
			}
			t, err := m.branchTarget(in.args[0])
			if err != nil {
				return fail("%v", err)
			}
			m.regs[1] = uint32(pc + 1)
			next = t
		case "ret":
			if err := need(0); err != nil {
				return fail("%v", err)
			}
			target := m.regs[1]
			if target == 0 {
				return m.regs[10], nil
			}
			if target >= emuCodeBase {
				t := int(target - emuCodeBase)
				if t < 0 || t >= len(p.code) {
					return fail("bad return address 0x%x", target)
				}
				next = t
			} else {
				t := int(target)
				if t < 0 || t >= len(p.code) {
					return fail("bad return address 0x%x", target)
				}
				next = t
			}
		case "jalr":
			if err := need(3); err != nil {
				return fail("%v", err)
			}
			rd, err := m.reg(in.args[0])
			if err != nil {
				return fail("%v", err)
			}
			rs, err := m.reg(in.args[1])
			if err != nil {
				return fail("%v", err)
			}
			im, err := m.imm(in.args[2])
			if err != nil {
				return fail("%v", err)
			}
			target := uint32(int64(m.regs[rs]) + im)
			link := uint32(pc + 1)
			if rd != 0 {
				m.regs[rd] = link
			}
			if target == 0 {
				return m.regs[10], nil
			}
			if target >= emuCodeBase {
				t := int(target - emuCodeBase)
				if t < 0 || t >= len(p.code) {
					return fail("bad jalr target 0x%x", target)
				}
				next = t
			} else {
				t := int(target)
				if t < 0 || t >= len(p.code) {
					return fail("bad jalr target 0x%x", target)
				}
				next = t
			}
		case "lui":
			if err := need(2); err != nil {
				return fail("%v", err)
			}
			rd, err := m.reg(in.args[0])
			if err != nil {
				return fail("%v", err)
			}
			im, err := m.imm(in.args[1])
			if err != nil {
				return fail("%v", err)
			}
			m.regs[rd] = uint32(uint64(im) << 12)
		case "addi", "andi", "ori", "xori", "slti", "sltiu", "slli", "srli", "srai":
			if err := need(3); err != nil {
				return fail("%v", err)
			}
			rd, err := m.reg(in.args[0])
			if err != nil {
				return fail("%v", err)
			}
			rs, err := m.reg(in.args[1])
			if err != nil {
				return fail("%v", err)
			}
			im, err := m.imm(in.args[2])
			if err != nil {
				return fail("%v", err)
			}
			a := m.regs[rs]
			sh := uint32(im) & 31
			switch in.op {
			case "addi":
				m.regs[rd] = uint32(int32(a) + int32(im))
			case "andi":
				m.regs[rd] = a & uint32(im)
			case "ori":
				m.regs[rd] = a | uint32(im)
			case "xori":
				m.regs[rd] = a ^ uint32(im)
			case "slti":
				if int32(a) < int32(im) {
					m.regs[rd] = 1
				} else {
					m.regs[rd] = 0
				}
			case "sltiu":
				if a < uint32(uint64(im)&0xffffffffffffffff) {
					m.regs[rd] = 1
				} else {
					m.regs[rd] = 0
				}
			case "slli":
				m.regs[rd] = a << sh
			case "srli":
				m.regs[rd] = a >> sh
			case "srai":
				m.regs[rd] = uint32(int32(a) >> sh)
			}
		case "add", "sub", "mul", "mulhu", "div", "divu", "rem", "remu", "and", "or", "xor",
			"sll", "srl", "sra", "slt", "sltu":
			if err := need(3); err != nil {
				return fail("%v", err)
			}
			rd, err := m.reg(in.args[0])
			if err != nil {
				return fail("%v", err)
			}
			rs1, err := m.reg(in.args[1])
			if err != nil {
				return fail("%v", err)
			}
			rs2, err := m.reg(in.args[2])
			if err != nil {
				return fail("%v", err)
			}
			a, b := m.regs[rs1], m.regs[rs2]
			sh := b & 31
			switch in.op {
			case "add":
				m.regs[rd] = a + b
			case "sub":
				m.regs[rd] = a - b
			case "mul":
				m.regs[rd] = uint32(int32(a) * int32(b))
			case "mulhu":
				m.regs[rd] = uint32((uint64(a) * uint64(b)) >> 32)
			case "div":
				sa, sb := int32(a), int32(b)
				switch {
				case sb == 0:
					m.regs[rd] = ^uint32(0)
				case sa == -1<<31 && sb == -1:
					m.regs[rd] = uint32(sa)
				default:
					m.regs[rd] = uint32(sa / sb)
				}
			case "divu":
				if b == 0 {
					m.regs[rd] = ^uint32(0)
				} else {
					m.regs[rd] = a / b
				}
			case "rem":
				sa, sb := int32(a), int32(b)
				switch {
				case sb == 0:
					m.regs[rd] = a
				case sa == -1<<31 && sb == -1:
					m.regs[rd] = 0
				default:
					m.regs[rd] = uint32(sa % sb)
				}
			case "remu":
				if b == 0 {
					m.regs[rd] = a
				} else {
					m.regs[rd] = a % b
				}
			case "and":
				m.regs[rd] = a & b
			case "or":
				m.regs[rd] = a | b
			case "xor":
				m.regs[rd] = a ^ b
			case "sll":
				m.regs[rd] = a << sh
			case "srl":
				m.regs[rd] = a >> sh
			case "sra":
				m.regs[rd] = uint32(int32(a) >> sh)
			case "slt":
				if int32(a) < int32(b) {
					m.regs[rd] = 1
				} else {
					m.regs[rd] = 0
				}
			case "sltu":
				if a < b {
					m.regs[rd] = 1
				} else {
					m.regs[rd] = 0
				}
			}
		case "lw", "lh", "lhu", "lb", "lbu":
			if err := need(2); err != nil {
				return fail("%v", err)
			}
			rd, err := m.reg(in.args[0])
			if err != nil {
				return fail("%v", err)
			}
			addr, err := m.memAddr(in.args[1])
			if err != nil {
				return fail("%v", err)
			}
			size, signed := 4, false
			switch in.op {
			case "lh":
				size, signed = 2, true
			case "lhu":
				size = 2
			case "lb":
				size, signed = 1, true
			case "lbu":
				size = 1
			}
			v, err := m.load(addr, size, signed)
			if err != nil {
				return fail("%v", err)
			}
			m.regs[rd] = v
		case "sw", "sh", "sb":
			if err := need(2); err != nil {
				return fail("%v", err)
			}
			rs, err := m.reg(in.args[0])
			if err != nil {
				return fail("%v", err)
			}
			addr, err := m.memAddr(in.args[1])
			if err != nil {
				return fail("%v", err)
			}
			size := 4
			if in.op == "sh" {
				size = 2
			} else if in.op == "sb" {
				size = 1
			}
			if err := m.store(addr, size, m.regs[rs]); err != nil {
				return fail("%v", err)
			}
		case "beq", "bne", "blt", "bge", "bltu", "bgeu":
			if err := need(3); err != nil {
				return fail("%v", err)
			}
			rs1, err := m.reg(in.args[0])
			if err != nil {
				return fail("%v", err)
			}
			rs2, err := m.reg(in.args[1])
			if err != nil {
				return fail("%v", err)
			}
			a, b := m.regs[rs1], m.regs[rs2]
			take := false
			switch in.op {
			case "beq":
				take = a == b
			case "bne":
				take = a != b
			case "blt":
				take = int32(a) < int32(b)
			case "bge":
				take = int32(a) >= int32(b)
			case "bltu":
				take = a < b
			case "bgeu":
				take = a >= b
			}
			if take {
				t, err := m.branchTarget(in.args[2])
				if err != nil {
					return fail("%v", err)
				}
				next = t
			}
		case "jal":
			if len(in.args) == 1 {
				t, err := m.branchTarget(in.args[0])
				if err != nil {
					return fail("%v", err)
				}
				m.regs[1] = uint32(pc + 1)
				next = t
			} else if len(in.args) == 2 {
				rd, err := m.reg(in.args[0])
				if err != nil {
					return fail("%v", err)
				}
				t, err := m.branchTarget(in.args[1])
				if err != nil {
					return fail("%v", err)
				}
				if rd != 0 {
					m.regs[rd] = uint32(pc + 1)
				}
				next = t
			} else {
				return fail("bad jal operand count")
			}
		case "nop":
			// nothing
		default:
			return fail("unsupported instruction %q", in.op)
		}
		pc = next
	}
	in := p.code[pc]
	return 0, fmt.Errorf("execution exceeded %d steps at pc=%d line=%d (%s)", maxSteps, pc, in.line, in.op)
}
