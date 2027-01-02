package rir8

import (
	"encoding/binary"
	"fmt"
	"strings"
)

const (
	defaultMemSize      = 8 << 20
	defaultMaxSteps     = 50_000_000
	defaultMaxCallDepth = 1024
	dataBase            = uint64(0x10000)
	funcAddrBase        = uint64(0x40000000)
	funcAddrStride      = uint64(16)
)

// HostFunc implements an external bytecode function.
type HostFunc func(vm *VM, args []uint64) (uint64, error)

// Options configures a VM instance.
type Options struct {
	MaxSteps      uint64
	MaxCallDepth  int
	MemSize       int
	Host          map[string]HostFunc
	ExternGlobals map[string][]byte
}

// Result is the outcome of executing a bytecode entry function.
type Result struct {
	Value uint64
	Steps uint64
}

type vmFrame struct {
	fi      int
	code    []decodedInstr
	slots   [SlotCount]uint64
	base    uint64
	prevSP  uint64
	pc      int
	callDst int
}

// VM executes a decoded RIR8/V2 bytecode image.
type VM struct {
	img            *Image
	opts           Options
	mem            []byte
	dataEnd        uint64
	sp             uint64
	globals        map[string]uint64
	funcAddrs      map[string]uint64
	resolvedConsts [][]uint64
	decoded        [][]decodedInstr
	steps          uint64
}

// NewVM loads an image into memory and resolves globals/constants.
func NewVM(img *Image, opts Options) (*VM, error) {
	if err := VerifyImage(img); err != nil {
		return nil, err
	}
	if opts.MaxSteps == 0 {
		opts.MaxSteps = defaultMaxSteps
	}
	if opts.MaxCallDepth == 0 {
		opts.MaxCallDepth = defaultMaxCallDepth
	}
	if opts.MemSize == 0 {
		opts.MemSize = defaultMemSize
	}
	vm := &VM{
		img:            img,
		opts:           opts,
		globals:        map[string]uint64{},
		funcAddrs:      map[string]uint64{},
		resolvedConsts: make([][]uint64, len(img.Functions)),
		decoded:        make([][]decodedInstr, len(img.Functions)),
	}
	for i, fn := range img.Functions {
		vm.funcAddrs[fn.Name] = funcAddrBase + uint64(i)*funcAddrStride
	}
	addr := dataBase
	for _, g := range img.Globals {
		align := uint64(g.Align)
		addr = (addr + align - 1) / align * align
		if addr >= funcAddrBase {
			return nil, fmt.Errorf("global @%s at 0x%x overlaps function address space", g.Name, addr)
		}
		vm.globals[g.Name] = addr
		alloc := g.Size
		if alloc <= 0 {
			alloc = 1
		}
		if uint64(alloc) > funcAddrBase-addr {
			return nil, fmt.Errorf("global @%s is too large", g.Name)
		}
		addr += uint64(alloc)
	}
	vm.dataEnd = addr
	memSize := opts.MemSize
	if memSize < int(addr)+1<<20 {
		memSize = int(addr) + 1<<20
	}
	vm.mem = make([]byte, memSize)
	uintSize := 8
	usedExtern := map[string]bool{}
	for _, g := range img.Globals {
		base := vm.globals[g.Name]
		if g.External {
			if ext, ok := opts.ExternGlobals[g.Name]; ok {
				if int64(len(ext)) != g.Size {
					return nil, fmt.Errorf("extern global @%s: %d bytes supplied, want %d", g.Name, len(ext), g.Size)
				}
				copy(vm.mem[base:base+uint64(g.Size)], ext)
				usedExtern[g.Name] = true
			}
			continue
		}
		copy(vm.mem[base:base+uint64(g.Size)], g.Data)
		for _, rel := range g.Relocs {
			var val uint64
			if a, ok := vm.globals[rel.Symbol]; ok {
				val = a + uint64(rel.Addend)
			} else if a, ok := vm.funcAddrs[rel.Symbol]; ok {
				val = a + uint64(rel.Addend)
			} else {
				return nil, fmt.Errorf("global @%s: unresolved symbol %q", g.Name, rel.Symbol)
			}
			off := base + uint64(rel.Offset)
			if off+uint64(uintSize) > uint64(len(vm.mem)) {
				return nil, fmt.Errorf("global @%s: reloc out of memory bounds", g.Name)
			}
			binary.LittleEndian.PutUint64(vm.mem[off:], val)
		}
	}
	for name := range opts.ExternGlobals {
		if usedExtern[name] {
			continue
		}
		g := vm.imgGlobal(name)
		if g == nil {
			return nil, fmt.Errorf("ExternGlobals names unknown global @%s", name)
		}
		if !g.External {
			return nil, fmt.Errorf("ExternGlobals entry @%s is not an external declaration", name)
		}
	}
	for fi, fn := range img.Functions {
		if fn.External {
			continue
		}
		code, _, err := decodeCode(fn.Code)
		if err != nil {
			return nil, fmt.Errorf("func @%s: %w", fn.Name, err)
		}
		vm.decoded[fi] = code
		rc := make([]uint64, len(fn.Consts))
		for ci, c := range fn.Consts {
			switch c.Kind {
			case ConstInt:
				rc[ci] = c.Int
			case ConstAddr:
				if a, ok := vm.globals[c.Symbol]; ok {
					rc[ci] = a + uint64(c.Addend)
				} else if a, ok := vm.funcAddrs[c.Symbol]; ok {
					rc[ci] = a + uint64(c.Addend)
				} else {
					return nil, fmt.Errorf("func @%s const %d: unresolved symbol %q", fn.Name, ci, c.Symbol)
				}
			}
		}
		vm.resolvedConsts[fi] = rc
	}
	vm.sp = uint64(len(vm.mem)) &^ 15
	return vm, nil
}

