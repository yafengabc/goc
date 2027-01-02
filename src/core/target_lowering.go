package core

import "fmt"

// LegalKind describes how a core type is represented in MachineIR.
type LegalKind uint8

const (
	LegalUnsupported LegalKind = iota
	LegalVoid
	LegalScalar
	LegalPair
)

// LegalType is the target-lowered representation of a core type. Scalar types
// fit one native integer register; pair types are split into ordered machine
// words (RV32 i64 => two 32-bit words).
type LegalType struct {
	Kind   LegalKind
	Bits   int   // source scalar width (or total width for a pair)
	Signed bool  // source integer signedness
	Ptr    bool  // pointer-typed value (Bits is the pointer width)
	Words  []int // per-word widths for LegalPair; nil for scalars
}

// WordWidths returns the machine word widths used to represent the type.
func (lt LegalType) WordWidths() []int {
	if lt.Kind == LegalVoid || lt.Kind == LegalUnsupported {
		return nil
	}
	if len(lt.Words) > 0 {
		out := make([]int, len(lt.Words))
		copy(out, lt.Words)
		return out
	}
	return []int{lt.Bits}
}

// WordCount returns the number of machine words in the representation.
func (lt LegalType) WordCount() int {
	return len(lt.WordWidths())
}

// ABIClass is the coarse ABI classification of a value.
type ABIClass uint8

const (
	ABIClassVoid ABIClass = iota
	ABIClassInteger
	ABIClassFloat
	ABIClassAggregate
)

func (c ABIClass) String() string {
	switch c {
	case ABIClassVoid:
		return "void"
	case ABIClassInteger:
		return "integer"
	case ABIClassFloat:
		return "float"
	case ABIClassAggregate:
		return "aggregate"
	}
	return "unknown"
}

// ABILocationKind identifies where one ABI word is passed or returned.
type ABILocationKind uint8

const (
	ABILocationNone ABILocationKind = iota
	ABILocationRegister
	ABILocationStack
)

func (k ABILocationKind) String() string {
	switch k {
	case ABILocationRegister:
		return "register"
	case ABILocationStack:
		return "stack"
	case ABILocationNone:
		return "none"
	}
	return "unknown"
}

// ABILocation is one machine word of an argument or return value location.
// StackOffset is measured from the incoming/outgoing argument-area base; on
// Win64 this includes the 32-byte shadow-space area before stack arguments.
type ABILocation struct {
	Kind        ABILocationKind
	Reg         int   // target physical register id for ABILocationRegister
	StackOffset int64 // byte offset for ABILocationStack
	Width       int   // ABI word width in bits
}

func (loc ABILocation) String() string {
	switch loc.Kind {
	case ABILocationRegister:
		return fmt.Sprintf("reg%d/%d", loc.Reg, loc.Width)
	case ABILocationStack:
		return fmt.Sprintf("stack%+d/%d", loc.StackOffset, loc.Width)
	}
	return "none"
}

// AddressingModel describes the target's constant and global-addressing
// assumptions used by lowering. OpLa/OpLi remain target-independent MIR ops;
// this records what a target may expect them to materialize.
type AddressingModel struct {
	PointerBits      int
	Endian           Endian
	SymbolAbsolute   bool // OpLa may materialize symbol+offset directly
	SymbolPCRelative bool // target has a PC-relative symbol relocation path
	GlobalViaGOT     bool // globals must be reached through a GOT/import slot
	MaxImmBits       int  // largest direct integer immediate width; 0 if unconstrained/unknown
}

// TargetABI exposes the target calling convention and data-layout facts the
// legalizer/emitter share. Implementations must be immutable after creation.
type TargetABI interface {
	Name() string
	Layout() *TargetInfo
	StackAlign() int
	WordBytes() int
	ShadowBytes() int64
	IntArgRegs() []int
	ReturnRegs() []int
	// FloatArgRegs/FloatReturnRegs list floating-point argument/return
	// registers. Empty means the target passes floats in integer registers
	// (for example RV32 soft-float).
	FloatArgRegs() []int
	FloatReturnRegs() []int
	// FloatArgRegsIndependent reports whether floating-point argument registers
	// form a separate sequence from integer argument registers (SysV64) rather
	// than sharing positional slots (Win64).
	FloatArgRegsIndependent() bool
	CallerSaved() []int
	CalleeSaved() []int
	CallClobber() []int
	Addressing() AddressingModel
	ClassifyType(t *Type) (ABIClass, error)
}

