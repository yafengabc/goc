package interp

import (
	"fmt"

	"goc/core"
)

// HostFunc implements an external (declaration-only) Core IR function. It
// receives the call's argument values and returns a Go scalar, []byte
// aggregate, or interp.Value. Returning an error aborts execution.
type HostFunc func(vm *VM, args []Value) (any, error)

// Options configures a VM. Zero values select defaults.
type Options struct {
	MaxSteps     uint64 // instruction budget; 0 => 50,000,000
	MaxCallDepth int    // call nesting limit; 0 => 256
	StackSize    int64  // stack bytes; 0 => 1 MiB
	Host         map[string]HostFunc
	// ExternGlobals supplies initial bytes for external (declaration-only)
	// globals. The key must name an external global in the module and the
	// byte length must match its target-specific size exactly.
	ExternGlobals map[string][]byte
}

const (
	defaultMaxSteps     = 50_000_000
	defaultMaxCallDepth = 256
	defaultStackSize    = 1 << 20
	dataBase            = uint64(0x10000)
	funcAddrBase        = uint64(0x40000000)
	funcAddrStride      = uint64(16)
	maxStackSize        = int64(1 << 30)
)

// VM executes one Core IR module. It is not safe for concurrent use.
type VM struct {
	mod *core.Module
	ti  *core.TargetInfo

	mem      []byte
	ptrBytes int
	dataBase uint64
	dataEnd  uint64

	stackBase  uint64
	stackLimit uint64
	stackCur   uint64

	globals       map[*core.Global]uint64
	globalByName  map[string]*core.Global
	funcs         map[string]*core.Function
	funcAddr      map[*core.Function]uint64
	funcByAddr    map[uint64]*core.Function
	host          map[string]HostFunc
	externGlobals map[string][]byte

	maxSteps uint64
	steps    uint64
	maxDepth int
	depth    int
}

type frame struct {
	fn      *core.Function
	vals    map[*core.Value]Value
	vaStart uint64
}

// New validates m and creates a VM with its globals and stack initialized.
func New(m *core.Module, opts Options) (*VM, error) {
	if m == nil {
		return nil, fmt.Errorf("interp: nil module")
	}
	if err := m.Verify(); err != nil {
		return nil, fmt.Errorf("interp: invalid module: %w", err)
	}
	ti := m.Target
	if ti == nil {
		ti = core.X86_64Windows()
	}
	if ti.PointerBits != 32 && ti.PointerBits != 64 {
		return nil, fmt.Errorf("interp: unsupported pointer width %d", ti.PointerBits)
	}
	maxSteps := opts.MaxSteps
	if maxSteps == 0 {
		maxSteps = defaultMaxSteps
	}
	maxDepth := opts.MaxCallDepth
	if maxDepth == 0 {
		maxDepth = defaultMaxCallDepth
	}
	if maxDepth < 0 {
		return nil, fmt.Errorf("interp: negative MaxCallDepth")
	}
	stackSize := opts.StackSize
	if stackSize == 0 {
		stackSize = defaultStackSize
	}
	if stackSize < 0 || stackSize > maxStackSize {
		return nil, fmt.Errorf("interp: invalid stack size %d", stackSize)
	}
	vm := &VM{
		mod:           m,
		ti:            ti,
		ptrBytes:      ti.PointerBits / 8,
		dataBase:      dataBase,
		globals:       make(map[*core.Global]uint64),
		globalByName:  make(map[string]*core.Global),
		funcs:         make(map[string]*core.Function),
		funcAddr:      make(map[*core.Function]uint64),
		funcByAddr:    make(map[uint64]*core.Function),
		host:          make(map[string]HostFunc),
		externGlobals: make(map[string][]byte, len(opts.ExternGlobals)),
		maxSteps:      maxSteps,
		maxDepth:      maxDepth,
	}
	for name, h := range opts.Host {
		vm.host[name] = h
	}
	for name, data := range opts.ExternGlobals {
		vm.externGlobals[name] = append([]byte(nil), data...)
	}
	for i, fn := range m.Functions {
		if fn == nil {
			continue
		}
		if fn.Name != "" {
			vm.funcs[fn.Name] = fn
		}
		addr := funcAddrBase + uint64(i)*funcAddrStride
		if ti.PointerBits == 32 && addr > 0xffffffff {
			return nil, fmt.Errorf("interp: too many functions for 32-bit address space")
		}
		vm.funcAddr[fn] = addr
		vm.funcByAddr[addr] = fn
	}
	if err := vm.layoutGlobals(); err != nil {
		return nil, fmt.Errorf("interp: %w", err)
	}
	stackAlign := uint64(16)
	if ti.StackAlign > 0 {
		stackAlign = uint64(ti.StackAlign)
	}
	stackBase := alignUpU64(vm.dataEnd, stackAlign)
	if stackBase < vm.dataBase+16 {
		stackBase = alignUpU64(vm.dataBase+16, stackAlign)
	}
	if stackBase >= funcAddrBase {
		return nil, fmt.Errorf("interp: globals end at 0x%x, overlapping function addresses at 0x%x", stackBase, funcAddrBase)
	}
	if uint64(stackSize) > funcAddrBase-stackBase {
		return nil, fmt.Errorf("interp: stack size %d does not fit below function address space", stackSize)
	}
	stackLimit := stackBase + uint64(stackSize)
	if stackLimit > uint64(^uint(0)>>1) {
		return nil, fmt.Errorf("interp: address space too large")
	}
	vm.mem = make([]byte, int(stackLimit))
	vm.stackBase = stackBase
	vm.stackLimit = stackLimit
	vm.stackCur = stackBase
	if err := vm.initGlobals(); err != nil {
		return nil, fmt.Errorf("interp: %w", err)
	}
	return vm, nil
}

