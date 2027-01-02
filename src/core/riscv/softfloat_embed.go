package riscv

import _ "embed"

// softFloatRuntimeAsm is the RV32IM assembly generated from
// src/goclib/softfloat.c by this compiler itself:
//
//	goc -target rv32 -emit-asm -O1 -o src/core/riscv/runtime/softfloat.asm softfloat.c
//
// (with the goclib.h include stripped, since softfloat.c is self-contained).
// It provides the compiler-rt helper family (__adddf3, __addsf3, comparisons,
// conversions) used by float lowering on targets without an FPU. The assembly
// is only appended when a module references one of those helpers and does not
// define it itself.
//
//go:embed runtime/softfloat.asm
var softFloatRuntimeAsm string
