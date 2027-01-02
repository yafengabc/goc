# Emitter / object 输出契约（P1.5.5）

共享契约位于 `src/core/emit`，把“目标后端发射”与“汇编器/对象写入/链接”之间的边界固定下来。目标是让 RV32、未来 x64 MachineIR 以及后续目标复用同一套输出描述和校验，不重复实现 ABI/帧元数据。

## 两个输出边界

| `OutputKind` | 语义 | 谁决定最终字节/偏移 | 已适配实现 |
|---|---|---|---|
| `OutputAssembly` | 汇编文本（`Artifact.Text`） | 外部汇编器/链接器：分支偏移与松弛、伪指令展开、最终编码 | RV32 GNU asm（`riscv.Emitter`）；x64 Intel asm（legacy `X64Emitter`）与 x64 MIR AT&T/GAS asm（`amd64.EmitOptions{Syntax: SyntaxATT}`，全局对齐输出 `align`/`.balign`） |
| `OutputObject` | 可重定位对象（`Artifact.Object` + `ObjectFormat`） | 对象写入器/汇编器：生成节、符号、重定位；链接仍在外层 | x64 COFF 经 `goa.AssembleObject`（`X64Emitter`）；RV32 内置对象输出显式报未实现 |

`Request` 明确输入边界：`Machine`（MachineIR，RV32 及 P2 x64 MIR）与 `Core`（旧 x64 Core IR → goa 链路，直到 P2 parity）二选一；`TargetOptions` 留给适配器类型化选项。`Capabilities` 声明支持的输出类型、方言、对象格式、常量池/运行时 helper，并预留 `SourceLocations`/`UnwindMetadata`/`Disassembler` 扩展点（当前均为 false）。

## Artifact 字段

- `Sections`：节名、种类（text/rodata/data/bss）、对齐、大小（汇编文本输出大小未知为 0）。
- `Symbols`：`Function`/`Object`/`Constant`，可见性 `external`/`internal`/`weak`/`import`，`Entry`（函数入口）、`Runtime`（target runtime helper）、`AliasOf`（导出别名）。
- `Relocations`：节、所属函数、字节偏移（`-1` 表示汇编器决定）、符号、加数、目标特定 `Kind`（如 `riscv_call`、`riscv_asm_fixup`、`riscv_abs32`、`x64_rel32`、`x64_abs64`）、宽度、是否 PC-relative。
- `Constants`：常量池标签、节、对齐、字节（x64 `.rdata` 的 f32/f64/vector 常量；RV32 当前无常量池）。
- `Calls`：调用点所属函数、直接目标符号或 `Indirect`、是否 `Runtime`、节与偏移。
- `Branches`：`Mode`（`RelaxNone`/`RelaxEmitter`/`RelaxAssembler`）、`ShortBranches`、`Fixups`（条件/无条件/间接分支目标与位置）。RV32 GNU as 与 x64 goa 均使用 `RelaxAssembler`；x64 goa 从 rel8 短分支自动松弛到 rel32（`ShortBranches=true`），RV32 为 false。
- `EntrySymbol`：可执行入口（x64 为 `_start`；RV32 汇编无启动桩时为空）。

## 适配器要点

- `riscv.NewEmitter()` / `riscv.Emitter`：包装 `EmitModuleWithOptions`，仍然会像原接口一样修改传入的 MachineIR（RA/phi/frame）。对象输出返回显式错误并提示使用外部 RISC-V 工具链（`tools/rv32qemu` 使用 gcc 汇编链接）。`__goc_udivdi3`/`__goc_uremdi3` 与内嵌 softfloat 的 `.globl` helper 计入 Runtime 符号；`OpSwitch`/`OpCondBr`/`OpBr` 按最终块布局提取分支 fixup。
- `compiler.NewX64Emitter(X64EmitterOptions)`：包装 `EmitCoreX64WithOptions` 与 `goa.AssembleObject`，输入必须是 Core IR；MachineIR 输入显式提示 P2 未实现。对象输出使用临时目录固定 basename（`module.o`）以保持对象头确定；`InternalSyms` 默认取 `CoreX64InternalSymbols`。

## 校验与扩展

`emit.Run(emitter, req)` 先检查 `Capabilities` 与请求（输入二选一、汇编不带对象格式等），再调用适配器并校验返回的 `Target`/`Output`/`ObjectFormat`/方言声明及 `Artifact.Validate()`（段/符号唯一、引用节存在、重定位不越界、常量池唯一、调用/分支目标、入口符号有效、alias 目标存在）。未支持能力走 `OutputObject`/格式/方言/适配器显式诊断，不静默降级。

后续完整 MC/反汇编/对象编码器可直接实现 `emit.TargetEmitter`；DWARF/CodeView/unwind 元数据在 `Capabilities.SourceLocations`/`UnwindMetadata` 与 `Artifact` 上扩展，无需改变现有汇编/对象边界。