// Steps returns the number of Core IR instructions executed (phis and
// terminators included).
func (vm *VM) Steps() uint64 { return vm.steps }

// GlobalAddr returns the address assigned to a named global.
func (vm *VM) GlobalAddr(name string) (uint64, bool) {
	g, ok := vm.globalByName[name]
	if !ok {
		return 0, false
	}
	addr, ok := vm.globals[g]
	return addr, ok
}

// FunctionAddr returns the synthetic address assigned to a named function.
func (vm *VM) FunctionAddr(name string) (uint64, bool) {
	fn, ok := vm.funcs[name]
	if !ok {
		return 0, false
	}
	addr, ok := vm.funcAddr[fn]
	return addr, ok
}

// ReadMemory returns a copy of n bytes starting at addr.
func (vm *VM) ReadMemory(addr uint64, n int) ([]byte, error) {
	if err := vm.checkMem(addr, n); err != nil {
		return nil, err
	}
	out := make([]byte, n)
	copy(out, vm.mem[int(addr):int(addr)+n])
	return out, nil
}

// WriteMemory overwrites memory starting at addr with data.
func (vm *VM) WriteMemory(addr uint64, data []byte) error {
	if err := vm.checkMem(addr, len(data)); err != nil {
		return err
	}
	copy(vm.mem[int(addr):int(addr)+len(data)], data)
	return nil
}

// ReadCString reads a NUL-terminated byte string starting at addr. At most max
// bytes (excluding the terminator) are accepted; max <= 0 selects 4096.
func (vm *VM) ReadCString(addr uint64, max int) (string, error) {
	if max <= 0 {
		max = 4096
	}
	out := make([]byte, 0, 32)
	for i := 0; i < max; i++ {
		a := addr + uint64(i)
		if err := vm.checkMem(a, 1); err != nil {
			return "", err
		}
		b := vm.mem[int(a)]
		if b == 0 {
			return string(out), nil
		}
		out = append(out, b)
	}
	return "", fmt.Errorf("unterminated C string at 0x%x (limit %d bytes)", addr, max)
}

