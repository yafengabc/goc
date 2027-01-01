package riscv

import (
	"fmt"
	"sort"
)

// HostCall implements an external function call intercepted by the in-repo
// RV32 interpreter. The arguments are the current a0..a7 register values and
// the return value is written to a0. This is primarily used by tests and the
// rv32run tool to model a small runtime (for example console output) without
// linking a real libc.
type HostCall func(state *EmuState, args [8]uint32) (uint32, error)

// EmuOptions configures RunAssemblyWithOptions. Zero values select defaults.
type EmuOptions struct {
	MaxSteps int // instruction budget; 0 => 50,000,000
	Host     map[string]HostCall
	// Globals injects data for externally declared globals. Each symbol gets
	// an address in the emulated data region; references from generated code
	// resolve through la to that address.
	Globals map[string][]byte
}

// EmuResult is the final state of a completed emulator run.
type EmuResult struct {
	Return uint32
	Steps  int
	mem    []byte
	prog   *emuProgram
}

// GlobalAddr returns the runtime address assigned to a named data symbol.
func (r *EmuResult) GlobalAddr(name string) (uint32, bool) {
	if r == nil || r.prog == nil {
		return 0, false
	}
	off, ok := r.prog.dataLabels[name]
	if !ok {
		return 0, false
	}
	return emuDataBase + uint32(off), true
}

// ReadMemory returns a copy of n bytes starting at addr.
func (r *EmuResult) ReadMemory(addr uint32, n int) ([]byte, error) {
	if r == nil {
		return nil, fmt.Errorf("nil emulator result")
	}
	return readEmuMemory(r.mem, addr, n)
}

// GlobalBytes returns a copy of n bytes from a named global's address.
func (r *EmuResult) GlobalBytes(name string, n int) ([]byte, error) {
	addr, ok := r.GlobalAddr(name)
	if !ok {
		return nil, fmt.Errorf("unknown global %q", name)
	}
	return r.ReadMemory(addr, n)
}

// EmuState exposes the emulated memory to host callbacks.
type EmuState struct {
	mem  []byte
	prog *emuProgram
}

// ReadMemory returns a copy of n bytes starting at addr.
func (s *EmuState) ReadMemory(addr uint32, n int) ([]byte, error) {
	if s == nil {
		return nil, fmt.Errorf("nil emulator state")
	}
	return readEmuMemory(s.mem, addr, n)
}

// WriteMemory overwrites emulated memory starting at addr.
func (s *EmuState) WriteMemory(addr uint32, data []byte) error {
	if s == nil {
		return fmt.Errorf("nil emulator state")
	}
	start := int64(addr)
	end := start + int64(len(data))
	if start < 0 || end < start || end > int64(len(s.mem)) {
		return fmt.Errorf("write out of bounds at 0x%x", addr)
	}
	copy(s.mem[start:end], data)
	return nil
}

// ReadCString reads a NUL-terminated byte string from emulated memory. At most
// max bytes (excluding the terminator) are accepted; max <= 0 selects 4096.
func (s *EmuState) ReadCString(addr uint32, max int) (string, error) {
	if s == nil {
		return "", fmt.Errorf("nil emulator state")
	}
	if max <= 0 {
		max = 4096
	}
	out := make([]byte, 0, 32)
	for i := 0; i < max; i++ {
		a := int64(addr) + int64(i)
		if a < 0 || a >= int64(len(s.mem)) {
			return "", fmt.Errorf("read C string out of bounds at 0x%x", uint32(a))
		}
		b := s.mem[a]
		if b == 0 {
			return string(out), nil
		}
		out = append(out, b)
	}
	return "", fmt.Errorf("unterminated C string at 0x%x (limit %d bytes)", addr, max)
}

func readEmuMemory(mem []byte, addr uint32, n int) ([]byte, error) {
	if n < 0 {
		return nil, fmt.Errorf("negative read size %d", n)
	}
	start := int64(addr)
	end := start + int64(n)
	if start < 0 || end < start || end > int64(len(mem)) {
		return nil, fmt.Errorf("read out of bounds at 0x%x size %d", addr, n)
	}
	out := make([]byte, n)
	copy(out, mem[start:end])
	return out, nil
}