func (vm *VM) imgGlobal(name string) *Global {
	for _, g := range vm.img.Globals {
		if g.Name == name {
			return g
		}
	}
	return nil
}

// Run executes the named entry function (empty uses the image entry). args
// initialize the function's parameter slots.
func (vm *VM) Run(entry string, args ...uint64) (Result, error) {
	fi := vm.img.Entry
	if entry != "" {
		fi = -1
		for i, fn := range vm.img.Functions {
			if fn.Name == entry && !fn.External {
				fi = i
				break
			}
		}
	}
	if fi < 0 || fi >= len(vm.img.Functions) {
		return Result{}, fmt.Errorf("entry function %q not found", entry)
	}
	fn := vm.img.Functions[fi]
	if len(args) > fn.ParamCount {
		return Result{}, fmt.Errorf("entry @%s takes %d arguments, got %d", fn.Name, fn.ParamCount, len(args))
	}
	if len(vm.img.Functions) == 0 {
		return Result{}, fmt.Errorf("image has no functions")
	}
	vm.steps = 0
	var frames []*vmFrame
	top, err := vm.newFrame(fi, args)
	if err != nil {
		return Result{}, err
	}
	frames = append(frames, top)
	for len(frames) > 0 {
		fr := frames[len(frames)-1]
		if fr.pc < 0 || fr.pc >= len(fr.code) {
			return Result{}, fmt.Errorf("func @%s: fell off end of code", vm.img.Functions[fr.fi].Name)
		}
		vm.steps++
		if vm.steps > vm.opts.MaxSteps {
			return Result{}, fmt.Errorf("step limit %d exceeded", vm.opts.MaxSteps)
		}
		in := fr.code[fr.pc]
		fr.pc++
		info := rir8Ops[in.op]
		where := fmt.Sprintf("func @%s+%d %s", vm.img.Functions[fr.fi].Name, in.off, info.Name)
		switch in.op {
		case OpNop:
		case OpMov:
			fr.slots[in.args[0]] = fr.slots[in.args[1]]
		case OpLdc:
			fr.slots[in.args[0]] = vm.resolvedConsts[fr.fi][in.args[1]]
		case OpLda:
			fr.slots[in.args[0]] = fr.base + uint64(in.args[1])
		case OpLda16:
			off := uint64(in.args[1]) | uint64(in.args[2])<<8
			fr.slots[in.args[0]] = fr.base + off
		case OpAdd:
			fr.slots[in.args[0]] = fr.slots[in.args[1]] + fr.slots[in.args[2]]
		case OpSub:
			fr.slots[in.args[0]] = fr.slots[in.args[1]] - fr.slots[in.args[2]]
		case OpMul:
			fr.slots[in.args[0]] = fr.slots[in.args[1]] * fr.slots[in.args[2]]
		case OpUDiv, OpURem:
			b := fr.slots[in.args[2]]
			if b == 0 {
				return Result{}, fmt.Errorf("%s: division by zero", where)
			}
			a := fr.slots[in.args[1]]
			if in.op == OpUDiv {
				fr.slots[in.args[0]] = a / b
			} else {
				fr.slots[in.args[0]] = a % b
			}
		case OpSDiv, OpSRem:
			b := int64(fr.slots[in.args[2]])
			if b == 0 {
				return Result{}, fmt.Errorf("%s: division by zero", where)
			}
			a := int64(fr.slots[in.args[1]])
			if in.op == OpSDiv {
				fr.slots[in.args[0]] = uint64(a / b)
			} else {
				fr.slots[in.args[0]] = uint64(a % b)
			}
		case OpAnd:
			fr.slots[in.args[0]] = fr.slots[in.args[1]] & fr.slots[in.args[2]]
		case OpOr:
			fr.slots[in.args[0]] = fr.slots[in.args[1]] | fr.slots[in.args[2]]
		case OpXor:
			fr.slots[in.args[0]] = fr.slots[in.args[1]] ^ fr.slots[in.args[2]]
		case OpShl:
			fr.slots[in.args[0]] = fr.slots[in.args[1]] << (fr.slots[in.args[2]] & 63)
		case OpShr:
			fr.slots[in.args[0]] = fr.slots[in.args[1]] >> (fr.slots[in.args[2]] & 63)
		case OpSar:
			fr.slots[in.args[0]] = uint64(int64(fr.slots[in.args[1]]) >> (fr.slots[in.args[2]] & 63))
		case OpNorm:
			bits := int(in.args[2])
			signed := in.args[3] != 0
			fr.slots[in.args[0]] = normBits(fr.slots[in.args[1]], bits, signed)
		case OpCmp:
			a := fr.slots[in.args[1]]
			b := fr.slots[in.args[2]]
			var res bool
			switch in.cond {
			case CondEq:
				res = a == b
			case CondNe:
				res = a != b
			case CondSlt:
				res = int64(a) < int64(b)
			case CondSle:
				res = int64(a) <= int64(b)
			case CondSgt:
				res = int64(a) > int64(b)
			case CondSge:
				res = int64(a) >= int64(b)
			case CondUlt:
				res = a < b
			case CondUle:
				res = a <= b
			case CondUgt:
				res = a > b
			case CondUge:
				res = a >= b
			}
			if res {
				fr.slots[in.args[0]] = 1
			} else {
				fr.slots[in.args[0]] = 0
			}
		case OpSelect:
			if fr.slots[in.args[1]] != 0 {
				fr.slots[in.args[0]] = fr.slots[in.args[2]]
			} else {
				fr.slots[in.args[0]] = fr.slots[in.args[3]]
			}
		case OpJmp, OpJmp16:
			fr.pc = in.targetPC
		case OpJnz, OpJnz16:
			if fr.slots[in.args[0]] != 0 {
				fr.pc = in.targetPC
			}
		case OpJz, OpJz16:
			if fr.slots[in.args[0]] == 0 {
				fr.pc = in.targetPC
			}
		case OpCall:
			callee := int(in.args[0])
			argBase := int(in.args[1])
			dst := int(in.args[2])
			cfn := vm.img.Functions[callee]
			callArgs := make([]uint64, cfn.ParamCount)
			for i := range callArgs {
				callArgs[i] = fr.slots[argBase+i]
			}
			if cfn.External {
				h := vm.opts.Host[cfn.Name]
				if h == nil {
					return Result{}, fmt.Errorf("%s: unresolved external @%s", where, cfn.Name)
				}
				res, err := h(vm, callArgs)
				if err != nil {
					return Result{}, fmt.Errorf("%s: extern @%s: %w", where, cfn.Name, err)
				}
				if dst != NoDstSlot {
					fr.slots[dst] = res
				}
				continue
			}
			if len(frames) >= vm.opts.MaxCallDepth {
				return Result{}, fmt.Errorf("call depth limit %d exceeded", vm.opts.MaxCallDepth)
			}
			nf, err := vm.newFrame(callee, callArgs)
			if err != nil {
				return Result{}, err
			}
			nf.callDst = dst
			frames = append(frames, nf)
		case OpRet, OpRetv:
			var val uint64
			if in.op == OpRet {
				val = fr.slots[in.args[0]]
			}
			vm.sp = fr.prevSP
			frames = frames[:len(frames)-1]
			if len(frames) == 0 {
				return Result{Value: val, Steps: vm.steps}, nil
			}
			if fr.callDst >= 0 && fr.callDst < SlotCount && fr.callDst != NoDstSlot {
				frames[len(frames)-1].slots[fr.callDst] = val
			}
		case OpTrap:
			return Result{}, fmt.Errorf("%s: trap", where)
		case OpLd8U, OpLd8S, OpLd16U, OpLd16S, OpLd32U, OpLd32S, OpLd64:
			addr := fr.slots[in.args[1]]
			bits := 64
			signed := false
			switch in.op {
			case OpLd8U:
				bits = 8
			case OpLd8S:
				bits, signed = 8, true
			case OpLd16U:
				bits = 16
			case OpLd16S:
				bits, signed = 16, true
			case OpLd32U:
				bits = 32
			case OpLd32S:
				bits, signed = 32, true
			}
			raw, err := vm.readRaw(addr, bits/8)
			if err != nil {
				return Result{}, fmt.Errorf("%s: %w", where, err)
			}
			fr.slots[in.args[0]] = normBits(raw, bits, signed)
		case OpSt8, OpSt16, OpSt32, OpSt64:
			addr := fr.slots[in.args[0]]
			val := fr.slots[in.args[1]]
			size := 8
			switch in.op {
			case OpSt8:
				size = 1
			case OpSt16:
				size = 2
			case OpSt32:
				size = 4
			}
			if err := vm.writeRaw(addr, size, val); err != nil {
				return Result{}, fmt.Errorf("%s: %w", where, err)
			}
		default:
			return Result{}, fmt.Errorf("%s: unhandled opcode", where)
		}
	}
	return Result{}, fmt.Errorf("execution ended without a return")
}