// Call invokes a named function with Go arguments. Fixed parameters are
// converted to the Core IR signature; variadic extras are passed as 8-byte
// slots (integers as i64/u64, floats as f64, or an explicit interp.Value).
func (vm *VM) Call(name string, args ...any) (Value, error) {
	fn, ok := vm.funcs[name]
	if !ok {
		return Value{}, fmt.Errorf("interp: function @%s not found", name)
	}
	if fn.Type == nil || fn.Type.Kind != core.FuncKind {
		return Value{}, fmt.Errorf("interp: @%s has invalid function type", name)
	}
	params := fn.Type.Params
	if len(args) < len(params) || (!fn.Type.Variadic && len(args) != len(params)) {
		return Value{}, fmt.Errorf("interp: call @%s: got %d args, want %d", name, len(args), len(params))
	}
	vals := make([]Value, 0, len(args))
	for i, pt := range params {
		v, err := fromGo(args[i], pt, vm.ti)
		if err != nil {
			return Value{}, fmt.Errorf("interp: call @%s arg %d: %w", name, i, err)
		}
		vals = append(vals, v)
	}
	for i := len(params); i < len(args); i++ {
		v, err := vm.valueFromAny(args[i])
		if err != nil {
			return Value{}, fmt.Errorf("interp: call @%s variadic arg %d: %w", name, i, err)
		}
		vals = append(vals, v)
	}
	return vm.invoke(fn, vals)
}

// Main calls the module's main() function and returns its integer result.
func (vm *VM) Main() (int64, error) {
	v, err := vm.Call("main")
	if err != nil {
		return 0, err
	}
	if v.IsVoid() {
		return 0, fmt.Errorf("interp: main returned void")
	}
	if v.typ == nil || !v.typ.IsInt() {
		return 0, fmt.Errorf("interp: main returned non-integer type %s", v.typ)
	}
	return v.Int64(), nil
}

func (vm *VM) valueFromAny(x any) (Value, error) {
	if v, ok := x.(Value); ok {
		if v.typ == nil {
			return Value{}, fmt.Errorf("untyped Value")
		}
		return v, nil
	}
	switch n := x.(type) {
	case bool:
		if n {
			return intScalar(core.I64, 1), nil
		}
		return intScalar(core.I64, 0), nil
	case int:
		return intScalar(core.I64, uint64(int64(n))), nil
	case int8:
		return intScalar(core.I64, uint64(int64(n))), nil
	case int16:
		return intScalar(core.I64, uint64(int64(n))), nil
	case int32:
		return intScalar(core.I64, uint64(int64(n))), nil
	case int64:
		return intScalar(core.I64, uint64(n)), nil
	case uint:
		return intScalar(core.U64, uint64(n)), nil
	case uint8:
		return intScalar(core.U64, uint64(n)), nil
	case uint16:
		return intScalar(core.U64, uint64(n)), nil
	case uint32:
		return intScalar(core.U64, uint64(n)), nil
	case uint64:
		return intScalar(core.U64, n), nil
	case float32:
		return float64Value(core.F64, float64(n)), nil
	case float64:
		return float64Value(core.F64, n), nil
	default:
		return Value{}, fmt.Errorf("unsupported variadic argument type %T", x)
	}
}

func (vm *VM) invoke(fn *core.Function, args []Value) (Value, error) {
	if fn.External {
		return vm.callHost(fn, args)
	}
	return vm.callFunction(fn, args)
}

func (vm *VM) callHost(fn *core.Function, args []Value) (Value, error) {
	h, ok := vm.host[fn.Name]
	if !ok {
		return Value{}, fmt.Errorf("interp: external function @%s is not provided by host", fn.Name)
	}
	raw, err := h(vm, args)
	if err != nil {
		return Value{}, fmt.Errorf("interp: host function @%s: %w", fn.Name, err)
	}
	if fn.Type == nil || fn.Type.Ret == nil || fn.Type.Ret.IsVoid() {
		return Value{typ: core.VoidType}, nil
	}
	val, err := fromGo(raw, fn.Type.Ret, vm.ti)
	if err != nil {
		return Value{}, fmt.Errorf("interp: host function @%s return: %w", fn.Name, err)
	}
	return val, nil
}

