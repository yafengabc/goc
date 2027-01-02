// Package alias defines the target-independent alias and memory-effect
// contract shared by Core IR passes and MachineIR cleanup passes.
//
// The initial implementation is deliberately conservative: it understands
// concrete roots (globals, allocas, compiler-private stack slots), exact
// byte ranges, zero-offset GEP folding, escaped objects and barrier memory
// operations. It is not a points-to or SCEV implementation; anything it
// cannot prove concrete is MayAlias.
package alias

import "fmt"

// ObjectKind identifies the storage root a Location belongs to.
type ObjectKind uint8

const (
	UnknownObject ObjectKind = iota
	GlobalObject
	AllocaObject
	StackSlotObject
	NullObject
)

func (k ObjectKind) String() string {
	switch k {
	case GlobalObject:
		return "global"
	case AllocaObject:
		return "alloca"
	case StackSlotObject:
		return "stackslot"
	case NullObject:
		return "null"
	}
	return "unknown"
}

// Object is a concrete storage root. Two different concrete objects cannot
// alias. UnknownObject represents an unknown/escaped pointer that may point
// at anything reachable.
type Object struct {
	Kind ObjectKind
	Name string
}

func (o Object) String() string {
	if o.Kind == UnknownObject || o.Name == "" {
		return o.Kind.String()
	}
	return o.Kind.String() + ":" + o.Name
}

// Location describes one memory location or provably rooted pointer.
//
// OffsetKnown/Size/Align let an analysis prove that two accesses inside the
// same object are disjoint. Size <= 0 means the access size is unknown; Align
// <= 0 means the guaranteed alignment is unknown (treated as unspecified, not
// misaligned). Escaped marks an object whose address may have been exposed:
// calls/inline assembly/unknown writes may then access an alloca or stack slot
// that would otherwise be private.
type Location struct {
	Object      Object
	Offset      int64
	OffsetKnown bool
	Size        int64 // bytes; <= 0 means unknown
	Align       int   // bytes; <= 0 means unspecified
	Escaped     bool
}

func (l Location) WithEscaped(escaped bool) Location {
	l.Escaped = escaped
	return l
}

func (l Location) String() string {
	off := ""
	if l.OffsetKnown {
		off = fmt.Sprintf("%+d", l.Offset)
	} else {
		off = "?"
	}
	return fmt.Sprintf("%s%s[size=%d align=%d escaped=%v]", l.Object, off, l.Size, l.Align, l.Escaped)
}

// AliasResult is the result of an alias query. MustAlias is only returned for
// provably identical byte ranges of the same concrete object.
type AliasResult uint8

const (
	MayAlias AliasResult = iota
	NoAlias
	MustAlias
)

func (r AliasResult) String() string {
	switch r {
	case NoAlias:
		return "noalias"
	case MustAlias:
		return "mustalias"
	}
	return "mayalias"
}

// AccessKind is the direction of one concrete memory access.
type AccessKind uint8

const (
	Read AccessKind = iota
	Write
)

// Access is one concrete load or store.
type Access struct {
	Kind     AccessKind
	Loc      Location
	Align    int
	Volatile bool
	Atomic   bool
}

// Effect summarizes what an instruction or operation may do to memory.
//
// Regular loads/stores set Reads or Writes and Loc/Align. Calls and inline
// assembly set ReadsUnknown/WritesUnknown (plus Reads/Writes), meaning they
// may touch any externally visible or escaped object, but not a private
// alloca/stack slot. Volatile and atomic accesses are barriers: optimizers
// must not forward across them or delete them, and MayRead/MayClobber return
// true conservatively regardless of the concrete location.
type Effect struct {
	Reads         bool
	Writes        bool
	ReadsUnknown  bool
	WritesUnknown bool
	Volatile      bool
	Atomic        bool
	Loc           Location
	Align         int
}

func LoadEffect(loc Location, align int, volatile, atomic bool) Effect {
	return Effect{Reads: true, Volatile: volatile, Atomic: atomic, Loc: loc, Align: align}
}

func StoreEffect(loc Location, align int, volatile, atomic bool) Effect {
	return Effect{Writes: true, Volatile: volatile, Atomic: atomic, Loc: loc, Align: align}
}

// AccessEffect converts a concrete load/store access to an Effect.
func AccessEffect(a Access) Effect {
	if a.Kind == Read {
		return LoadEffect(a.Loc, a.Align, a.Volatile, a.Atomic)
	}
	return StoreEffect(a.Loc, a.Align, a.Volatile, a.Atomic)
}

// CallEffect is a call that may read and write arbitrary externally visible
// or escaped memory.
func CallEffect() Effect {
	return Effect{Reads: true, Writes: true, ReadsUnknown: true, WritesUnknown: true}
}

// InlineAsmEffect is an opaque inline-assembly barrier.
func InlineAsmEffect() Effect {
	return Effect{Reads: true, Writes: true, ReadsUnknown: true, WritesUnknown: true}
}

// UnknownEffect is an opaque unknown memory clobber.
func UnknownEffect() Effect {
	return Effect{Reads: true, Writes: true, ReadsUnknown: true, WritesUnknown: true}
}

// AliasAnalysis answers whether two Locations may refer to overlapping bytes.
type AliasAnalysis interface {
	Alias(a, b Location) AliasResult
}