// ABIConfig configures the shared ABI descriptor. Target packages fill in the
// register sets and stack conventions; a hook may override classification for
// target-private rules.
type ABIConfig struct {
	Name                    string
	Layout                  *TargetInfo
	IntArgRegs              []int
	ReturnRegs              []int
	FloatArgRegs            []int
	FloatReturnRegs         []int
	FloatArgRegsIndependent bool
	CallerSaved             []int
	CalleeSaved             []int
	CallClobber             []int
	StackAlign              int
	WordBytes               int
	ShadowBytes             int64
	Addressing              AddressingModel
	ClassifyHook            func(*Type) (ABIClass, error)
}

// ABIInfo is the standard TargetABI implementation backed by ABIConfig.
type ABIInfo struct {
	name                    string
	layout                  *TargetInfo
	intArgRegs              []int
	returnRegs              []int
	floatArgRegs            []int
	floatReturnRegs         []int
	floatArgRegsIndependent bool
	callerSaved             []int
	calleeSaved             []int
	callClobber             []int
	stackAlign              int
	wordBytes               int
	shadowBytes             int64
	addressing              AddressingModel
	classifyHook            func(*Type) (ABIClass, error)
}

// NewABIInfo creates an immutable ABI descriptor.
func NewABIInfo(cfg ABIConfig) *ABIInfo {
	if cfg.Layout == nil {
		cfg.Layout = &TargetInfo{}
	}
	if cfg.StackAlign <= 0 {
		cfg.StackAlign = cfg.Layout.StackAlign
	}
	if cfg.StackAlign <= 0 {
		cfg.StackAlign = 16
	}
	if cfg.WordBytes <= 0 {
		cfg.WordBytes = (cfg.Layout.WordBits() + 7) / 8
	}
	if cfg.WordBytes <= 0 {
		cfg.WordBytes = 4
	}
	if cfg.Addressing.PointerBits == 0 {
		cfg.Addressing.PointerBits = cfg.Layout.WordBits()
	}
	if cfg.Addressing.Endian == 0 && cfg.Layout.Endian != 0 {
		cfg.Addressing.Endian = cfg.Layout.Endian
	}
	return &ABIInfo{
		name:                    cfg.Name,
		layout:                  cfg.Layout,
		intArgRegs:              cloneInts(cfg.IntArgRegs),
		returnRegs:              cloneInts(cfg.ReturnRegs),
		floatArgRegs:            cloneInts(cfg.FloatArgRegs),
		floatReturnRegs:         cloneInts(cfg.FloatReturnRegs),
		floatArgRegsIndependent: cfg.FloatArgRegsIndependent,
		callerSaved:             cloneInts(cfg.CallerSaved),
		calleeSaved:             cloneInts(cfg.CalleeSaved),
		callClobber:             cloneInts(cfg.CallClobber),
		stackAlign:              cfg.StackAlign,
		wordBytes:               cfg.WordBytes,
		shadowBytes:             cfg.ShadowBytes,
		addressing:              cfg.Addressing,
		classifyHook:            cfg.ClassifyHook,
	}
}

func cloneInts(in []int) []int {
	if len(in) == 0 {
		return nil
	}
	out := make([]int, len(in))
	copy(out, in)
	return out
}

func (a *ABIInfo) Name() string                  { return a.name }
func (a *ABIInfo) Layout() *TargetInfo           { return a.layout }
func (a *ABIInfo) StackAlign() int               { return a.stackAlign }
func (a *ABIInfo) WordBytes() int                { return a.wordBytes }
func (a *ABIInfo) ShadowBytes() int64            { return a.shadowBytes }
func (a *ABIInfo) IntArgRegs() []int             { return cloneInts(a.intArgRegs) }
func (a *ABIInfo) ReturnRegs() []int             { return cloneInts(a.returnRegs) }
func (a *ABIInfo) FloatArgRegs() []int           { return cloneInts(a.floatArgRegs) }
func (a *ABIInfo) FloatReturnRegs() []int        { return cloneInts(a.floatReturnRegs) }
func (a *ABIInfo) FloatArgRegsIndependent() bool { return a.floatArgRegsIndependent }
func (a *ABIInfo) CallerSaved() []int            { return cloneInts(a.callerSaved) }
func (a *ABIInfo) CalleeSaved() []int            { return cloneInts(a.calleeSaved) }
func (a *ABIInfo) CallClobber() []int            { return cloneInts(a.callClobber) }
func (a *ABIInfo) Addressing() AddressingModel   { return a.addressing }