func (vm *VM) callFunction(fn *core.Function, args []Value) (Value, error) {
	if fn == nil || fn.External {
		return Value{}, fmt.Errorf("interp: cannot execute nil/external function directly")
	}
	if vm.depth >= vm.maxDepth {
		return Value{}, fmt.Errorf("interp: call depth limit %d exceeded calling @%s", vm.maxDepth, fn.Name)
	}
	vm.depth++
	defer func() { vm.depth-- }()
	if fn.Type == nil {
		return Value{}, fmt.Errorf("interp: function @%s has nil type", fn.Name)
	}
	fixed := len(fn.Params)
	if len(args) < fixed || (!fn.Type.Variadic && len(args) != fixed) {
		return Value{}, fmt.Errorf("interp: @%s expects %d args, got %d", fn.Name, fixed, len(args))
	}
	frameBase := vm.stackCur
	defer func() { vm.stackCur = frameBase }()

	fr := &frame{
		fn:   fn,
		vals: make(map[*core.Value]Value, len(fn.Values)),
	}
	for i, pv := range fn.Params {
		val, err := coerceValue(args[i], pv.Type, vm.ti)
		if err != nil {
			return Value{}, vm.callErr(fn, fmt.Errorf("parameter %d: %w", i, err))
		}
		fr.vals[pv] = val
	}
	if fn.Type.Variadic {
		extras := args[fixed:]
		slots := len(extras)
		if slots < 1 {
			slots = 1
		}
		vaAddr, err := vm.allocStack(uint64(slots)*8, 8)
		if err != nil {
			return Value{}, vm.callErr(fn, err)
		}
		for i, ev := range extras {
			if ev.IsAggregate() {
				return Value{}, vm.callErr(fn, fmt.Errorf("variadic aggregate value is not supported"))
			}
			vm.writeUint(vaAddr+uint64(i*8), 8, ev.lo)
		}
		fr.vaStart = vaAddr
	}

	cur := fn.Entry
	if cur == nil {
		return Value{}, fmt.Errorf("interp: @%s has no entry block", fn.Name)
	}
	var prev *core.Block
	for {
		if cur == nil {
			return Value{}, fmt.Errorf("interp: @%s reached nil block", fn.Name)
		}
		// Evaluate leading phis in parallel from the incoming edge values.
		type phiUpdate struct {
			dst *core.Value
			val Value
		}
		var updates []phiUpdate
		idx := 0
		for idx < len(cur.Instrs) && cur.Instrs[idx].Op == core.OpPhi {
			in := cur.Instrs[idx]
			vm.steps++
			if vm.maxSteps > 0 && vm.steps > vm.maxSteps {
				return Value{}, fmt.Errorf("interp: step limit %d exceeded in @%s", vm.maxSteps, fn.Name)
			}
			var incoming *core.Value
			for _, inc := range in.Incoming {
				if inc.Block == prev {
					incoming = inc.Value
					break
				}
			}
			if incoming == nil {
				return Value{}, vm.instrErr(fn, cur, in, fmt.Errorf("no incoming value from predecessor %s", blockLabel(prev)))
			}
			val, err := vm.evalOperand(incoming, fr)
			if err != nil {
				return Value{}, vm.instrErr(fn, cur, in, err)
			}
			val, err = coerceValue(val, in.Result.Type, vm.ti)
			if err != nil {
				return Value{}, vm.instrErr(fn, cur, in, err)
			}
			updates = append(updates, phiUpdate{dst: in.Result, val: val})
			idx++
		}
		for _, u := range updates {
			fr.vals[u.dst] = u.val
		}

		next := (*core.Block)(nil)
		finished := false
		for ; idx < len(cur.Instrs); idx++ {
			in := cur.Instrs[idx]
			vm.steps++
			if vm.maxSteps > 0 && vm.steps > vm.maxSteps {
				return Value{}, fmt.Errorf("interp: step limit %d exceeded in @%s", vm.maxSteps, fn.Name)
			}
			if in.Op == core.OpPhi {
				return Value{}, vm.instrErr(fn, cur, in, fmt.Errorf("phi not at start of block"))
			}
			switch in.Op {
			case core.OpBr:
				if in.Target == nil {
					return Value{}, vm.instrErr(fn, cur, in, fmt.Errorf("nil branch target"))
				}
				next = in.Target
				finished = true
			case core.OpCondBr:
				if len(in.Args) != 1 {
					return Value{}, vm.instrErr(fn, cur, in, fmt.Errorf("condbr needs one condition"))
				}
				cond, err := vm.evalOperand(in.Args[0], fr)
				if err != nil {
					return Value{}, vm.instrErr(fn, cur, in, err)
				}
				if cond.lo&1 != 0 {
					next = in.True
				} else {
					next = in.False
				}
				if next == nil {
					return Value{}, vm.instrErr(fn, cur, in, fmt.Errorf("nil condbr target"))
				}
				finished = true
			case core.OpSwitch:
				if len(in.Args) != 1 {
					return Value{}, vm.instrErr(fn, cur, in, fmt.Errorf("switch needs one operand"))
				}
				x, err := vm.evalOperand(in.Args[0], fr)
				if err != nil {
					return Value{}, vm.instrErr(fn, cur, in, err)
				}
				cmp, err := vm.switchCanonical(x)
				if err != nil {
					return Value{}, vm.instrErr(fn, cur, in, err)
				}
				next = in.Default
				for _, c := range in.Cases {
					if c.Value == cmp {
						next = c.Dest
						break
					}
				}
				if next == nil {
					return Value{}, vm.instrErr(fn, cur, in, fmt.Errorf("switch has nil destination"))
				}
				finished = true
			case core.OpRet:
				if fn.Type.Ret == nil || fn.Type.Ret.IsVoid() {
					if len(in.Args) != 0 {
						return Value{}, vm.instrErr(fn, cur, in, fmt.Errorf("void function returns a value"))
					}
					return Value{typ: core.VoidType}, nil
				}
				if len(in.Args) != 1 {
					return Value{}, vm.instrErr(fn, cur, in, fmt.Errorf("return needs one value"))
				}
				val, err := vm.evalOperand(in.Args[0], fr)
				if err != nil {
					return Value{}, vm.instrErr(fn, cur, in, err)
				}
				val, err = coerceValue(val, fn.Type.Ret, vm.ti)
				if err != nil {
					return Value{}, vm.instrErr(fn, cur, in, err)
				}
				return val, nil
			case core.OpUnreachable:
				return Value{}, vm.instrErr(fn, cur, in, fmt.Errorf("reached unreachable"))
			default:
				if err := vm.evalInstr(in, fr, fn); err != nil {
					return Value{}, vm.instrErr(fn, cur, in, err)
				}
			}
			if finished {
				break
			}
		}
		if !finished {
			return Value{}, fmt.Errorf("interp: @%s block %s has no terminator", fn.Name, blockLabel(cur))
		}
		prev = cur
		cur = next
	}
}