func (p *emuProgram) installHostGlobals(globals map[string][]byte) error {
	if len(globals) == 0 {
		return nil
	}
	names := make([]string, 0, len(globals))
	for name := range globals {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if name == "" {
			return fmt.Errorf("empty host global name")
		}
		if _, ok := p.dataLabels[name]; ok {
			return fmt.Errorf("host global %q duplicates a data symbol", name)
		}
		if _, ok := p.codeLabels[name]; ok {
			return fmt.Errorf("host global %q conflicts with a code label", name)
		}
		for len(p.data)%8 != 0 {
			p.data = append(p.data, 0)
		}
		p.dataLabels[name] = int64(len(p.data))
		data := globals[name]
		p.data = append(p.data, data...)
		if len(data) == 0 {
			// Keep zero-length host globals from aliasing the next symbol.
			p.data = append(p.data, 0)
		}
	}
	return nil
}

func (m *emuMachine) finish(steps int) *EmuResult {
	return &EmuResult{Return: m.regs[10], Steps: steps, mem: m.mem, prog: m.prog}
}

// RunAssembly executes assembly text produced by EmitModule starting at entry
// with optional integer arguments placed in a0..a7, and returns a0 when the
// entry function returns to the sentinel return address 0.
func RunAssembly(text, entry string, args []uint32, maxSteps int) (uint32, error) {
	res, err := RunAssemblyWithOptions(text, entry, args, EmuOptions{MaxSteps: maxSteps})
	if err != nil {
		return 0, err
	}
	return res.Return, nil
}

// RunAssemblyWithOptions is RunAssembly with host call, host global and result
// inspection support.
func RunAssemblyWithOptions(text, entry string, args []uint32, opts EmuOptions) (*EmuResult, error) {
	p, err := parseEmuProgram(text)
	if err != nil {
		return nil, err
	}
	maxSteps := opts.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 50_000_000
	}
	if err := p.installHostGlobals(opts.Globals); err != nil {
		return nil, err
	}
	mem := make([]byte, emuMemSize)
	if int64(len(p.data)) > int64(emuMemSize-int(emuDataBase)) {
		return nil, fmt.Errorf("data section too large (%d bytes)", len(p.data))
	}
	copy(mem[emuDataBase:], p.data)
	for _, fx := range p.fixups {
		if fx.off < 0 || fx.off+4 > len(p.data) {
			return nil, fmt.Errorf("fixup out of range at %d", fx.off)
		}
		val := uint32(int64(0) + fx.addend)
		if fx.sym != "" {
			addr, ok := p.symAddr(fx.sym)
			if !ok {
				return nil, fmt.Errorf("unresolved symbol %q", fx.sym)
			}
			val = uint32(int64(addr) + fx.addend)
		}
		off := int(emuDataBase) + fx.off
		mem[off] = byte(val)
		mem[off+1] = byte(val >> 8)
		mem[off+2] = byte(val >> 16)
		mem[off+3] = byte(val >> 24)
	}
	state := &EmuState{mem: mem, prog: p}
	m := &emuMachine{mem: mem, prog: p, code: p.codeLabels, host: opts.Host, state: state}
	m.regs[2] = emuDefaultSp
	for i, a := range args {
		if i >= 8 {
			break
		}
		m.regs[10+i] = a
	}
	pc, ok := p.codeLabels[entry]
	if !ok {
		return nil, fmt.Errorf("unknown entry label %q", entry)
	}
	for step := 0; step < maxSteps; step++ {
		if pc < 0 || pc >= len(p.code) {
			return nil, fmt.Errorf("pc out of range: %d", pc)
		}
		in := p.code[pc]
		next := pc + 1
		fail := func(format string, a ...any) (*EmuResult, error) {
			return nil, fmt.Errorf("line %d (%s): %s", in.line, in.op, fmt.Sprintf(format, a...))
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
				h, ok := m.host[in.args[0]]
				if !ok {
					return fail("%v", err)
				}
				var hargs [8]uint32
				copy(hargs[:], m.regs[10:18])
				ret, herr := h(m.state, hargs)
				if herr != nil {
					return fail("host %s: %v", in.args[0], herr)
				}
				m.regs[10] = ret
				break
			}
			m.regs[1] = uint32(pc + 1)
			next = t
		case "ret":
			if err := need(0); err != nil {
				return fail("%v", err)
			}
			target := m.regs[1]
			if target == 0 {
				return m.finish(step + 1), nil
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
				return m.finish(step + 1), nil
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
	return nil, fmt.Errorf("execution exceeded %d steps at pc=%d line=%d (%s)", maxSteps, pc, in.line, in.op)
}
