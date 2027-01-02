# Source location / unwind 元数据接口（P1.5.7 预留）

P1.5 第 7 项只冻结最小接口与字段，不生成 DWARF/CodeView/`.pdata`/`.eh_frame`。现有发射器忽略这些元数据，输出字节不变；后续调试/unwind writer 可以直接消费字段，不需要修改 IR/MIR/发射器签名。

## Source location

- `frontend.FuncDecl.Line`：函数声明行号（parser 从声明符 token 行填入，0 表示未知）。
- `core.Function.Line`：由 `coregen` 从 `FuncDecl.Line` 复制（定义与原型声明均保留）。
- `core.Instr.Line`：现有指令行号（coregen 从语句/表达式位置填入）。
- `machine.SourceLoc{File,Line,Col}`：已有机器层位置结构；`Instr.Loc` 指令级、`Function.Loc` 函数级（由 `riscv`/`amd64` lowering 从 `core.Function.Line` 复制）。`String()`/`IsValid()` 提供 `file:line:col` 渲染，verifier 错误消息附带 `(loc)`。
- 启发式约定：`File`/`Col` 在早期 lowering 可以为空；优化 pass 可以复制、保留或丢弃位置，不得影响代码语义。

## Unwind / frame metadata

`src/core/machine/unwind.go`：

- `UnwindInfo`：`Present`、`Personality`、`CFARegister`、`CFAOffset`（CFA = reg + offset）、`CodeAlign`/`DataAlign`、`Rules []UnwindRule`。
- `UnwindRule`：`Register`、`Kind`（`UnwindRuleUndefined`/`UnwindRuleSameValue`/`UnwindRuleCFAOffset`）、CFA 相对 `Offset`。
- `UnwindFDE` / `UnwindTable`：预留按函数 PC 范围的描述表（`Format` 目前为 `"none"`），供未来对象/异常表 emitter 使用。
- `Function.Unwind *UnwindInfo`：函数级可选附加信息；`VerifyLevel`（至少 light/full）调用 `UnwindInfo.Validate()` 检查 CFA/对齐/重复寄存器规则等结构不变量。
- RV32 发射器在 frame layout 之后填充 `Function.Unwind`：CFA = `sp + frame.size`（`CFARegister=RegSP`, `CFAOffset=frame.size`），被保存寄存器（`ra` 与用到的 callee-saved）生成 `UnwindRuleCFAOffset`，offset 为 `saveOffset - frame.size`。当前不发射 CFI 指令或 unwind 段。

## Emitter 扩展点

- `emit.Capabilities.SourceLocations` / `UnwindMetadata` / `Disassembler` 保留为 false；`emit.Artifact` 的 sections/symbols/relocations/constants/calls/branches 契约不变。
- 将来生成调试/异常段时，可在 emitter 中读取 `machine.Function.Loc`、`Function.Unwind` 和 `Instr.Loc`，只需在 `Artifact` 上追加可选字段/节描述，不改变现有 MIR 与 ABI 接口。

## Inline / 死函数裁剪

- `core.Function.NoInline` 可禁止 `InlineSimpleCalls` 内联该函数（默认 false）；`InlineSimpleCalls` 仍保持单块、小函数、零调用、零 alloca 的限制，克隆指令时保留 `Line` 字段。
- `PruneUnreachableFunctions` 保持从 `main`/`exit`、函数地址值（全局初始化/参数/间接调用）传播可达性，遇到 inline asm 保守跳过裁剪；完整调用图/函数属性/全局 DCE 留给后续增量。