func (vm *VM) switchCanonical(x Value) (int64, error) {
	if x.typ == nil || x.IsAggregate() || x.typ.IsFloat() || x.IsVoid() {
		return 0, fmt.Errorf("switch operand must be an integer or pointer")
	}
	if x.typ.IsPtr() {
		return int64(x.lo), nil
	}
	if x.typ.Bits > 64 {
		return 0, fmt.Errorf("switch operand width %d is unsupported", x.typ.Bits)
	}
	if x.typ.Signed {
		return signExtend64(x.lo, x.typ.Bits), nil
	}
	return int64(x.lo & maskBits(x.typ.Bits)), nil
}

func blockLabel(b *core.Block) string {
	if b == nil {
		return "<entry>"
	}
	if b.Name != "" {
		return b.Name
	}
	return "<unnamed>"
}

func (vm *VM) callErr(fn *core.Function, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("interp: @%s: %w", fn.Name, err)
}

func (vm *VM) instrErr(fn *core.Function, blk *core.Block, in *core.Instr, err error) error {
	loc := fmt.Sprintf("@%s.%s", fn.Name, blockLabel(blk))
	if in != nil && in.Line > 0 {
		return fmt.Errorf("interp: %s line %d (%s): %w", loc, in.Line, in.Op, err)
	}
	if in != nil {
		return fmt.Errorf("interp: %s (%s): %w", loc, in.Op, err)
	}
	return fmt.Errorf("interp: %s: %w", loc, err)
}

