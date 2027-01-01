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
	regs  [32]uint32
	mem   []byte
	prog  *emuProgram
	code  map[string]int
	host  map[string]HostCall
	state *EmuState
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