func (vm *VM) newFrame(fi int, args []uint64) (*vmFrame, error) {
	fn := vm.img.Functions[fi]
	need := (uint64(fn.FrameSize) + 15) &^ 15
	if need > vm.sp || vm.sp-need < vm.dataEnd+16 {
		return nil, fmt.Errorf("func @%s: stack overflow (frame %d bytes)", fn.Name, fn.FrameSize)
	}
	prev := vm.sp
	base := vm.sp
	if need > 0 {
		vm.sp -= need
		base = vm.sp
	}
	fr := &vmFrame{
		fi:      fi,
		code:    vm.decoded[fi],
		base:    base,
		prevSP:  prev,
		callDst: NoDstSlot,
	}
	for i, a := range args {
		if i < SlotCount {
			fr.slots[i] = a
		}
	}
	return fr, nil
}

func (vm *VM) readRaw(addr uint64, n int) (uint64, error) {
	if n < 1 || n > 8 {
		return 0, fmt.Errorf("bad memory read size %d", n)
	}
	if addr < dataBase {
		return 0, fmt.Errorf("memory read at 0x%x below data region 0x%x", addr, dataBase)
	}
	if addr > uint64(len(vm.mem)) || uint64(n) > uint64(len(vm.mem))-addr {
		return 0, fmt.Errorf("memory read at 0x%x size %d out of bounds", addr, n)
	}
	var raw uint64
	for i := 0; i < n; i++ {
		raw |= uint64(vm.mem[int(addr)+i]) << (8 * uint(i))
	}
	return raw, nil
}