// MemoryEffects combines alias queries with memory-effect queries used by
// forwarding, dead-store elimination and slot cleanup passes.
type MemoryEffects interface {
	AliasAnalysis
	// MayRead reports whether e may observe bytes at loc.
	MayRead(e Effect, loc Location) bool
	// MayClobber reports whether e may write bytes at loc.
	MayClobber(e Effect, loc Location) bool
	// IsBarrier reports whether e is an optimization barrier (call, inline
	// asm, unknown memory clobber, volatile or atomic access).
	IsBarrier(e Effect) bool
	// CanForward reports whether a value written by store can be reused by a
	// later load without an intervening clobbering effect.
	CanForward(store, load Access) bool
	// CanEliminateStore reports whether a store is a non-volatile, non-atomic
	// store that a dead-store optimization may delete.
	CanEliminateStore(store Access) bool
}

// Analyzer is the conservative baseline implementation of MemoryEffects. It
// holds no mutable state and may be shared between goroutines.
type Analyzer struct{}

func NewAnalyzer() *Analyzer { return &Analyzer{} }

var _ MemoryEffects = (*Analyzer)(nil)

// Alias implements the baseline alias rules:
//   - different concrete objects never alias;
//   - unknown pointers may alias globals/escaped objects, but cannot alias an
//     unescaped alloca or private stack slot;
//   - same-object accesses use exact offset/size ranges when known; GEP zero
//     offset collapses to its base location while unknown offsets stay
//     MayAlias;
//   - unknown or misaligned accesses are conservatively MayAlias.
func (a *Analyzer) Alias(x, y Location) AliasResult {
	if x.Object.Kind == UnknownObject || y.Object.Kind == UnknownObject {
		if x.Object.Kind == UnknownObject && y.Object.Kind == UnknownObject {
			return MayAlias
		}
		other := x
		if x.Object.Kind == UnknownObject {
			other = y
		}
		if (other.Object.Kind == AllocaObject || other.Object.Kind == StackSlotObject) && !other.Escaped {
			return NoAlias
		}
		return MayAlias
	}
	if !validObject(x.Object) || !validObject(y.Object) {
		return MayAlias
	}
	if x.Object != y.Object {
		return NoAlias
	}
	if !x.OffsetKnown || !y.OffsetKnown {
		return MayAlias
	}
	if !alignmentPossible(x) || !alignmentPossible(y) {
		return MayAlias
	}
	if x.Size <= 0 || y.Size <= 0 {
		return MayAlias
	}
	xEnd, ok := rangeEnd(x.Offset, x.Size)
	if !ok {
		return MayAlias
	}
	yEnd, ok := rangeEnd(y.Offset, y.Size)
	if !ok {
		return MayAlias
	}
	if xEnd <= y.Offset || yEnd <= x.Offset {
		return NoAlias
	}
	if x.Offset == y.Offset && x.Size == y.Size {
		return MustAlias
	}
	return MayAlias
}

func validObject(o Object) bool {
	switch o.Kind {
	case GlobalObject, AllocaObject, StackSlotObject, NullObject:
		return true
	}
	return false
}

func alignmentPossible(loc Location) bool {
	if loc.Align <= 0 {
		return true
	}
	if loc.Align&(loc.Align-1) != 0 {
		return false
	}
	if loc.OffsetKnown && loc.Offset%int64(loc.Align) != 0 {
		return false
	}
	return true
}

func rangeEnd(off, size int64) (int64, bool) {
	if size <= 0 {
		return 0, false
	}
	const maxI64 = int64(^uint64(0) >> 1)
	if off > maxI64-size {
		return 0, false
	}
	return off + size, true
}

func unknownMayTouch(loc Location) bool {
	if loc.Object.Kind == AllocaObject || loc.Object.Kind == StackSlotObject {
		return loc.Escaped
	}
	return true
}

func (a *Analyzer) MayRead(e Effect, loc Location) bool {
	if !e.Reads {
		return false
	}
	if e.Volatile || e.Atomic {
		// Volatile/atomic observations are barriers even when the concrete
		// location would otherwise be disjoint.
		return true
	}
	if e.ReadsUnknown {
		return unknownMayTouch(loc)
	}
	return a.Alias(e.Loc, loc) != NoAlias
}

func (a *Analyzer) MayClobber(e Effect, loc Location) bool {
	if !e.Writes {
		return false
	}
	if e.Volatile || e.Atomic {
		return true
	}
	if e.WritesUnknown {
		return unknownMayTouch(loc)
	}
	return a.Alias(e.Loc, loc) != NoAlias
}

func (a *Analyzer) IsBarrier(e Effect) bool {
	return e.Volatile || e.Atomic || e.ReadsUnknown || e.WritesUnknown
}

func sameLocation(x, y Location) bool {
	if !validObject(x.Object) || x.Object != y.Object {
		return false
	}
	if !x.OffsetKnown || !y.OffsetKnown || x.Offset != y.Offset {
		return false
	}
	if x.Size <= 0 || x.Size != y.Size {
		return false
	}
	return alignmentPossible(x) && alignmentPossible(y)
}

func (a *Analyzer) CanForward(store, load Access) bool {
	if store.Kind != Write || load.Kind != Read {
		return false
	}
	if store.Volatile || load.Volatile || store.Atomic || load.Atomic {
		return false
	}
	return sameLocation(store.Loc, load.Loc)
}

func (a *Analyzer) CanEliminateStore(store Access) bool {
	return store.Kind == Write && !store.Volatile && !store.Atomic
}