func (vm *VM) evalOperand(v *core.Value, fr *frame) (Value, error) {
	if v == nil {
		return Value{}, fmt.Errorf("nil operand")
	}
	switch v.Kind {
	case core.VReg, core.VParam:
		val, ok := fr.vals[v]
		if !ok {
			return Value{}, fmt.Errorf("value %s is undefined at this point", v)
		}
		return val, nil
	case core.VConstInt, core.VConstFloat, core.VConstNull, core.VGlobal, core.VFunc:
		return vm.staticValue(v)
	default:
		return Value{}, fmt.Errorf("unsupported value kind %d for %s", v.Kind, v)
	}
}

func (vm *VM) evalInstr(in *core.Instr, fr *frame, fn *core.Function) error {
	ptrMask := maskBits(vm.ti.PointerBits)
	arg := func(i int) (Value, error) {
		if i < 0 || i >= len(in.Args) {
			return Value{}, fmt.Errorf("missing operand %d", i)
		}
		return vm.evalOperand(in.Args[i], fr)
	}
	store := func(val Value) error {
		if in.Result == nil {
			return fmt.Errorf("instruction has no result")
		}
		val, err := coerceValue(val, in.Result.Type, vm.ti)
		if err != nil {
			return err
		}
		fr.vals[in.Result] = val
		return nil
	}
	switch in.Op {
	case core.OpAdd, core.OpSub, core.OpMul, core.OpUDiv, core.OpSDiv,
		core.OpURem, core.OpSRem, core.OpShl, core.OpLShr, core.OpAShr,
		core.OpAnd, core.OpOr, core.OpXor:
		if len(in.Args) != 2 {
			return fmt.Errorf("%s needs two operands", in.Op)
		}
		a, err := arg(0)
		if err != nil {
			return err
		}
		b, err := arg(1)
		if err != nil {
			return err
		}
		res, err := evalIntBinary(in.Op, a, b, in.Result.Type)
		if err != nil {
			return err
		}
		return store(res)
	case core.OpFAdd, core.OpFSub, core.OpFMul, core.OpFDiv:
		if len(in.Args) != 2 {
			return fmt.Errorf("%s needs two operands", in.Op)
		}
		a, err := arg(0)
		if err != nil {
			return err
		}
		b, err := arg(1)
		if err != nil {
			return err
		}
		res, err := evalFloatBinary(in.Op, a, b, in.Result.Type)
		if err != nil {
			return err
		}
		return store(res)
	case core.OpICmp:
		if len(in.Args) != 2 {
			return fmt.Errorf("icmp needs two operands")
		}
		a, err := arg(0)
		if err != nil {
			return err
		}
		b, err := arg(1)
		if err != nil {
			return err
		}
		res, err := evalICmp(in.Pred, a, b, a.typ, vm.ti.PointerBits)
		if err != nil {
			return err
		}
		return store(res)
	case core.OpFCmp:
		if len(in.Args) != 2 {
			return fmt.Errorf("fcmp needs two operands")
		}
		a, err := arg(0)
		if err != nil {
			return err
		}
		b, err := arg(1)
		if err != nil {
			return err
		}
		res, err := evalFCmp(in.Pred, a, b, a.typ)
		if err != nil {
			return err
		}
		return store(res)
	case core.OpTrunc, core.OpZExt, core.OpSExt, core.OpPtrToInt, core.OpIntToPtr,
		core.OpBitCast, core.OpSIToFP, core.OpUIToFP, core.OpFPToSI, core.OpFPToUI,
		core.OpFPExt, core.OpFPTrunc:
		a, err := arg(0)
		if err != nil {
			return err
		}
		res, err := vm.evalCast(in, a)
		if err != nil {
			return err
		}
		return store(res)
	case core.OpAlloca:
		t := in.AllocType
		if t == nil {
			return fmt.Errorf("alloca has nil type")
		}
		size, err := vm.ti.SizeOf(t)
		if err != nil {
			return err
		}
		align := in.Align
		if align <= 0 {
			align, err = vm.ti.AlignOf(t)
			if err != nil {
				return err
			}
		}
		if align < 1 {
			align = 1
		}
		addr, err := vm.allocStack(uint64(size), uint64(align))
		if err != nil {
			return err
		}
		return store(Value{typ: in.Result.Type, lo: addr & ptrMask})
	case core.OpLoad:
		ptr, err := arg(0)
		if err != nil {
			return err
		}
		if !ptr.typ.IsPtr() {
			return fmt.Errorf("load operand is not a pointer")
		}
		res, err := vm.readValue(ptr.lo&ptrMask, in.Result.Type)
		if err != nil {
			return err
		}
		return store(res)
	case core.OpStore:
		if len(in.Args) != 2 {
			return fmt.Errorf("store needs pointer and value")
		}
		ptr, err := arg(0)
		if err != nil {
			return err
		}
		val, err := arg(1)
		if err != nil {
			return err
		}
		if !ptr.typ.IsPtr() || ptr.typ.Elem == nil {
			return fmt.Errorf("store operand is not a pointer")
		}
		return vm.writeValue(ptr.lo&ptrMask, ptr.typ.Elem, val)
	case core.OpGEP:
		if len(in.Args) < 1 {
			return fmt.Errorf("gep needs a base operand")
		}
		base, err := arg(0)
		if err != nil {
			return err
		}
		if !base.typ.IsPtr() {
			return fmt.Errorf("gep base is not a pointer")
		}
		idxs := make([]Value, 0, len(in.Args)-1)
		for i := 1; i < len(in.Args); i++ {
			v, err := arg(i)
			if err != nil {
				return err
			}
			idxs = append(idxs, v)
		}
		addr, err := vm.evalGEP(base.lo&ptrMask, base.typ, idxs)
		if err != nil {
			return err
		}
		return store(Value{typ: in.Result.Type, lo: addr & ptrMask})
	case core.OpVaStart:
		if fn.Type == nil || !fn.Type.Variadic {
			return fmt.Errorf("va_start in non-variadic function")
		}
		if fr.vaStart == 0 {
			return fmt.Errorf("va_start has no argument area")
		}
		return store(Value{typ: in.Result.Type, lo: fr.vaStart & ptrMask})
	case core.OpSelect:
		if len(in.Args) != 3 {
			return fmt.Errorf("select needs condition, true and false operands")
		}
		cond, err := arg(0)
		if err != nil {
			return err
		}
		x, err := arg(1)
		if err != nil {
			return err
		}
		y, err := arg(2)
		if err != nil {
			return err
		}
		if cond.lo&1 != 0 {
			return store(x)
		}
		return store(y)
	case core.OpCall:
		args := make([]Value, 0, len(in.Args))
		for i := range in.Args {
			v, err := arg(i)
			if err != nil {
				return err
			}
			args = append(args, v)
		}
		var callee *core.Function
		if in.Callee != nil {
			callee = in.Callee
		} else {
			if in.Indirect == nil {
				return fmt.Errorf("indirect call has no callee")
			}
			ptr, err := vm.evalOperand(in.Indirect, fr)
			if err != nil {
				return err
			}
			if !ptr.typ.IsPtr() {
				return fmt.Errorf("indirect callee is not a pointer")
			}
			addr := ptr.lo & ptrMask
			var ok bool
			callee, ok = vm.funcByAddr[addr]
			if !ok {
				return fmt.Errorf("indirect call to unknown address 0x%x", addr)
			}
		}
		res, err := vm.invoke(callee, args)
		if err != nil {
			return err
		}
		if in.Result == nil {
			return nil
		}
		return store(res)
	case core.OpInlineAsm:
		return fmt.Errorf("inline asm is not supported by the reference interpreter")
	case core.OpPhi:
		return fmt.Errorf("phi encountered outside block entry")
	default:
		return fmt.Errorf("unsupported opcode %s", in.Op)
	}
}