func (vm *VM) writeRaw(addr uint64, n int, v uint64) error {
	if n < 1 || n > 8 {
		return fmt.Errorf("bad memory write size %d", n)
	}
	if addr < dataBase {
		return fmt.Errorf("memory write at 0x%x below data region 0x%x", addr, dataBase)
	}
	if addr > uint64(len(vm.mem)) || uint64(n) > uint64(len(vm.mem))-addr {
		return fmt.Errorf("memory write at 0x%x size %d out of bounds", addr, n)
	}
	for i := 0; i < n; i++ {
		vm.mem[int(addr)+i] = byte(v >> (8 * uint(i)))
	}
	return nil
}

// Memory returns the VM's byte-addressable memory.
func (vm *VM) Memory() []byte { return vm.mem }

// GlobalAddr returns the runtime address of a global.
func (vm *VM) GlobalAddr(name string) (uint64, bool) {
	a, ok := vm.globals[name]
	return a, ok
}

// FunctionAddr returns the synthetic address of a function.
func (vm *VM) FunctionAddr(name string) (uint64, bool) {
	a, ok := vm.funcAddrs[name]
	return a, ok
}

// ReadUint reads n little-endian bytes from guest memory.
func (vm *VM) ReadUint(addr uint64, n int) (uint64, error) { return vm.readRaw(addr, n) }

// ReadCString reads a NUL-terminated string from guest memory up to max bytes.
func (vm *VM) ReadCString(addr uint64, max int) (string, error) {
	if max <= 0 {
		max = 4096
	}
	var b strings.Builder
	for i := 0; i < max; i++ {
		a := addr + uint64(i)
		if a >= uint64(len(vm.mem)) {
			return "", fmt.Errorf("string read at 0x%x out of bounds", addr)
		}
		c := vm.mem[int(a)]
		if c == 0 {
			return b.String(), nil
		}
		b.WriteByte(c)
	}
	return "", fmt.Errorf("string at 0x%x lacks NUL within %d bytes", addr, max)
}

// RunImage decodes, verifies and executes an image's main function.
func RunImage(data []byte, opts Options) (Result, error) {
	img, err := DecodeImage(data)
	if err != nil {
		return Result{}, err
	}
	vm, err := NewVM(img, opts)
	if err != nil {
		return Result{}, err
	}
	return vm.Run("main")
}