// ClassifyType maps a core type to a coarse ABI class. Aggregates are reported
// as ABIClassAggregate so callers can either apply layout-based classification
// hooks or return an explicit not-implemented diagnostic.
func (a *ABIInfo) ClassifyType(t *Type) (ABIClass, error) {
	if a != nil && a.classifyHook != nil {
		if cls, err := a.classifyHook(t); err != nil {
			return ABIClassVoid, err
		} else if cls != ABIClassVoid {
			return cls, nil
		}
	}
	if t == nil {
		return ABIClassVoid, fmt.Errorf("nil type")
	}
	switch t.Kind {
	case VoidKind:
		return ABIClassVoid, nil
	case IntKind, PtrKind:
		return ABIClassInteger, nil
	case FloatKind:
		return ABIClassFloat, nil
	case ArrayKind, StructKind:
		return ABIClassAggregate, nil
	case FuncKind:
		return ABIClassVoid, fmt.Errorf("function type is not an ABI value")
	}
	return ABIClassVoid, fmt.Errorf("unknown type kind %d", t.Kind)
}

// LoweredParam is one parameter after legalization and ABI location assignment.
type LoweredParam struct {
	Type      *Type
	Legal     LegalType
	Class     ABIClass
	Locations []ABILocation
	ByVal     bool
	// PadBefore is the number of ABI padding words inserted in the flat
	// machine parameter word stream before this parameter's words. It is
	// nonzero when a multi-word stack parameter needs extra alignment after
	// earlier stack parameters (for example an i64/f64 on RV32 that follows a
	// single 32-bit stack word).
	PadBefore int
}

// LoweredSignature is a legalized function signature with ABI locations.
// SRet is reserved for an indirect aggregate return pointer and is nil while
// aggregate returns remain unsupported.
type LoweredSignature struct {
	Variadic        bool
	Params          []LoweredParam
	Result          LegalType
	ResultLocations []ABILocation
	SRet            *ABILocation
	StackBytes      int64
	ShadowBytes     int64
}

// TargetLowering is the shared target query interface used by target lowering
// packages. The shared Lowering implementation covers scalar legalization,
// signature lowering and ABI location assignment; targets may override type
// legality with a hook.
type TargetLowering interface {
	TargetName() string
	DataLayout() *TargetInfo
	ABI() TargetABI
	LegalizeType(t *Type) (LegalType, error)
	LowerSignature(ft *Type) (*LoweredSignature, error)
	LowerFunctionSignature(fn *Function) (*LoweredSignature, error)
}

// LoweringConfig configures the shared TargetLowering implementation.
type LoweringConfig struct {
	TargetName   string
	DiagName     string // diagnostics prefix, e.g. "RV32 MIR"; defaults to TargetName
	Layout       *TargetInfo
	ABI          TargetABI
	LegalizeHook func(t *Type) (lt LegalType, handled bool, err error)
}

// Lowering implements TargetLowering for scalar integer/pointer targets.
type Lowering struct {
	cfg LoweringConfig
}

func NewLowering(cfg LoweringConfig) *Lowering {
	if cfg.Layout == nil {
		cfg.Layout = &TargetInfo{}
	}
	if cfg.DiagName == "" {
		cfg.DiagName = cfg.TargetName
	}
	if cfg.ABI == nil {
		cfg.ABI = NewABIInfo(ABIConfig{Name: cfg.TargetName, Layout: cfg.Layout})
	}
	return &Lowering{cfg: cfg}
}

func (l *Lowering) TargetName() string      { return l.cfg.TargetName }
func (l *Lowering) DataLayout() *TargetInfo { return l.cfg.Layout }
func (l *Lowering) ABI() TargetABI          { return l.cfg.ABI }
func (l *Lowering) diagName() string {
	if l.cfg.DiagName != "" {
		return l.cfg.DiagName
	}
	return l.cfg.TargetName
}

func (l *Lowering) LegalizeType(t *Type) (LegalType, error) {
	if l.cfg.LegalizeHook != nil {
		lt, handled, err := l.cfg.LegalizeHook(t)
		if err != nil || handled {
			return lt, err
		}
	}
	return l.legalizeTypeDefault(t)
}

func (l *Lowering) legalizeTypeDefault(t *Type) (LegalType, error) {
	if t == nil {
		return LegalType{}, fmt.Errorf("nil type")
	}
	wordBits := l.cfg.Layout.WordBits()
	switch t.Kind {
	case VoidKind:
		return LegalType{Kind: LegalVoid}, nil
	case IntKind:
		if t.Bits <= 0 {
			return LegalType{}, fmt.Errorf("%s cannot represent %s (invalid integer width)", l.diagName(), t)
		}
		if t.Bits <= wordBits {
			return LegalType{Kind: LegalScalar, Bits: t.Bits, Signed: t.Signed}, nil
		}
		if t.Bits == 64 && wordBits == 32 && l.cfg.Layout.NeedsSplit64() {
			w := 32
			return LegalType{Kind: LegalPair, Bits: t.Bits, Signed: t.Signed, Words: []int{w, w}}, nil
		}
		return LegalType{}, fmt.Errorf("%s cannot represent %s (%d-bit integer does not fit %d-bit legal words)",
			l.diagName(), t, t.Bits, wordBits)
	case PtrKind:
		return LegalType{Kind: LegalScalar, Bits: l.cfg.Layout.PointerBits, Ptr: true}, nil
	case FloatKind:
		return LegalType{}, fmt.Errorf("%s does not support type %s yet (floating-point lowering not implemented)", l.diagName(), t)
	case ArrayKind, StructKind:
		return LegalType{}, fmt.Errorf("%s does not support aggregate type %s yet (aggregate lowering/ABI pending)", l.diagName(), t)
	case FuncKind:
		return LegalType{}, fmt.Errorf("%s does not support function type %s as a value", l.diagName(), t)
	}
	return LegalType{}, fmt.Errorf("%s does not support type %s yet", l.diagName(), t)
}

func (l *Lowering) LowerSignature(ft *Type) (*LoweredSignature, error) {
	if ft == nil || ft.Kind != FuncKind {
		return nil, fmt.Errorf("function has no function type")
	}
	return l.lowerSignature(ft.Ret, ft.Params, ft.Variadic)
}

func (l *Lowering) LowerFunctionSignature(fn *Function) (*LoweredSignature, error) {
	if fn == nil {
		return nil, fmt.Errorf("nil function")
	}
	if fn.Type == nil || fn.Type.Kind != FuncKind {
		return nil, fmt.Errorf("function has no function type")
	}
	paramTypes := fn.Type.Params
	if fn.External && len(fn.Type.Params) > 0 {
		paramTypes = fn.Type.Params
	} else if len(fn.Params) > 0 {
		paramTypes = make([]*Type, 0, len(fn.Params))
		for _, p := range fn.Params {
			if p == nil {
				return nil, fmt.Errorf("nil parameter")
			}
			paramTypes = append(paramTypes, p.Type)
		}
	}
	return l.lowerSignature(fn.Type.Ret, paramTypes, fn.Type.Variadic)
}

func (l *Lowering) lowerSignature(ret *Type, paramTypes []*Type, variadic bool) (*LoweredSignature, error) {
	abi := l.cfg.ABI
	layout := l.cfg.Layout
	diag := l.diagName()
	wordBits := layout.WordBits()
	wordBytes := int64(abi.WordBytes())
	if wordBytes <= 0 {
		wordBytes = int64((wordBits + 7) / 8)
	}
	if wordBytes <= 0 {
		wordBytes = 4
	}
	sig := &LoweredSignature{
		Variadic:    variadic,
		ShadowBytes: abi.ShadowBytes(),
	}

	// Result type and locations.
	if ret != nil && ret.Kind != VoidKind {
		cls, err := abi.ClassifyType(ret)
		if err != nil {
			return nil, fmt.Errorf("return type: %w", err)
		}
		if cls == ABIClassAggregate {
			size, _ := layout.SizeOf(ret)
			align, _ := layout.AlignOf(ret)
			return nil, fmt.Errorf("%s: aggregate return type %s (%d bytes, align %d) requires sret lowering (not implemented yet)",
				diag, ret, size, align)
		}
		lt, err := l.LegalizeType(ret)
		if err != nil {
			return nil, fmt.Errorf("return type: %w", err)
		}
		sig.Result = lt
		retRegs := abi.ReturnRegs()
		if cls == ABIClassFloat {
			if fregs := abi.FloatReturnRegs(); len(fregs) > 0 {
				retRegs = fregs
			}
		}
		words := lt.WordWidths()
		if len(words) > len(retRegs) {
			return nil, fmt.Errorf("%s: return type %s needs %d result registers, ABI provides %d (sret lowering not implemented yet)",
				diag, ret, len(words), len(retRegs))
		}
		for i := range words {
			sig.ResultLocations = append(sig.ResultLocations, ABILocation{
				Kind: ABILocationRegister, Reg: retRegs[i], Width: wordBits,
			})
		}
	} else {
		sig.Result = LegalType{Kind: LegalVoid}
	}

	// Parameters: scalar/pair words are assigned registers first, then stack
	// slots in declaration order. Aggregate by-value/by-reference lowering is
	// deliberately rejected until the ABI hook lands.
	//
	// Multi-word scalars follow the RISC-V ILP32 psABI shape (shared by the
	// generic 32-bit ABI): they are not rounded up to an even register pair.
	// If two argument registers are free they occupy the next pair; if only
	// one is free the low word uses that register and the high word is passed
	// on the stack (8-byte aligned); otherwise both words go to an 8-byte
	// aligned stack slot. Stack alignment padding is reflected in PadBefore so
	// the flat machine parameter word stream stays consistent with the
	// emitter's register/stack slot mapping.
	argRegs := abi.IntArgRegs()
	floatArgRegs := abi.FloatArgRegs()
	useFloatRegs := len(floatArgRegs) > 0
	floatIndependent := abi.FloatArgRegsIndependent()
	regIdx := 0
	floatIdx := 0
	slotIdx := 0
	wordIndex := 0
	stackOff := abi.ShadowBytes()
	for i, pt := range paramTypes {
		if pt == nil {
			return nil, fmt.Errorf("param %d: nil type", i)
		}
		cls, err := abi.ClassifyType(pt)
		if err != nil {
			return nil, fmt.Errorf("param %d type: %w", i, err)
		}
		if cls == ABIClassAggregate {
			size, _ := layout.SizeOf(pt)
			align, _ := layout.AlignOf(pt)
			return nil, fmt.Errorf("%s: aggregate parameter %d (%s, %d bytes, align %d) requires byval lowering (not implemented yet)",
				diag, i, pt, size, align)
		}
		lt, err := l.LegalizeType(pt)
		if err != nil {
			return nil, fmt.Errorf("param %d type: %w", i, err)
		}
		param := LoweredParam{Type: pt, Legal: lt, Class: cls}
		words := lt.WordWidths()
		if useFloatRegs {
			// Targets with distinct floating-point argument registers (x64
			// Win64/SysV): scalar values occupy one argument slot. Win64 shares
			// positional slots between GP and XMM registers; SysV keeps
			// independent GP/SSE sequences.
			if len(words) != 1 {
				return nil, fmt.Errorf("%s: param %d (%s) has %d ABI words; float-register targets expect scalar arguments", diag, i, pt, len(words))
			}
			if cls == ABIClassFloat {
				if floatIndependent {
					if floatIdx < len(floatArgRegs) {
						param.Locations = append(param.Locations, ABILocation{
							Kind: ABILocationRegister, Reg: floatArgRegs[floatIdx], Width: wordBits,
						})
						floatIdx++
					} else {
						stackOff = roundUp(stackOff, wordBytes)
						param.Locations = append(param.Locations, ABILocation{
							Kind: ABILocationStack, StackOffset: stackOff, Width: wordBits,
						})
						stackOff += wordBytes
					}
				} else {
					slot := slotIdx
					if slot < len(floatArgRegs) {
						param.Locations = append(param.Locations, ABILocation{
							Kind: ABILocationRegister, Reg: floatArgRegs[slot], Width: wordBits,
						})
					} else {
						stackOff = roundUp(stackOff, wordBytes)
						param.Locations = append(param.Locations, ABILocation{
							Kind: ABILocationStack, StackOffset: stackOff, Width: wordBits,
						})
						stackOff += wordBytes
					}
				}
			} else if floatIndependent {
				if regIdx < len(argRegs) {
					param.Locations = append(param.Locations, ABILocation{
						Kind: ABILocationRegister, Reg: argRegs[regIdx], Width: wordBits,
					})
					regIdx++
				} else {
					stackOff = roundUp(stackOff, wordBytes)
					param.Locations = append(param.Locations, ABILocation{
						Kind: ABILocationStack, StackOffset: stackOff, Width: wordBits,
					})
					stackOff += wordBytes
				}
			} else {
				slot := slotIdx
				if slot < len(argRegs) {
					param.Locations = append(param.Locations, ABILocation{
						Kind: ABILocationRegister, Reg: argRegs[slot], Width: wordBits,
					})
				} else {
					stackOff = roundUp(stackOff, wordBytes)
					param.Locations = append(param.Locations, ABILocation{
						Kind: ABILocationStack, StackOffset: stackOff, Width: wordBits,
					})
					stackOff += wordBytes
				}
			}
			if !floatIndependent {
				slotIdx++
			}
			wordIndex++
			sig.Params = append(sig.Params, param)
			continue
		}
		if len(words) == 2 {
			switch {
			case regIdx+2 <= len(argRegs):
				for w := 0; w < 2; w++ {
					param.Locations = append(param.Locations, ABILocation{
						Kind: ABILocationRegister, Reg: argRegs[regIdx], Width: wordBits,
					})
					regIdx++
				}
			case regIdx+1 <= len(argRegs):
				// Low word in the last register, high word on the stack. With
				// only scalar parameters this always lands at stack offset 0;
				// reject an impossible mid-pair padding gap explicitly rather
				// than emitting a mismatched stream.
				param.Locations = append(param.Locations, ABILocation{
					Kind: ABILocationRegister, Reg: argRegs[regIdx], Width: wordBits,
				})
				regIdx++
				aligned := roundUp(stackOff, wordBytes*2)
				targetWord := int64(len(argRegs)) + aligned/wordBytes
				if targetWord != int64(wordIndex+1) {
					return nil, fmt.Errorf("%s: param %d (%s) split register/stack pair would need mid-pair padding (unsupported)", diag, i, pt)
				}
				stackOff = aligned
				param.Locations = append(param.Locations, ABILocation{
					Kind: ABILocationStack, StackOffset: stackOff, Width: wordBits,
				})
				stackOff += wordBytes
			default:
				aligned := roundUp(stackOff, wordBytes*2)
				targetWord := int64(len(argRegs)) + aligned/wordBytes
				if pad := int(targetWord - int64(wordIndex)); pad > 0 {
					param.PadBefore = pad
				}
				stackOff = aligned
				for w := 0; w < 2; w++ {
					param.Locations = append(param.Locations, ABILocation{
						Kind: ABILocationStack, StackOffset: stackOff, Width: wordBits,
					})
					stackOff += wordBytes
				}
			}
			wordIndex += param.PadBefore + 2
		} else {
			for range words {
				if regIdx < len(argRegs) {
					param.Locations = append(param.Locations, ABILocation{
						Kind: ABILocationRegister, Reg: argRegs[regIdx], Width: wordBits,
					})
					regIdx++
					continue
				}
				stackOff = roundUp(stackOff, wordBytes)
				param.Locations = append(param.Locations, ABILocation{
					Kind: ABILocationStack, StackOffset: stackOff, Width: wordBits,
				})
				stackOff += wordBytes
			}
			wordIndex += len(words)
		}
		sig.Params = append(sig.Params, param)
	}
	stackAlign := int64(abi.StackAlign())
	if stackAlign <= 0 {
		stackAlign = 1
	}
	sig.StackBytes = roundUp(stackOff, stackAlign)
	return sig, nil
}
