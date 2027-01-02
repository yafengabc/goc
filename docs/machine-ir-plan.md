# MachineIR 与多后端实现计划

> 基线：`c0f35be`（已实现 x64 / RV32 两个 MachineIR lowering，共享 MachineIR pass 可双目标对照）
> 当前状态（`f2e666c`）：P2 x64 MachineIR 主体已收口，`-core-mir-x64` 通过 82/82 core golden，当前主线核心是 **P2 第 4 项 pass 迁移与 peephole 分层**；其余 P2 项（x64 MIR 表达/parity 边界/ABI/对象输出/A/B 基线）均服务于第 4 项。RIR8/V2 首轮实现已提前落库（`f2e666c`），但在 P0–P2 全部完成前冻结为旁路，不作为当前主线。x64 默认路径仍走旧 core-x64 oracle。

## 1. 目标与边界

目标是把 goc 的代码生成拆成共享 Core SSA IR 与目标后端：原生 ISA 后端走三层 MachineIR 链路，字节码后端在 Core SSA IR 之后走独立的 bytecode IR 链路，并支持多后端复用中端和 MIR pass：

```text
Core SSA IR（goc/core）
  目标无关优化：GVN、GCM、use-width、load 转发、LICM、LSR 等
        │
        ▼
目标合法化与选择（每个 ISA 包）
  类型合法化：32 位目标上的 i64/f64、varargs、结构体参数/返回
  ABI lowering：参数/返回位置、调用破坏、栈对齐
  isel：Core IR → MachineIR（虚拟寄存器、显式 CFG/phi、符号栈槽）
        │
        ▼
MachineIR 框架（goc/core/machine + 各 ISA 包）
  共享 pass：CFG/use-def/liveness/dominators、copy prop、CSE、DCE、
             phi 清理、分支简化、块布局、寄存器分配、栈槽复用
  目标私有：OpInfo/约束、flags/条件码、寻址模式、寄存器类、ABI、编码
        │
        ▼
最终帧布局 → 汇编/机器码 → 对象文件
```

RIR8/V2 字节码后端（第三后端，P3）不经过上面的原生 MachineIR 链路，而是在 Core SSA IR 之后另起分支：

```text
Core SSA IR → RIR8/V2 lowering/合法化 → RIR8/V2 bytecode IR（CFG/虚拟槽/OpInfo）
           → 字节码 verifier/目标局部优化 → bytecode image
```

当前主线是先把 **x64 MIR 的 pass 迁移与 peephole 分层（P2.4）**做完，其他原生 MIR 功能与 parity 项都服务于这个核心；在 P0–P2 全部完成前，不把 RIR8/V2 作为当前主线推进：

1. `x64`（必选；当前核心是 P2.4 pass 迁移）
2. `rv32`（已落地，作为第二目标）
3. `RIR8/V2` 字节码后端（第三后端，P3；首轮实现已提前落库但当前冻结为旁路，独立 bytecode 后端，不经过原生物理 RA/帧布局/汇编对象层；RV64/AArch64/ARM32/Thumb 延后）

边界决策：

- 不做一次性大重写；旧 x64 路径保留为正确性和体积基线，设 `-core-mir-x64` 迁移开关。
- Core SSA IR 只放跨目标共享优化；MachineIR 不追求一份指令集覆盖所有后端。
- RIR8/V2 是字节码 target 方言，接在 Core SSA IR 之后，与原生 MachineIR 后端并列；不作为跨 ISA 共享 IL，不经过物理寄存器分配、帧布局、ABI 和 COFF/ELF 汇编/对象层。以后扩展 RIR64 也只是该 bytecode target 的宽度方言变体，不替代 Core SSA IR。
- RV64/AArch64/ARM32/Thumb 放到 P4/P5，只有 P3 的 RIR8/V2 后端完成并评估后才启动。
- win64/linux64 共用 x64 指令模型，ABI/对象格式（COFF/ELF）作为正交变体。
- 对外形态与 API 边界：项目定位为轻量、体积优先的多后端后端，不追求成为“小 LLVM”；先以仓库内 **Go 包 + CLI/mirtool** 为主要使用入口，暂不实现稳定 C ABI/SDK/外部插件 ABI，也不为假想的外部使用者提前冻结公共接口。内部 Go 包 API 与 IR 文本格式允许在 P1.5/P1.6 和 x64/RV32 稳定前持续迭代，待多后端与验证基线稳定后再评估对外发布和接口冻结。

## 2. 当前基线与已知问题

### 已完成

- `src/core/machine`：`Module/Function/Block/Instr/Operand/VReg/RegClass/Cond/Op`、打印、`Verify`、`Stats`。
- 共享 pass：`CopyPropagate`、`DeadCodeElim`、`LocalCSE`、`FoldTrivialPhis`、`SimplifyBranches`、`Optimize`。
- `src/core/riscv`：RV32 MIR lowering（整数/指针/GEP/load/store/phi/select/call/switch/compare 分支融合）。
- `src/core/amd64`：x64 MIR lowering（GPR64、i1/i8/i16/i32/i64/指针、load/store、cast、compare 分支融合；浮点/聚合/varargs 明确拒绝）。
- 共享 `machine` 补充 `OpTrunc/OpZExt/OpSExt/OpBitCast/OpCmp/OpLd/OpSt`。
- 修复 RV32 lowering 的两处 SSA 多定义：narrow extend 中间值与 i1 load 使用独立 temp。
- CLI：`-emit-riscv-mir`、`-riscv-mir-opt`、`-emit-x64-mir`、`-x64-mir-opt`。
- 双目标 pass 对照：`matmul.c` 在 RV32/x64 MIR 上均为 `instr 77→70 moves 3→0`，`array_sum.c` 均为 `32→30 moves 1→0`。

### P0 需要修正/补齐的问题

> P0 拆成两段：**P0a（立即做，不依赖符号模型）**解决正确性、verifier、基础分析和最小接口；**P0b（P1 前置，可与 P0a 后半并行）**解决 Module 全局/符号/外部函数模型。
> 设计原则：P0 只冻结共享层必须依赖的最小语义和接口；x64 flags、AArch64 condition/csel、ARM 条件码等目标细节留到对应后端实现时补齐，避免在只有 x64/RV32 lowering 的阶段过度设计。

1. **SSA 不变量仍未被 verifier 守住**
   - 当前 `machine.Verify` 只做基本结构检查，没有检查每个 vreg 单定义、定义支配所有使用、phi incoming 与 CFG 前驱一致、操作数形状/宽度、`Ret` 与返回类型一致。
   - 共享 pass 的 `replaceReg` 依赖 SSA 单定义；在 verifier 补齐前不能继续扩展依赖该假设的优化。
2. **`SimplifyBranches` 仍不完整**
   - `evalCond` 写死 32 位，不能用于 64 位目标；`CondBr` 两个操作数都是立即数时缺少宽度元数据来源。
   - 折叠 `condbr -> br` 后没有清理不可达基本块和对应的 phi incoming，和后续强 verifier 冲突。
3. **`lowerSwitch` 的 CFG/phi 关系没有处理**
   - 当前为 case 创建额外 `_swtestN` 块；若 case 目标块有 phi，core 侧 phi incoming 指向原 switch 块，但 MIR 中实际前驱变成 test 块，需要重写 phi incoming 或在支持前明确拒绝/限制。
4. **条件表示不统一**
   - `OpCondBr` 内嵌比较操作数（`Cond + Args[0/1]`），而 `OpSelect` 消费 0/1 条件 vreg。
   - x64 flags/cmov、AArch64 csel、ARM 条件码需要统一的条件/标志抽象；必须在 P0 的 OpInfo/操作数设计里决定，避免 P2 临时加特例。
5. **Opcode/OpInfo 边界未冻结**
   - 共享 `machine` 目前直接带有 RISC-V 风格 op（`Seqz/Snez/Addi/Lw...`）以及 x64 需要的 `OpCmp/OpLd/OpSt`，没有 `OpInfo` 描述 pure/side-effect/terminator/def-use/操作数约束。
   - 需要定义通用 op 与目标 op 的编号/注册边界，共享 pass 只通过 `OpInfo` 查询语义，不直接假设某 ISA。
6. **缺少 MachineIR 基础分析设施**
   - 尚无 MIR 自己的 CFG 前驱/后继、Dominators、def-use/use-list、liveness；verifier 支配检查、phi 清理、RA 都需要这些。
   - `OpAlloca` 仍是原始 size/align，没有符号 `StackSlot`/帧布局；`OpCall` 没有 ABI/clobber/签名信息。
7. **缺少模块级全局/符号/外部函数模型**
   - `machine.Module` 只有 `Name/Target/Functions`；`OpLa`/`OpCall` 只是字符串符号。
   - 需要 `machine.Global`（类型/大小/对齐/初始化/Internal/External）、外部函数签名（参数/返回/varargs/import library）、数据段和重定位/符号模型。
8. **后端基础设施未实现**
   - 无 RV32/x64 MIR 的 liveness/寄存器分配/栈槽分配/帧布局/ABI 发射器；RV32 还不能运行实际程序。
   - RV32 类型合法化缺失：i64/f32/f64/varargs/结构体参数/返回尚不支持（当前明确报错）；x64 MIR 也暂未覆盖浮点、聚合、varargs。

## 3. 代码组织方式

### 3.1 模块边界

- 继续使用 `src/core` 独立 Go module（`goc/core`）；`src/core/machine`、`src/core/riscv`、`src/core/amd64`、`src/core/rir8` 都只依赖 `goc/core`，不反向依赖 `frontend/goc/goclib/gocld`。
- `src/core/rir8` 实现 RIR8/V2 字节码目标：bytecode IR/lowering/合法化、目标 verifier、局部优化和字节码发射。它不依赖 `src/core/machine` 的物理寄存器、帧布局和汇编/对象代码，但可复用/抽取通用 CFG、Dominators、def-use 与验证接口。
- 增加 `src/core/cmd/mirtool`（只依赖 `goc/core`）：
  - P0 先提供 `-verify`、`-print`、`-passes`；
  - 输入形式先支持包内程序化构造/夹具与 `machine.Module.String()` 的有限回读；完整文本 parser 不作为 P0 前置条件；
  - 后续可扩展为独立 MIR 调试工具。
- x64 后端继续复用现有 `src/goc/x64sel.go`、`corex64.go`、`coreregalloc.go` 的经验和代码，不另起炉灶；但 `core/amd64` 不反向 import `src/goc`，相关经验/算法以参数化形式抽到 `goc/core`。
- 目标元数据显式传递：`Module`/优化流水线持有 `*TargetInfo`（或等价的 `OpTable`），不在各 ISA 包用 `init()` 向全局注册表注册。目标 opcode 使用统一分配的编号区或按 `(ISA, opcode)` 隔离，保证 `mirtool` 同时加载多个目标时不存在编号冲突和导入顺序依赖。

### 3.2 包职责

- `core/machine`：CFG/Function/Module/Block/vreg/Operand/栈槽、通用指令容器、OpInfo/TargetInfo 接口、pass 框架、verifier、打印。
- 共享目标/分析接口层（放在 `core` 根包，体量增大后可拆 `core/target`、`core/analysis`、`core/emit`）：Target/DataLayout/ABI/Legalizer、AliasAnalysis/MemoryEffects、LoopInfo、PassManager 分析缓存、TargetEmitter/输出契约；不依赖具体 ISA 或物理 MachineIR 后端。
- 验证与工具链：`core/interp`（或 `src/core/cmd/irinterp`）提供 Core IR 参考解释器；`core/cmd/mirtool` 负责 MIR 解析/打印/验证/pass；`tools/testmatrix`（或等价入口）组织 target × 测试类别 × verify level 的统一运行、golden 检查、差分/ABI/体积/耗时门禁；目标包维护各自解释器（如 `riscv/emu.go`）、RIR8 VM/反汇编和调试转储工具。
- `core/amd64`：x64 opcode/OpInfo、isel、ABI（win64/sysv64）、寄存器类/约束、发射。
- `core/riscv`：RV32（后续 RV64）opcode/OpInfo、isel、ABI、寄存器类/约束、发射。
- `core/rir8`：RIR8/V2 bytecode IR/OpInfo/TargetInfo、Core IR → bytecode lowering（含 >8 位类型/指针/浮点/varargs/聚合体合法化到 VM 模型）、常量池/符号表、局部优化、verifier、字节码发射；RIR64 扩展作为同一 package 的方言/宽度配置。
- AArch64/ARM32 包仅在 P4/P5 建立。

## 4. 分阶段实施

### P0 — SSA/verifier/分析基础与设计定界（P0a 先做；P0b 为 P1 前置）

> **P0a**：正确性、verifier、CFG/Dominators/def-use、分支/switch 修正、最小条件与 OpInfo 接口、`mirtool`。
> **P0b**：Module 全局/符号/外部函数签名模型，可与 P0a 后半并行；外部调用签名检查依赖本项，不阻塞 P0a 验收。

1. **[P0a] 修复并测试降低器正确性**
   - 已修复 RV32 narrow extend / i1 load 的 SSA 多定义；补充回归：重复 `trunc i8` 后 `LocalCSE` 保持语义。
   - 检查 `lowerSwitch`/`lowerGEP`/cast/select 所有写入路径：目标 vreg 只定义一次。
   - switch 统一使用显式 `OpSwitch` 终结符，不再为每个 case 合成 `_swtestN` 块；若目标后续把 `OpSwitch` 展开为测试链，由目标 isel 负责重建 CFG 并重写所有受影响块的 phi incoming，不能留下 pseudo 前驱。
2. **[P0a] 建立 MachineIR CFG/Dominators/def-use 基础设施**
   - 新增 `machine.CFG`（前驱/后继、可达性）、`Dominators`、值定义/使用表、`uses` 查询。
   - 为后续 liveness/RA/verifier 共用，不从 core 包临时借用类型。
3. **[P0a] 强化 `machine.Verify`**
   - 单定义；定义支配所有使用；phi incoming 对应真实前驱、无重复；CondBr 操作数与目标、Br/CondBr 目标合法；Ret 与返回类型/位宽一致；操作数数量和类别符合 OpInfo。
   - **phi 的支配检查按边语义实现**：phi incoming 中的定义需支配对应前驱块的终结指令（或在该边上定义），而不是要求支配 phi 所在块入口，避免误拒合法循环 phi。
   - 外部函数签名/调用参数数量一致性检查依赖 P0b 的符号模型，P0b 落地后再启用。
   - 全量 `Verify` 默认只在单元测试、负例测试、`mirtool -verify` 和 debug/CI 开关下运行；生产编译路径保留可关闭的轻量结构检查，并用 `vfmt`/`tf128_fmt` 大函数基准监控编译耗时，不能无条件在每个 pass 出入口做重验证。
4. **[P0a] 完善 `SimplifyBranches`**
   - 为比较/分支提供宽度元数据（`Instr` 宽度字段或 OpInfo 约束）；未知宽度不折叠；64 位按目标宽度求值。
   - 折叠 `condbr -> br` 后做不可达块裁剪并同步移除 phi incoming；补负例测试。
5. **[P0a] 确定统一条件表示**
   - 采用**条件值统一**：`OpCmp` 产生条件/i1 vreg，`OpCondBr` 和 `OpSelect` 都消费条件 vreg；不再把“CondBr 内嵌比较操作数”作为长期通用表示。
   - 目标优化在 isel/peephole 中把 `Cmp + CondBr` 融合成目标私有指令或带隐式 EFLAGS 的形状（例如 x64 `cmp+jcc`）。EFLAGS 的隐式 def-use、AArch64 csel/条件码、ARM 条件执行由目标 OpInfo 描述，共享 pass 只看条件值和显式 def-use。
   - P0 只冻结共享层的条件语义；具体 flags/条件码编码和融合规则留到对应原生后端（P2/P4/P5）落地时设计。
6. **[P0a] OpInfo/TargetInfo 最小接口与所有权**
   - 定义共享层必需的最小 op 元数据：def/use、pure/可删除、副作用、terminator、隐式操作数/def、操作数形状/宽度、寄存器类约束、是否可移动。
   - 目标元数据由 `Module`/流水线显式持有 `*TargetInfo`/`OpTable`；不在目标包 `init()` 注册全局表；目标 opcode 使用统一编号区或 `(ISA, opcode)` 命名空间，避免 `mirtool` 多目标冲突。
   - 只冻结通用 op 语义和编号边界，不提前冻结所有 ISA 的条件码/flags 细节；让 `core/machine` 的 pass 通过 OpInfo 查询语义，不直接假设 RV32/x64 指令形状；迁移现有 RISC-V 风格 op。
7. **[P0b] 补齐 Module 级符号模型**
   - 增加 `machine.Global`（类型/大小/对齐/初始化/内部外部）、外部函数签名（参数/返回/varargs/import library）、符号表；为 `OpLa`/`OpCall` 提供可解析符号。
   - 落地后开启 verifier 的外部调用签名/参数数量校验；P1 ABI/调用发射依赖本项。
8. **[P0a] `mirtool` 和负例测试**
   - 增加 `src/core/cmd/mirtool`；补 verifier 负例、64 位常量分支、switch CFG/phi、多定义、非支配使用、循环 phi、多目标 opcode 隔离测试。

**P0a 验收**：`cd src/core && go test ./...`（`core`、`machine`、`riscv`、`amd64`）通过；x64/RV32 两个 MIR 后端通过强 verifier（暂不含外部签名检查项）；`coregolden` 82/82、`src/goc` 相关测试通过；x64 `printf("%.2f")` 体积不回退；大函数编译耗时不明显退化。

**P0b 验收**：符号表/外部函数签名单测通过；verifier 对调用参数数量/类型不匹配的负例能报错；`OpLa`/`OpCall` 可解析到模块符号或声明。

### P1 — RV32 MIR 端到端（32 位标量可运行）

1. **栈槽/帧布局**
   - `OpAlloca` 落为符号 `StackSlot`（大小/对齐/生命周期）；建立帧布局前槽合并/偏移分配。
2. **ABI 与调用**
   - RV32 参数/返回寄存器、栈传参、callee/caller-save、16 字节栈对齐、调用点 clobber；补齐 `OpCall` ABI 信息和外部函数签名（依赖 P0b）。
3. **phi 消除与寄存器分配**
   - 实现 phi 到并行 copy/边拆分的明确策略。
   - **RA 主方案定为参数化 Chaitin-Briggs 图着色**：抽取现有 `coreregalloc.go` 的经验为共享分配框架，RV32 GPR 调色板、寄存器类、固定寄存器、call-clobber、spill 槽与目标约束由 `TargetInfo`/OpInfo 提供；不同时实现两套通用分配器，线性扫描只作为未来新目标的独立备选另行评估。
4. **最小 RV32 发射与可复现运行对拍（P1 检查点）**
   - RV32 MIR → 汇编文本发射，先跑通整数/指针子集。
   - 运行依赖固定版本、可复现：在仓库脚本/CI 中明确 QEMU/工具链路径与版本；若外部兄弟仓库工具链不能稳定用于 CI，则增加仓内最小 RV32 解释器或 golden 运行脚本，不把未固定路径的 `rv32c/toscc` 作为唯一验收手段。
   - 运行 `bench/toscc` 纯 32 位整数/指针程序与 x64 对照。
   - **到达本检查点后先进入 P1.5/P1.6 收口多后端基础设施与验证工具链，随后再并行启动 P2**；不必等 P1 合法化和全部语料完成，但 Target/ABI/Legalizer、opcode 边界、alias 接口和语义差分/验证门禁必须先定，避免生产必选的 x64 后端与后续目标各自固化一套实现。
5. **合法化层**
   - i64 → 寄存器对/32 位序列或 helper；f32/f64 → 软浮点/helper；varargs、结构体按值参数/返回拆解；明确 long double 等不支持能力并诊断。
6. **共享 pass 验证**
   - 在 RV32 MIR 上对比 `CopyPropagate/LocalCSE/FoldTrivialPhis/SimplifyBranches/DCE` 的 pass 前后统计；保持 x64 MIR 同口径对照。

**P1 验收**：RV32 上选定整数/指针 C 语料编译运行，输出与 x64/clang 对照一致；MIR verifier 全过；新增测试不依赖 x64 专属路径；运行对拍命令在干净环境可按文档复现。

> **实现状态（P1/P0 收尾完成）**：P0 验证/符号模型、P1 端到端与 P1.5/P1.6 基础设施均已落地。P1 合法化补齐 i64/f32/f64 软浮点、varargs/聚合 `va_arg`、ILP32 psABI 双字/栈对齐、结构体按值参数/返回（coregen 内部指针/隐藏 sret 拆解；`TestCoreRiscvAsmRunStructByValue` 11229 与宿主 gcc 一致；共享 `TargetLowering` 的聚合 byval/sret 签名查询仍保留明确诊断），以及 32 位目标 `long double`/f128 明确诊断（`TestCoreRiscvRejectsLongDouble`；Windows x64 MSVC 语义保持）。P1 第 6 项共享 pass 验证新增 `src/core/lowering/pass_parity_test.go`：同一 Core IR 经 RV32/x64 MIR lowering 后 `OptimizeWithReport` 的 CopyPropagate/LocalCSE/FoldTrivialPhis/SimplifyBranches/ThreadBranches/DeadCodeElim 各轮 PassDelta 与前后 `Stats` 完全一致且 LocalCSE/DCE 有实际消除。P1/P0 验收项全部通过后进入 P2 x64 MachineIR。

### P1.5 — 多后端公共基础设施收口（P2/P3 前置，当前优先）

> **实现状态（P1.5 第 1–7 项已完成）**：共享 `machine.OpTable` 已收口为纯目标无关 opcode：立即数运算改用 `addimm/andimm/.../sltuimm`，内存访问统一为带 `Width`(bits)/`Signed` 的 `OpLoad`/`OpStore`（文本 `load.s32`/`store.32` 等），RISC-V 伪指令 `seqz/snez` 迁入 `core/riscv` 的 `OpTargetBase+` 私有区并由 `riscv.newTargetInfo()` 注册。`OpTable` 增加基于表自身的 `LookupName/NameOf` 反向查询；verifier/parse/print/共享 pass/RA spill/栈槽清理与 `riscv`/`amd64` lowering、RV32 emitter、`mirtool` 已同步切换；`machine.ParseModuleWithTargetInfo` 支持显式目标表解析，泛型 `ParseModule` 不接受目标私有 opcode。第 1 项新增 `core.TargetInfo.WordBits()` 作为字宽主描述；`machine.TargetInfo` 增加指向 `core.TargetInfo` 的 `Layout` 投影及 `NewTargetInfoFromLayout`/`PointerBits()`/`WordBits()`/`DataLayout()`，`riscv`/`amd64` lowering 直接挂载模块布局（旧 `NewTargetInfo` 仅保留给解析器/测试合成目标）。共享 `TargetLowering`/`TargetABI`/`ABIInfo`/`Lowering`、`LegalType`、`ABILocation`、`LoweredSignature`、`AddressingModel` 与合法化/ABI 分类 hook 落在 `src/core/target_lowering.go`；RV32（ILP32）与 x64（Win64/SysV64，按布局选择）实现 ABI 查询与参数/返回位置，浮点、聚合按值及 byval/sret 返回明确未实现诊断。共享 `src/core/lowering` 抽取 `LowerExternalFunction`/`LowerGlobals`，删除 `riscv/globals.go` 与 `amd64/globals.go` 重复副本；lowering 统一经 `LegalizeType`/`LowerFunctionSignature` 与 ABI 查询，RV32 寄存器分配/帧保存共用 ABI 寄存器分区。第 3 项新增共享 `src/core/alias` 包（`Location`/`Object`/`Access`/`Effect`、`AliasAnalysis`/`MemoryEffects` 与保守 `Analyzer`），统一 concrete globals/allocas/stack slots、GEP 零偏移、字节范围与对齐、未知/逃逸指针、volatile/atomic/call/inline asm/unknown clobber 的查询语义；Core `memopt`/`memcfg`/`loadcse` 与 MIR `CleanupSpillSlots` 均改走该接口，`memcfg` 保留流敏感 escape 状态，私有 spill slot 对 call 保持可转发。测试见 `core/target_lowering_test.go`、`machine/target_layout_test.go`、`riscv/abi_test.go`、`amd64/abi_test.go`、`lowering/lowering_test.go`、`alias/alias_test.go`、`core/alias_mem_test.go`、`machine/cleanup_test.go`。验证：`src/core` 全测、`go vet ./...`、`go test -race ./...`、`goa` 测试、`src/goc` Core 相关测试与 `testmatrix smoke,snapshot` 通过，快照 bytes 未变化。第 4 项新增 `src/core/loopinfo.go`（`Loop`/`LoopInfo`/`ComputeLoopInfo`，自然循环入口、回边、循环块、循环外前驱、专用 preheader、父子嵌套与 `InnermostFirst`；`pureloop.go`/`lsr.go`/`simplify.go` 的 LICM 改用共享分析并删除各自重复的循环发现代码）；`src/core/pass.go` 增加 `AnalysisManager`（按 `AnalysisKey` 与函数惰性缓存、`AnalysisDeps`/`ChangeSet` 失效规则、内置 `LoopInfoAnalysis`）、`PassContext`/`ContextPass`/`ChangeAware` 与 `PassManager` 自动失效；测试见 `loopinfo_test.go`、`pass_analysis_test.go`。第 5 项新增 `src/core/emit`（`OutputAssembly`/`OutputObject` 两种输出边界，`AssemblyDialect`/`ObjectFormat`、`Section`、`Symbol` 与 visibility（external/internal/weak/import）、`Relocation`（符号/偏移/加数/宽度/PC-relative；-1 表示汇编器决定）、`Constant`、`CallSite`、`BranchFixup`/`BranchRelaxation`、`Artifact` 及结构校验、`Request`/`Capabilities`/`TargetEmitter`/`Run` 契约检查）；`riscv.Emitter` 适配现有 RV32 GNU asm 发射并输出函数入口/全局 `.data` + `.text` 段、符号可见性、数据 `riscv_abs32` 与代码 `riscv_call`/`riscv_asm_fixup` 重定位、调用点、分支 fixup 与 `RelaxAssembler` 策略，对象输出显式报未实现；`x64` 侧 `src/goc/emit_x64.go` 的 `X64Emitter` 适配现有 Core IR → x64 Intel asm → `goa` 汇编链路（Core IR 输入，MachineIR 输入显式提示 P2），支持 Intel 汇编与 COFF 对象（`goa.AssembleObject`，确定性 basename），元数据含 `_start` 入口、`G_` 全局/导出别名、import、`.rdata` 常量池、`x64_abs64`/`x64_rel32` 重定位、调用点、`jcc/jmp` fixup 与 `RelaxAssembler` + 短分支松弛；预留 `SourceLocations`/`UnwindMetadata`/`Disassembler` capability 扩展点。测试见 `src/core/emit/contract_test.go`、`riscv/emit_contract_test.go`、`src/goc/emit_x64_test.go`。第 6 项在 `RegAllocSpec` 上增加 `CallClobber`（与旧 `CallerSaved` 取并集）、`Precolored`（固定 vreg 物理寄存器，冲突/调用活跃 caller-saved/非调色板均显式报错且不参与溢出）、`SpillCost`（spill 代价 hook，负值报错）、`SpillSlot`（spill 栈槽大小/对齐约束 hook，非法对齐报错）；预留 `CoalescingPolicy`/`RematerializationHook`/`ShrinkWrapPolicy`/`LiveInterval`/`LiveRange` 扩展接口与字段（当前分配器存储但不调用），RV32 分配 spec 改用 `CallClobber`；测试见 `machine/ra_hooks_test.go`。第 7 项新增 `frontend.FuncDecl.Line` → `core.Function.Line` → `machine.Function.Loc` 函数级位置传递（指令级 `Instr.Loc` 已有），`core.Function.NoInline` 抑制 `InlineSimpleCalls`（克隆仍保留 Line，`PruneUnreachableFunctions` 保持现有保守可达性），`machine/unwind.go` 定义 `UnwindInfo`/`UnwindRule`/`UnwindFDE`/`UnwindTable` 与 `Validate()`、`Function.Unwind` 字段并纳入 machine verifier；RV32 发射器在 frame layout 后填充 CFA=`sp+frame.size` 与已保存寄存器（ra/callee-saved）规则（暂不生成 CFI/DWARF/CodeView/unwind 段），文档见 `docs/debug-unwind.md`。P1.5 第 1–7 项全部完成。

目的：趁 x64 MIR parity 和 RIR8/V2 尚未大规模展开，把已经验证的 RV32/旧 x64 经验收口成共享接口，避免后续每个目标重复实现 lowering/ABI/alias/emitter。本阶段只做接口化、抽取和现有代码迁移，不追求 LLVM 级完整实现；暂不实现的项保留 hook 与明确边界，但接口契约先冻结。

1. **统一 Target/DataLayout/ABI/Legalizer（已完成）**
   - 统一 `core.TargetInfo` 与 `machine.TargetInfo` 的关系（单一主描述或明确投影），消除两份指针宽度/字宽/对齐/合法宽度来源漂移；继续遵循目标描述显式挂载到 Module/流水线。
   - 定义 `TargetABI`/`TargetLowering` 等价接口：类型合法化（整数/浮点/指针宽度、合法宽度集合）、聚合体布局与分类、参数/返回/varargs/sret/byval 位置、栈对齐、callee/caller-save 与 call-clobber、常量和全局寻址。目标私有规则通过 hook 提供。
   - 抽取 `riscv/lower.go`、`amd64/lower.go` 中的公共合法化/ABI 逻辑到共享框架；暂不支持特性返回明确诊断，不做静默截断。
2. **清理共享 MachineIR 的 opcode 边界（已完成）**
   - 泛型 `machine` OpTable 只保留真正目标无关的 op（move/copy、基本算术/比较、通用 load/store、转换、控制流等）；将当前泛型表中的 RISC-V 风格 op（如 `Addi/Seqz/Snez/Lw/Sw/...`）迁到 `core/riscv` 的目标私有区（`>= OpTargetBase`）。
   - 同步更新 verifier/parse/print/共享 pass 和 riscv/amd64 lowering/emitter；保证同一进程加载多个目标时 TargetInfo/OpTable 隔离，不通过字符串名称猜测 op 语义。
3. **Alias/Memory-effects 接口（已完成）**
   - 把现有 `core/memopt.go` 的 `memoryRoot`/根对象判别提升为共享 `AliasAnalysis`/`MemoryEffects` 接口：支持 distinct globals/allocas、GEP 零偏移，未知/逃逸指针保守 may-alias。
   - 定义 volatile/atomic/对齐/call/未知内存 clobber 的查询语义；core 的 load 转发/store 消除、MIR 栈槽转发、共享 DSE/清理使用同一接口。先做保守实现和负例测试，不要求完整的 points-to/SCEV。
4. **LoopInfo 与分析管理（已完成）**
   - 从现有 `pureloop.go`/`lsr.go` 等抽取共享自然循环/LoopInfo（入口、回边、前驱块、嵌套关系，可先做满足现有 pass 的简化版）；现有循环 pass 改用它。
   - 在 `PassManager` 上增加显式分析缓存和失效规则（CFG/指令/函数变化时失效对应分析）；没有消费者的分析不强制实现。
5. **Emitter/object 输出契约**
   - 定义统一的 `TargetEmitter`/输出契约：函数入口、全局数据/只读数据、符号与可见性、常量池、重定位、调用目标、分支偏移/松弛等，明确“汇编文本”和“对象文件”两种输出边界。
   - RV32 的 GNU asm + 仓内解释器、x64 的现有 `goa` 汇编链路先作为两个适配实现；共享 ABI/帧元数据不复制。暂不实现 LLVM 式完整 MC/反汇编器，但保留扩展点。
6. **Machine 层接口预留（增量实现）**
   - 在现有 liveness + Chaitin-Briggs RA 上抽象目标寄存器类、固定寄存器、call-clobber、spill 成本、栈槽约束 hook；为后续 live interval、coalescing、rematerialization、spill 成本、shrink-wrap 预留接口。
   - 暂不实现完整指令调度和 LLVM 式 MachineLoop 优化；只在 P2 x64 MIR 确有需要时增量加入，不阻塞 P1.5。
7. **调试/EH/IPA 边界**
   - 最小预留 source location（函数/指令位置）与栈帧/unwind 元数据接口；即使暂不生成 DWARF/CodeView/`.pdata/.eh_frame`，也要让后续能加而不改遍 IR/MIR/发射器。
   - 保留并完善现有 `inline.go`/死函数裁剪的最小能力；调用图/函数属性/全局 DCE 作为后续增量，不纳入 P1.5 阻塞项。

**P1.5 验收**：
- `cd src/core && go test ./...` 通过；RV32 汇编/解释器对拍、现有 x64 golden、`src/goc`/`src/goa` 相关测试不回归。
- 泛型 `machine` 表无 RISC-V 专有 opcode；多目标 OpTable 隔离负例通过；`riscv`/`amd64` lowering 使用统一 Target/ABI/Legalizer 接口（至少公共查询路径和接口实现落地）。
- 共享 alias 接口接入 core memopt 与 MIR 栈槽转发各至少一处，附 volatile/call-clobber/unknown alias 负例；LoopInfo 接入至少一个现有循环 pass；PassManager 分析失效有单测。
- Emitter 输出契约至少被 RV32/x64 适配；source location/unwind 接口文档与字段/空实现预留完成。
- 确认共享层未泄漏 x64 寻址、RISC-V opcode 或 VM 宽度语义；新增接口不明显拖慢 `vfmt`/`tf128_fmt` 编译。

### P1.6 — 验证与工具链基础设施（与 P1.5 并行/P2 前置，当前优先）

目的：现有验证强在结构 verifier、单测和 golden，弱在语义差分、错误注入/模糊测试、ABI/对象互操作和工具可观测性。借鉴 LLVM 的 verifier/fuzz/ABI 测试思路，但不复制完整 lit/DWARF/sanitizer 生态。

> **实现状态（P1.6 第 1–5 项已完成）**：`src/core/interp` 已提供独立于目标 lowering 的 Core IR 参考解释器（整数/指针/f32/f64、聚合体 load/store/GEP、全局 `Init/InitElems/InitBytes/InitPtrs`、函数地址/间接调用/递归、phi/switch/select、8 字节槽 varargs、host 外部函数、`Options.ExternGlobals` 外部数据绑定、`ReadCString`、步数/调用深度/栈上限；f128/inline asm 明确报不支持）。`src/core/riscv` 的 `RunAssemblyWithOptions` 支持宿主外部调用、外部全局注入与结果内存读取；`src/goc/interp_diff_test.go`、`src/goc/interp_observe_test.go` 已对退出码、标准输出、全局初始化、内存哨兵、外部数据符号做 Core 解释器 vs RV32 仓内解释器 vs Windows x64 原生执行三路对拍（`puts` 输出归一化 CRLF，`arr` 哨兵原始字节直接比较，外部 `ext` 在 x64 侧走多单元链接）。`src/core/interp/passdiff_test.go` 固定 seed 逐 pass 差分（`Simplify → PromoteAllocas → ScalarReplaceAllocas → InlineSimpleCalls → Simplify → LayoutBlocks → PruneUnreachableFunctions`）已扩展到三类语料：i32 CFG/循环、聚合+浮点（结构体字段/整体复制/f32 往返/fcmp 分支）、varargs（`va_start` 槽遍历），失配保存含 kind 的反例 JSON 并由回灌测试重放。`tools/coregolden/features.json` 已为 82 个 golden 标注整数/浮点/聚合/指针/数组/循环/switch/varargs 等特性标签，`coregolden` 增加 `-features`、`-list-features`、`-feature <tag>` 并校验清单完整性。第 2 项已补 `machine.VerifyRA`（vreg 类/调色板颜色、ParamSlots/ParamColors、溢出参数、干涉冲突、跨 call 的 CallerSaved 限制）、`machine.VerifyPhysical`（phi 后物理目的/操作数、只读寄存器、栈槽范围/对齐/访问宽度、alloca 槽、call/ret 操作数、phi 不得残留）和 RV32 `VerifyPostRA`（frame 大小/对齐、saved regs 次序与偏移、槽偏移/对齐/不重叠/outgoing 边界、alloca 偏移、参数颜色一致性），并在 `emitModule` 的 `VerifyFull` 路径中于 phi 消除前和 frame layout 后强制检查；新增 Go fuzz：`machine.FuzzParseModule`（含 print/parse 回环、verify、Optimize，模糊测试发现并修复了无 default switch 打印 `default=b-1` 与无操作数 cmp 打印 panic，回归语料已固化）、`riscv.FuzzEmitModuleParsed`、`riscv.FuzzLowerFromBytes`、`amd64.FuzzLowerModuleFromBytes`、`frontend.FuzzLexParse`；CI 已把 `src/core` 纳入 vet/单测，增加 core+frontend `go test -race` 与各 fuzz 目标短时冒烟。第 3 项已新增 `src/goc/abi_interop_test.go`，覆盖 Win64 旧后端与 clang 23.1.4/gcc 16.2.0 对象双向互调（结构体按值传参/返回、浮点/XMM、varargs、shadow space/栈对齐、公开全局/字符串、DLL `__imp_` 导入）、`-core-x64` 标量子集互调、COFF 符号/函数指针数据重定位/`.bss`/长符号名、ELF64 跨对象符号/`SHT_RELA`/链接并通过 `tools/elfcheck` 模拟执行；同时补齐旧后端 Win64 小聚合体按值 ABI、外部符号别名导出、`extern` 全局按 C 声明宽度写入与 COFF `__imp_<name>`→`IAT:` 解析。第 4 项已实现统一 `-target/-emit-ir/-emit-mir/-emit-asm/-emit-obj/-emit-disasm/-emit-bytecode/-verify-mir/-dump` CLI、`machine.SourceLoc` 源位置预留与带函数/块/指令索引的 verifier 诊断、`mirtool -dump`、RV32 反汇编文本、`src/cmd/objdump` PE/ELF 最小转储工具与 `tools/goldenguard` golden 生成/检查/diff 流程（详见 `docs/cli.md`；RIR8 bytecode/反汇编随 P3）。外部工具链默认值/覆盖变量/版本与跳过策略见 `docs/toolchain.md`。当前 Core/MIR 的条件值是 SSA vreg，尚无 EFLAGS 隐式 def-use 模型，flags 检查随 P2 x64 MachineIR 落地；第 5 项 `tools/testmatrix` 已完成（双平台快照基线、CI 门禁与运行说明见 `docs/testmatrix.md`），RIR8 bytecode verifier/disassembler/VM 对拍按计划随 P3 接入。详见 §8 第 12–16 条。

1. **语义 oracle 与差分验证**
   - 增加 Core IR 参考解释器（独立于目标 lowering）；同一 Core IR 可由解释器、RV32 仓内解释器、x64 原生执行，对退出码/标准输出/全局初始化/内存哨兵做比较。
   - pass 级差分：固定 seed 的小语料/IR 生成和 pass 序列组合，逐 pass 对比优化前后解释执行结果；失败用例保存 seed/反例并回灌回归测试；`coregolden` 增加特性矩阵标注（整数/浮点/聚合/varargs/指针/循环/switch 等）。
2. **post-RA MachineVerifier 与 fuzz/健壮性**
   - 在现有强 verifier 上补 RA 后检查：live interval/liveness 一致性、物理寄存器类别与固定寄存器、call-clobber、stack slot 范围/对齐、frame offset、flags 隐式 def-use、ret/调用参数 ABI 约束；测试与 CI 默认 `VerifyFull`。
   - 将 Core parser、MIR parser、verifier、riscv/amd64 lowering 以及未来 RIR8 decoder 纳入 Go fuzz；要求畸形输入返回错误不 panic；增加资源上限/超时和失败清理；CI 常规执行 `go test -race`、`go vet`。
3. **ABI/对象/链接互操作测试（已完成）**
   - 与 clang/gcc 生成对象互相调用：覆盖结构体按值参数/返回、varargs、浮点/XMM、栈对齐、Win64 shadow space、全局/字符串/导入函数；不能只用 goc 自己验证自己生成的 ABI。
   - 对象/重定位/符号测试：COFF/ELF 重定位、符号修饰、常量池/数据段、分支松弛；链接后运行验证；外部工具链版本固定或标注为环境依赖，不把未固定路径当唯一门禁。
4. **工具链入口与可观测性（已完成）**
   - 统一 CLI 约定：`-target`、`-emit-ir/-emit-mir/-emit-asm/-emit-obj/-emit-bytecode`、`-verify-mir`、`-dump`、`-stats/-stats-json` 等，输出确定可复现；`mirtool`/verifier 报错带函数/块/指令索引，并预留源位置。阶段统计按 §5.3 实现。
   - RV32/RIR8 目标提供反汇编文本；PE/ELF 提供最小符号/段/重定位转储工具；golden 流程支持生成/检查/diff 输出，不只覆盖目标文件。
5. **统一测试矩阵与门禁（已完成）**
   - 增加 `tools/testmatrix`（或等价 Go 测试入口）：按 target × 测试类别 × verify level 运行单测、golden、解释器差分、ABI 互操作、体积/耗时基线；给出 Windows/Linux 双环境运行说明和 CI 命令。
   - 记录 `.text`/PE/字节码大小与编译耗时快照，失败时输出结构化摘要；RIR8 P3 接入 bytecode verifier/disassembler/VM 对拍；不要求引入完整 lit/FileCheck，简单 Go runner 即可。
6. **后置边界**
   - DWARF/CodeView、ASan/UBSan/coverage/PGO、调试器、完整 MC/反汇编器暂不阻塞；但 P1.5 的 source location/unwind 字段和 verifier 报错位置信息先保留，后续再加不重改全链路。

**P1.6 验收**：
- Core IR 参考解释器落地；x64/RV32/解释器对选定语料结果一致；至少一个 pass 的随机/批量差分回归测试可用且随机语料可复现。
- post-RA verifier 负例覆盖 live interval/寄存器类/call-clobber/栈槽/frame/flags；fuzz 用例无 panic；CI 入口执行 `go test -race`、`go vet` 和 VerifyFull。
- clang/gcc ABI 互操作测试通过（工具链可用时作为门禁）；COFF/ELF 符号/重定位/链接运行测试通过；外部工具版本要求写入文档。
- 统一 `testmatrix` 可一次跑通当前 x64/RV32 矩阵并产出大小/耗时摘要；CLI/mirtool dump、错误定位、golden 生成/检查流程可用。
- 现有 golden/benchmark 不回归；重验证/差分测试走测试/CI 开关，不显著拖慢日常编译。

### P2 — x64 MachineIR 与 win64/linux64 统一（P1.5/P1.6 基础设施收口后启动）

> **当前优先级（P2.4 为核心）**：第 4 项“迁移结构化优化与 peephole 分层”是 P2 的核心目标与收口判据；第 1/2/3/5 项是为它提供可用的 x64 MIR 表达、ABI/发射能力和对照基线，不再脱离 P2.4 单独无限扩展。`va_list` 真 24 字节/聚合 `va_arg`、外部 clang/gcc 结构体按值 ABI 等明确边界项，只有阻塞 P2.4 迁移验收或后续默认切换评估时才升级为当前任务；默认路径切换评估另行排期，不阻塞 P2.4 完成。

> **实现状态（P2 主体收口，当前核心为第 4 项 pass 迁移）**：`src/core/amd64/x64info.go` 新增 x64 目标私有 opcode（`OpX64CmpJcc` 融合 cmp+jcc 终结符、`OpX64Cmp`/`OpX64Jcc` 隐式 EFLAGS def/use、`OpX64Lea`），仅在 `amd64.newTargetInfoFor` 的 OpTable 注册（泛型表隔离）；`X64ConstraintsFor` 定义二地址、固定寄存器（div/rem→RAX/RDX 隐式 def/use、变量移位 count→RCX）、立即数宽度、`base+index*scale+disp`/RIP 相对/栈槽寻址、GPR/XMM 类、call 标记及 EFLAGS def/use 约束；`X64CallClobberRegs`/`X64StackFrameContract` 复用共享 ABI 提供 Win64/SysV64 call-clobber、16 字节栈对齐与 Win64 32 字节 shadow space。`src/core/amd64/select.go` 的 `FuseCompareBranches` 仅将同块紧邻且 cmp 结果单用的 `OpCmp+OpCondBr` 融合为 `OpX64CmpJcc`（共享 `OpCmp/OpCondBr` 条件值语义保持；未在 lowering 默认启用）；`machine` 的 CFG/verifier/liveness/CFG cleanup/prune 支持目标私有终结符的统一后继字段约定（Target/True+False/Default+Cases）。测试见 `amd64/x64info_test.go`。随后补齐 x64 MIR f32/f64 SSE2 表达：`amd64.legalizeX64Type` 接受 f32/f64（f128 明确诊断），`lower.go` 将 float 参数/值/load/store/bitcast 映射到 `FPR32`/`FPR64` vreg，新增目标私有 `OpX64FAdd/FSub/FMul/FDiv`、`OpX64FCmp`（NaN 感知私有谓词 `X64CondOeq/One/Olt/Ole/Ogt/Oge`，结果 i1）、`OpX64FExt/FTrunc`、`OpX64IntToFP/FPToInt`（含 Unsigned 标记）、`OpX64FConst` 与 XMM 约束；测试见 `amd64/float_test.go`（算术/全部 fcmp/转换/r32-f32 往返/bitcast/load-store/全局 f64）。随后扩展共享 ABI 浮点寄存器位置：`TargetABI`/`ABIConfig`/`ABIInfo` 增加 `FloatArgRegs`/`FloatReturnRegs`/`FloatArgRegsIndependent`，`lowerSignature` 按 ABI class 为浮点参数/返回分配 XMM 位置（Win64 浮点与 GP 共享位置槽：如 `(int,double,int,double,double)`→RCX/XMM1/R8/XMM3/stack+32，SysV64 独立 GP/SSE 序列：9/10 个浮点参数依次溢栈而后续整数仍用 RDX；RV32 无 float regs 保持整数寄存器/成对规则），`amd64` 增加 `RegXMM0..RegXMM15`（16..31）与 Win64/SysV64 浮点 caller/callee/clobber 列表；`amd64/abi_test.go` 覆盖浮点参数/返回位置、混合参数、溢栈与寄存器类列表。随后补齐 x64 MIR varargs lowering：允许 variadic 函数定义/调用（`Function.Variadic=true`），`OpVaStart` 降低为 `OpVaStart size=len(fixed core params)`（含隐藏 sret；MIR 约定指向 Win64 连续 home/stack 参数区首 variadic 槽），外部变参调用（含 `printf("%.2f", double)` 提升后的 F64 XMM 实参）与 `va_arg` 的 load/bitcast/float 转换均可 lower 并通过强 verifier；测试 `src/goc/x64mir_varargs_test.go` 覆盖 `mix(int,...)` 的 int/double/int* `va_arg`/`va_copy` 形态与 `printf` 变参调用（float 常量/int→double/XMM 实参）。随后按“x64 输出统一为 GAS AT&T、复用 goa 编码器”路线落地：goa 增加 `AssembleATTObject`（AT&T 源直接输出 COFF/ELF 可重定位对象，复用 `AssembleOpts` 的 `InternalSyms`/`LibSyms`）、`Assembler.AssembleATT` 与 goa 语法共用短分支松弛循环（`runRelaxLoop`，`AssembleATT` 默认开启 `autoRelax`），`.globl` 不再覆盖已有的显式入口（如 `_start`）；`amd64.EmitOptions.Syntax` 支持 `SyntaxATT`，`emit_att.go` 将当前 GPR MIR 发射结果转换为 GAS AT&T（`%`/`$` sigil、操作数反转、尺寸后缀、`movslq`/`movzbq` 等扩展、RIP/栈槽寻址、`.section`/`.globl`/`.quad`/`.byte`/`.space` 数据），并预备 XMM/SSE2 转换（`movsd/movss`、算术、`ucomisd`、`cvtsi2sd/cvtsi2ss`、`cvttsd2si/cvttss2si`、`movq/movd` GP↔XMM；`amd64/emit_att_test.go` 与 `goa/att_test.go` `TestATTSSEForms` 双端校验），并补全局对齐：goa 新增原生 `align N`、AT&T `.p2align`/`.align`/`.balign` 实际补齐（代码 0x90、数据 0、`.bss` 推进虚拟偏移），`amd64.emitGlobals` 按 `Global.Align` 输出 `align N` 且 AT&T 转 `.balign N`（`TestATTAlignPadding`、`TestEmitX64ATTGlobalAlignment`、ELF 对象 `long long` 8 字节对齐校验），并加固 `runRelaxLoop` 在填充改变布局后重新校验/提升已选短分支（`TestAutoRelaxPromotesAfterAlignmentPaddingShifts`）；全局数据改为按 `Global.Size`/`Reloc.Offset` 精确混合发射（结构体非重定位字段与指针数组 NULL 空洞保留原字节，重叠/越界重定位报错），goa `dq`/`.quad` 支持符号 +/- addend（`TestDataSymbolAddends`、`TestEmitX64GlobalsMixedRelocs`、`TestX64MIRMixedGlobalRelocsObject` 校验 ELF `.rela.data` 偏移/目标/addend）；新增 `TestABIInteropX64MIR` 将 x64 MIR AT&T 对象与 clang/gcc 对象及 CRT 链接运行，验证 Win64 栈参数、公开全局、callee-saved 与 outgoing shadow/stack 调用并纳入 testmatrix abi cell；goa AT&T 前端补 `.local` 链接属性支持（记入内部符号并复制调用方 `InternalSyms`，`TestAssembleATTELFLocalDirective` 校验 ELF 本地绑定）；修复共享 RA 的 64 位溢出：`machine.spillVReg` 按 vreg `Bits` 选择 32/64 位 spill load/store，`TestMachineRegAllocSpillWidth64` 与 `TestABIInteropX64MIR` 的 12 个同时活跃 `long long` 溢出用例验证高位不丢失；并修复溢出收敛：spill 生成的 reload/definition 临时 vreg 排除在再次 spill 候选之外（`spillExempt`），避免短生命周期条件临时量导致无限溢出，`TestMachineRegAllocSpillConvergesWithShortCondTemp` 回归，`bench/toscc/matmul.c` 可经 MIR AT&T 对象链接运行且结果与 `-core-x64` oracle 一致（退出码 `857034624`）；x64 MIR prologue 对 >=4096 字节栈帧增加逐页 guard-page 探测循环（`TestEmitX64LargeFrameStackProbe`，ABI 互操作测试覆盖 12000 字节局部数组）；外部函数 `ImportLibrary` 在 Intel/goa 方言输出 `extern Name, dll`（同名不同 DLL 冲突报错，COFF `.goc_dll` 元数据校验 `TestX64MIRIntelImportLibraryObject`），AT&T 保持 GAS 兼容并由外部工具链导入库链接（`TestABIInteropX64MIR` 覆盖 `GetCurrentProcessId`）；共享 RA 增加 `AllocateRegistersForClasses`/`VerifyRAForClasses` 多寄存器类基础（同类干涉、逐类 palette/clobber/precolor/spill hook，`TestMachineRegAllocMultipleClasses` 验证 GPR 与 FPR 独立着色），并通过 `RegAllocSpec.Classes` 支持共享物理寄存器文件的别名类（`FPR32`/`FPR64` 联合着色且彼此干涉，`TestMachineRegAllocSharedClassFile`），为 XMM 浮点 emitter 使用多类 RA 做准备；x64 MIR 标量浮点/XMM 发射落地：GPR64+FPR64/FPR32 多类 RA（XMM15 scratch Win64 保存）、XMM 参数/返回/栈参数与调用（Win64 混合槽、SysV 独立序列）、`OpX64FConst`/`FAdd/FSub/FMul/FDiv`/`FCmp`（NaN 感知谓词）/`FExt`/`FTrunc`/有符号与无符号 `IntToFP`/`FPToInt`（无符号 32/64 位转换含 2^63 偏移路径，XMM14/15 双 scratch 在 Win64 保存）、XMM Load/Store/Mv/Select/BitCast、XMM 16 字节 callee-saved 槽与 ABI-aware outgoing 栈区；新增 `TestEmitX64FloatScalar`、`TestABIInteropX64MIRFloat`（clang/gcc 双向互调）；goa 修复 `cvtsi2sd/ss`/`cvttsd2si/ss` 的 REX.W 宽度选择及 AT&T `movdqu` 纯存储方向（`TestSSEIntegerConversionWidth`、`TestATTSSEForms`）。Win64 variadic 声明/定义/调用已支持：浮点实参复制到对应 GP home 槽、prologue 保存四个 GP 参数寄存器到 caller shadow 连续区、`OpVaStart` 计算 home/stack 游标（`TestABIInteropX64MIRFloat` 覆盖 `mir_vmix` 与 `printf("%.2f\n", 3.25)`）；SysV64 variadic 声明/定义/调用已支持：`OpVaStart` 在帧内分配 24 字节标准 `va_list` 结构并写入固定参数的 `gp_offset`/`fp_offset`/`overflow_arg_area`/`reg_save_area`，prologue 保存 6 个 GP 参数寄存器并（`AL != 0` 时）保存 XMM0-7 到 176 字节保存区；coregen 在 SysV64 用 `gp_offset<48`/`fp_offset<176` 与 overflow 栈区实现 `va_arg`，`va_copy` 分配并复制 24 字节状态（聚合 `va_arg` 显式拒绝）；调用侧按浮点寄存器实参数量设置 `AL`，间接调用保守设置并用 R11 保存目标，支持把镜像 `va_list` 传给外部 gcc/clang 函数以及 MIR 调用外部变参函数（`TestX64MIRSysVVarargsInterop` 通过 clang ELF 对象、goc ELF 链接与 Unicorn/QEMU/原生运行校验）；同时修复 SysV 全 XMM caller-saved 时跨调用浮点值无可用寄存器的问题（RA 对无可用颜色的非豁免 vreg 直接强制 spill，`TestMachineRegAllocForcedSpillNoAllowedColor`），并修复 f64 phi 常量 incoming 在 phi 块内发射 `x64fconst` 导致的 phi 顺序错误（常量预置到入口 prelude，`TestX64VariadicMIRLoweringSysV` 覆盖循环内浮点 `va_arg`）。共享 `machine.CleanupSpillSlots` 扩展到 64 位 `OpLoad`/`OpStore`（覆盖 x64 GPR64/FPR64 溢出槽的重复 store 删除与 load 转发，`TestMachineCleanupSpillSlotsWidth64`）。剩余：SysV64 `va_list` 真 24 字节前端类型/聚合 `va_arg`、聚合 byval/sret，默认仍为 Intel/goa 方言以保持旧测试/peephole；`emit.AssemblyDialect` 增加 `DialectATT` 并纳入 contract 校验。测试见 `goa/att_object_test.go`（AT&T COFF/ELF 对象、短分支松弛）与 `amd64/emit_att_test.go`、`src/goc/x64_att_test.go`（x64 MIR AT&T 文本同时被 goa `AssembleATTObject`、clang 和 MinGW gcc 汇编通过，覆盖循环/分支/全局/调用）。CLI 增加 `-emit-x64-asm`、`-emit-x64-obj` 与 `-x64-syntax=att|intel`（默认 Intel，`att`/`gas`/`gnu` 切换 GAS AT&T；仅允许与 `-emit-x64-asm`/`-emit-x64-obj` 搭配，非法值/与 `-target rv32` 组合显式报错；对象输出复用 `goa.AssembleATTObject`/`AssembleObject` 并由新 `amd64.InternalSymbols` 分类内部符号；旧 `-S`/`-emit-asm` 语义不变），`src/goc/x64_att_test.go` 覆盖 CLI 双输出、goa 对象回读、AT&T ELF 内部符号与默认 Intel COFF 对象，`tools/testmatrix` smoke 增加 `smoke:x64-mir-att`/`smoke:x64-mir-obj`。**P2 收口（对照既有 `-core-x64` C 子集）**：补齐 x64 MIR 32 位值表示（shifts/trunc/参数归一化/32 位 ALU 截断与符号扩展、有符号/无符号浮点转换），修复 `f64` phi 常量顺序与 SysV 缺省可用颜色强制 spill；共享 RA 改为工作表驱动的乐观着色并对高参数调用把 spill 槽直接作为 call 操作数（emitter 负责寄存器/栈落位），并修复 goa `mov [rip+sym], r32/r16` 与 `mov r32/r16, [rip+sym]` 的宽度推断；实现 `OpX64InlineAsm`（C 变量绑定到 rsp 栈槽/rip 全局，帧内保存恢复全部 GPR，raw 文本经 goa 汇编）；新增 `-core-mir-x64` CLI 路径与 Win64 `_start` 入口 stub，`tools/coregolden -mir-x64` 在 82 个 golden 上 82/82 通过，`tools/testmatrix` 增加 `golden:core-mir-x64` cell。明确边界：SysV64 `va_list` 仍用内部指针到 24 字节标准结构的表示（`sizeof(va_list)` 与聚合 `va_arg` 未对等）、外部 clang/gcc 结构体按值 ABI 未实现（内部指针/sret ABI 的聚合复制/初始化可用），均显式诊断而非静默误编译；默认路径仍保持旧 x64 oracle，后续默认切换另行评估。

1. **x64 MachineIR 表达**
   - 在 `core/amd64` 定义 x64 OpInfo 与操作数约束：EFLAGS 隐式 def-use、`cmp+jcc` 融合为目标私有形态、二地址/固定寄存器（div/shift/call）、`base+index*scale+disp`/RIP 相对寻址、立即数宽度、GPR/XMM/栈槽寄存器类、call-clobber、Win64 shadow space/16 字节对齐。
   - 共享层继续遵守 P0 的“条件值”语义；EFLAGS 只在 x64 isel/peephole 内部出现，不反向污染 `OpCondBr`/`OpSelect`。
2. **x64 isel 与旧后端 parity 清单**
   - 从 Core IR 生成 x64 MIR，先覆盖现有 `-core-x64` 支持的 C 子集；复用 `x64Selection` 的 compare/select/直接 store 等经验；共享 pass 先只开安全项（copy prop、DCE、trivial phi、分支简化）。
   - **当前 x64 MIR 仅支持 GPR 标量子集，和旧 `-core-x64` 有明确差距**；切换默认路径前必须在 P2 显式补齐并逐项验收：
     - XMM 与 f32/f64：load/store、算术、比较、cast/int↔float、传参/返回；
     - varargs（含浮点变参寄存器保存）与 `printf("%.2f\n", 3.25)` 基线；
     - 聚合体按值传参/返回、结构体复制/初始化；
     - `long double`/binary128 等旧后端已有能力要么对等支持，要么给出与旧路径一致的明确诊断边界，不能静默拒绝旧后端可编译的合法程序；
     - 全局符号/重定位/PIC、数据段、导入库以及 COFF/ELF 符号修饰。
   - **发射策略**：x64 MIR 优先发射汇编文本给现有 `goa` 汇编/链接链路，复用已有编码器与 COFF/ELF 支持，不另写一套 x64 机器码编码器；若要改成直接对象发射，单独立项。
3. **ABI/对象格式拆分**
   - win64/sysv64 共用 x64 指令模型；COFF/ELF、符号修饰、调用/栈规则、导入库独立。
4. **迁移结构化优化与 peephole 分层（P2 核心，当前主线）**
   - 按 §5.1 执行迁移：先落共享 MIR 的 CFG/copy/栈槽清理（共享 epilogue/tail merging、copy 链/死 move、spill reload/noop store/RMW 意图），再实现 x64 目标 MIR/isel 的寻址/访存/立即数/load 扩展模式，最后收缩 x64 文本 peephole，仅保留 flags/编码/ABI 尾部规则。
   - 把现有 `coreregalloc.go` 与文本 peephole 中依赖 liveness/CFG/栈槽的 pass（死 store、栈槽复用、分支/块布局、共享 epilogue、直接立即数 store 等）迁到 MIR；每条规则用 `-core-no-peephole` 做归因，禁止在共享层解析 x64 汇编文本或假设物理寄存器。
   - **当前进度**：共享 MIR 已落地 post-RA copy/栈槽清理（`EliminateSelfMoves`/`CleanupPostRACopies`/`FoldPostRAStackReloads`/`OptimizePostRA`）及 64 位 spill slot 清理；新增共享 `FoldReturnBlocks`（不同返回值用 phi 合并到单一 shared ret 块，x64 侧按帧/调用/栈槽/Win64 XMM 成本门控启用）；x64 MIR 发射前**默认运行共享 `machine.Optimize` pre-RA 清理**（CopyPropagate/LocalCSE/FoldTrivialPhis/SimplifyBranches/ThreadBranches/DCE），随后接入 `FuseCompareBranches`（单用 compare 与紧随条件分支融合为 `OpX64CmpJcc`，直接 `cmp+jcc` 代替 `setcc/movzx/test`；同时修复 `emitJcc` 重复 `j` 前缀生成 `jjcc` 的 bug）。为使共享 copy propagation 在 x64 默认可安全运行，`OpPtrToInt`/`OpIntToPtr` 与 GEP 最终指针/地址临时值之间的类型边界改为 `OpBitCast`，不再用 `OpMv` 跨 Ptr 元数据（并新增 `TestEmitX64GEBPointerTypeBoundary`/`TestEmitX64SysVVariadic` 回归）。新增 `amd64/targetopt.go`（`x64TargetOpt`）做目标 MIR 地址/立即数折叠：单用 `addimm`/`la`/`x64lea` 折叠为 load/store 的 base+disp 或 RIP 相对 `[rip+sym+disp]` 访存操作数（`memOperand` 支持 `OpndSym`），单用 `li` 折叠为 compare/fused branch 的 RHS 立即数；emitter 对 `width<=32` 使用 32 位 cmp、可编码 imm32 直接 `cmp reg, imm`（`TestEmitX64FoldsAddressOffsetsAndCompareImmediates` 覆盖 `[rip+g+8]`、`[rip+g+4]` store 与 `cmp r32, 42`）。x64 emitter 对三地址 `OpAdd` 与 `OpAddImm` 直接选择 `lea`（避免二地址拷贝与标志写入，32 位结果按 signedness 做 movsxd/零扩展，`TestEmitX64UsesLeaForAddImmediate`），ATT 转换器扩展为完整解析 `[base+index*scale+disp]`（`TestIntelToATTSSEForms` 增加 `[r9+r10*4+8]`/`[r9+r10]`）。新增目标私有 `OpX64LeaIdx`：`x64FoldShlAdd` 将单用 `shl idx,k`（k=1..3）与紧随 `add base, scaled` 合并为 `x64leaidx dst, base, idx, 1<<k, disp`，emitter 直接发 `lea [base+idx*scale+disp]` 并按 32/64 位做符号/零扩展（`TestEmitX64FoldsScaledIndexAddress` 覆盖 `*4]` 且无 `shl`）。新增 `x64FoldStoreImm`：把单用 `li` 常量折叠为 `OpStore` 的值操作数，emitter 直接发 `mov byte/word/dword/qword [mem], imm`（8/16/32 位取低位位模式，64 位要求 imm32，`TestEmitX64FoldsStoreImmediate` 覆盖 `mov dword [rip+g], 42`）。新增 `x64FoldRedundantExtend`：通过 32 位 canonical 扩展数据流分析（参数入口归一化、算术/移位/load/trunc 生产者、mv/select/phi/imm 传播）把对已规范化 signed/unsigned i32 的 `SExt`/`ZExt`（或 64→64 no-op）改写为普通 `OpMv`，由 RA 合并/去除重复 `movsxd`（`TestX64FoldRedundantExtend` 覆盖）。共享 MIR 新增 `MergeBlocks`（单一前驱且无 phi 的块合并到前驱、后继 phi incoming 块号重定向并裁剪不可达块），以及基于支配树的 `GlobalCSE`（支配路径上的重复纯运算去重，排除 li/la/addimm 等可重物化常量/地址以免延长生命并阻断目标立即数/寻址折叠；兄弟分支不跨块合并）；两者已接入 `machine.Optimize`（`TestMachineMergeBlocksUpdatesPhi`、`TestMachineGlobalCSE`、`TestMachineGlobalCSEKeepsSiblingExpressions`）。随后新增共享 MIR `LayoutBlocks`（按无条件/条件/Switch 后继的实际 fallthrough 跳转代价贪心重排块，只在严格减少显式跳转时移动块，重映射终结符/phi 块号并保持入口首块；采用 OpBr-only 与全后继两套贪心取较优防止条件边局部最优退化；`TestMachineLayoutBlocksReducesJumps` 覆盖），也接入 `machine.Optimize`。x64 target pass 新增 `x64FoldCompareChain`：将 >=4 个共享同一比较值/成功目标的 `cmp.eq x,imm; condbr` 链折叠为分段范围检查 + 64 位 membership mask + 新私有 `OpX64BitTestBranch`（`bt mask,index; jc/jnc`），要求区间跨度≤63、常量 imm32、中间链块单前驱且 shared/fallback 无 phi，并裁剪中间块；`TestEmitX64FoldsCompareChainToBitTest` 覆盖。`x64FoldStoreImm` 同时落地（`TestEmitX64FoldsStoreImmediate`），`x64FoldMulImm` 将单用常量折叠为 `OpMul` 立即数并由 emitter 发三操作数 `imul dst,src,imm32`（32 位取低位并做 signedness 归一化，64 位要求 imm32；ATT 转换器支持 3 操作数 `imul`，`TestEmitX64FoldsMultiplyImmediate`/`TestIntelToATTSSEForms` 覆盖）。新增 `x64FoldLoadCmpBranch`：把块尾相邻的 `load.w addr; cmp cond v,other; condbr`（`v`/比较结果均单用、load 与比较宽度同为 32/64）折叠为私有终结符 `OpX64CmpLoadJcc`（`cmp other, dword/qword [addr]; jcc`）；若 load 原为左操作数则镜像条件码以保持寄存器在 x86 cmp 左侧（`TestEmitX64FoldsLoadCompareBranch` 覆盖 `cmp ..., dword [rip+g+8]`）。x64 emitter 编码尾部同时增加：`shl imm 1..3` → `lea [reg*scale]`（带 32 位 signedness 归一化）、`and 255/65535`（32 位结果）→ `movzx r32, r8/r16`、与 0 比较 → `test reg,reg`（与 `cmp reg,0` flags 等价且编码更短；`TestEmitX64ShiftLeaMaskAndZeroTest` 覆盖）。新增 `x64FoldCmpSelect`：把相邻且单用的 `cmp + OpSelect` 折叠为私有 `OpX64CmpSelect`，emitter 发 `cmp + mov/mov + cmovcc`（不物化 0/1 条件、不分支），通用 GPR `OpSelect` 发射回退也改为无分支 `test + cmovne` 路径，ATT 转换器支持带宽度后缀的 `cmovcc`（`TestEmitX64BranchlessSelect`/`TestIntelToATTSSEForms` 覆盖）。新增 x64 后 phi 局部 coalescing `x64CoalescePhiCopies`：在 phi elimination 之后、frame layout 之前，用解析 vreg 颜色的物理寄存器 liveness 判断单一定义生产者的旧物理寄存器在后续物理 phi copy 后已死亡，且中间指令不读写旧/新物理寄存器时，把生产者 vreg 的颜色直接改为 phi copy 目标寄存器并删除 copy（例如 `lea r9,[rbx+4]; ...; mov rbx,r9` 收为 `lea rbx,[rbx+4]`，以及循环计数器/指针/累加器的非邻接合并）；跳过保留固定/临时寄存器、参数 vreg、内联汇编和调用/除法等屏障，`TestX64CoalescePhiCopies`/`TestX64CoalescePhiCopiesKeepsLiveSource`/`TestX64CoalescePhiCopiesRespectsTouchedDest` 覆盖。新增 `x64FoldCallReturns`：当 `OpCall` 结果紧接着被同一 vreg 的 `OpRet` 单用返回时，把结果 vreg 的颜色直接改为 ABI 返回寄存器（GPR→RAX、FPR→XMM0），移除 emitter 在 call 后和 ret 前生成的一来一回 `mov`（`TestX64FoldCallReturns`/`TestX64FoldCallReturnsKeepsExtraUse` 覆盖）；现已扩展为 `x64FoldCallResults`：当单用 `OpCall` 结果的唯一使用就是紧邻下一条指令且该消费者不会在内部破坏返回寄存器时，也直接以 RAX/XMM0 作为结果颜色（支持 `OpAdd`/`lea` 等消费者，并允许旧颜色被消费者重定义；`TestX64FoldCallResultsIntoNextUse` 覆盖）。x64 emitter 的 `emitBinary` 增加交换律快路径：当目标寄存器只与第二源寄存器别名且助记符为可交换 ALU（add/imul/and/or/xor）时，直接发 `op dst, first`（32 位仍按 signedness 补 movsxd），不再经 scratch 保存并搬移第一源（`TestEmitX64CommutativeBinaryAliasesSecondSource` 覆盖）。`emitImmBin` 对 32 位有符号 `OpAndImm` 且掩码 bit31 为 0 的结果跳过 `movsxd`：结果必为非负 i32，32 位写入的零扩展已是规范 signed 表示（`TestEmitX64AndMaskSkipsRedundantSignExtend` 覆盖，bit31 置位时仍保留 `movsxd`）。新增 x64 安全 leaf 函数扩展 GPR 调色板：`x64LeafAllowsExtraGPR` 判定函数不含 call/div/rem/变量移位/alloca/va_start/变参/内联汇编时，`x64AllocSpecsFor` 在基础 GPR 调色板前加入 `RAX/RCX/RDX`（`x64LeafPalette`），后 phi coalescing 同步使用该调色板；leaf 函数可用满 5 个 caller-saved GPR，减少甚至消除 callee-saved 保存与帧设置（`TestX64LeafAllowsExtraGPR` 覆盖）。配套修复 `emitCmp` 原先把 `setcc` 固定写入 `AL` 会在分配 `RAX` 时破坏活跃值的问题：现在直接写目标寄存器低字节 `setcc dst8; movzx dst,dst8`（`TestEmitX64CompareUsesDestinationByte` 覆盖）。新增 `OpX64MulMem` 与目标折叠 `x64FoldLoadMul`：单用 32 位 load 若唯一消费者是同块后续 32 位 `OpMul`（中间无 store/call/栈变更/未知目标操作屏障），把 load 地址直接折入 `OpX64MulMem`，emitter 发 `imul dst, dword [addr]`（保留 32 位 signedness 的 `movsxd` 归一化，源寄存器与目标不同则先 `mov`）；低 32 位乘法只依赖内存操作数低 32 位，因此 load 的符号/零扩展无关（`TestEmitX64FoldsLoadMultiplyIntoMemoryOperand` 覆盖）。新增 `x64DropUnusedSignExtend`：在目标折叠后计算 vreg 的 “仅低 32 位需要” 数据流属性，32 位 ALU/imm/load-mul 消费者、窄 store、宽度≤32 的 compare/fused branch/cmp-select 比较操作数、以及低 32 位结果的选择/移动消费者会传播该属性，并通过 `OpMv`/`OpPhi`（含循环 phi）/`OpSelect` 值操作数/`OpX64CmpSelect` 值操作数向后传播；对满足条件且有符号 32 位生产者的 VReg 清除 Signed，使 emitter 不再生成被后续 32 位操作或窄写忽略的 `movsxd`（返回/调用/64 位使用保持规范符号扩展；`TestX64DropUnusedSignExtendBeforeLow32Consumer`/`TestX64DropUnusedSignExtendThroughPhi` 覆盖）。新增 `OpX64TailCall` 与目标折叠 `x64FoldTailCalls`：把无参、单块且函数体仅 `result = call callee(); ret result` 的内部包装函数重写为 `jmp callee` 尾调用（仅限模块内非 external、非自身、非变参/多返回目标；emitter 不生成帧/调用/收尾，直接保留调用者返回地址与栈对齐；目标私有终结符用 Target 自指满足共享 verifier 的 terminator 形状检查；`TestEmitX64FoldsWrapperTailCall` 覆盖，外部 callee 保持 `call`；`TestEmitX64CallAndShadowSpace` 改为调用后再运算以继续覆盖 shadow space）。`emitCmpSelect` 增加直接寄存器臂快路径：当 `true` 或 `false` 操作数本身是且不同于目标/scratch 的寄存器时，只把另一臂物化到目标寄存器并用该寄存器作 `cmov` 源（若直接源是 false 臂则求反条件 `x64InvertCond`），省去 scratch 保存或搬运；`TestEmitX64BranchlessSelect` 更新为验证无 scratch 的 `cmp + cmovge`。x64 leaf 调色板从全有/全无细化为按寄存器可用性计算 `x64PaletteFor`：`RAX` 仅在无 call/div/rem/alloca/va_start/变参/内联汇编时加入，`RCX` 仅在无 call/变量移位/va_start/变参/内联汇编时加入，`RDX` 仅在无 call/div/rem/va_start/变参/内联汇编时加入（`opts` 仍优先排在 callee-saved 前；post-phi coalescing 使用同一调色板；`TestX64LeafAllowsExtraGPR` 覆盖逐寄存器组合）。`x64DropUnusedSignExtend` 同步覆盖 32 位 `OpLoad`：若所有消费者仅需低 32 位（含通过 Mv/Phi/Select 传播），清除 load 的 Signed，emitter 生成更短的 32 位 `mov` 代替 `movsxd`；8/16 位有符号 load 因符号扩展会改变低 32 位模式而保持原样（`TestX64DropUnusedSignExtendFromLoad` 覆盖）。`OpLi` 与立即数装载对非负 int32 常量且目标为 legacy GPR（rax..rdi）时改用 32 位 `mov r32, imm`：零扩展后的 64 位值与原 64 位立即数完全一致且编码更短；r8-r15 保持 64 位文本形式避免 Intel/AT&T 文本增长（`TestEmitX64SmallI32ImmediateUses32BitMove` 覆盖）。尾调用纯包装函数进一步不生成只有一条 `jmp` 的函数体，而是在最终内部 callee 入口附加包装函数标签（支持别名链解析、循环/外部/签名不匹配时回退为原 jmp 包装；`TestEmitX64FoldsWrapperTailCall` 更新为验证 `main:` 与 `bench_main:` 同址符号，外部 callee 保留 call）。`emitCmpSelect` 增加立即数复用：当 false 臂为可直接使用的寄存器、true 臂立即数等于比较 RHS 立即数（且非 0、imm32 可编码、目标不与 lhs 别名）时，先把 true 臂装入目标寄存器，再用 `cmp reg, dst` 完成比较，避免 `cmp reg, imm32` 的 4 字节编码膨胀（文本长度不变；`TestEmitX64CmpSelectReusesImmediate` 覆盖）。尾调用折叠 `x64FoldTailCalls` 从零参包装扩展到单块直线型函数：当函数体最后两条为直接内部非变参调用（最多 4 个寄存器参数、非 Slot/非 Indirect、返回结果直接 `ret`）且前面的计算不含 call/terminator/alloca/va_start/phi/内联汇编、活跃 vreg 数≤4 且 VReg 总数≤5 时，保留前面的参数准备指令并把 call+ret 改写为带实参的 `OpX64TailCall`；emitter `emitTailCall` 通过并行复制把实参搬到 ABI 参数寄存器后直接 `jmp`，不生成帧/调用/收尾（函数签名/参数语义沿用调用者，变参 callee 被排除；只有无参 tailcall 才参与同址标签别名）。`x64DropUnusedSignExtend` 同时把 `OpCall`/`OpX64TailCall` 的标量≤32 位实参视为只读低 32 位（ABI 仅定义低 32 位，且本编译器被调函数 prologue 会规范化窄参数），因此递归调用前的 `addimm -1/-2` 等生产者可去掉 `movsxd`（`TestEmitX64TailCallWithArguments` 覆盖带立即数实参尾调用，`calls_input` 的 `fib` 递归调用参数与 `bench_main` 加载均因此缩短）。新增后 phi 参数协同 `x64CoalesceCallArgs`：对直接 `OpCall`/`OpX64TailCall` 的单用参数生产者（同块内、SSA 单用、旧/新寄存器在中间区间未被显式读写，且目标 ABI 参数寄存器未被其它实参占用、不在区间内被调用/除法/变量移位/alloca/浮点比较的固定 AL/CL 等隐式破坏；非尾调用还要求旧颜色在调用后死亡），把生产者 vreg 颜色直接改为 ABI 参数寄存器，从而消除参数移动；被调递归 `fib(n-1)/fib(n-2)` 的 `lea ecx,...` 与 `bench_main` 的 `mov ecx,[rip+input_n]` 即由此直接写入参数寄存器（`TestEmitX64TailCallWithArguments` 更新为验证 `mov ecx, 41`；golden `fpcmp` 暴露的 `setp cl` 隐式破坏 RCX 已纳入屏障并回归 82/82）。新增 `OpX64AddImmMask8` 与目标折叠 `x64FoldAddImmMask`：把相邻单用的 `addimm x, imm8; andimm v, 255` 折为 `(src + imm8) & 0xff`；emitter 在目标与源同色时发 `add r8b, imm8; movzx r8d, r8b`（比 32 位 `lea` 编码/文本更短），不同色时保持 `lea r32,[src+imm8]; movzx` 三地址形式；`x64DropUnusedSignExtend` 将该指令视作低 32 位消费者以继续删除上游冗余 `movsxd`（`TestEmitX64AddImmByteMask` 覆盖）。x64 emitter 增加二地址短编码路径：当 `OpAdd` 的目标与某个源寄存器别名、或 `OpAddImm` 的目标与源别名时，使用 `add dst, src` / `add dst, imm`（±1 用 `inc`/`dec`）替代 `lea`，显著缩短 Intel/AT&T 文本与对象编码；函数存在独立 `OpX64Cmp`/`OpX64Jcc`（需要跨指令保留 EFLAGS）时设置 `preserveFlags` 自动回退到不改标志的 `lea` 形式；ATT 转换器补充 `inc`/`dec` 带宽度后缀支持与回归用例，相关 emitter 测试更新为验证二地址 `add`（如 array_sum 循环内 `inc r9d`、`add rax, 4`、`add eax, r8d`）。x64 emitter 裁剪未引用基本块标签：按每个终结符实际发射的跳转引用（`OpBr` 仅目标非下一块时、`OpCondBr`/`OpX64CmpJcc`/`OpX64Jcc`/`OpX64CmpLoadJcc`/`OpX64BitTestBranch` 按 `emitJcc/emitCondBr` 的 fallthrough 分支与反转规则、`OpSwitch` 的 case 与非 fallthrough default，`OpX64TailCall` 不引用本地块）标记所需标签，仅对真正被引用的块输出 `.L..._bN` 标签；入口块与纯 fallthrough 块省略标签行，`TestEmitX64OmitsUnusedBlockLabels` 覆盖（显著缩小 AT&T 文本与对象局部符号表）。x64 编译器生成标签改为按模块内函数序号使用短前缀（块标签 `.L<fi>_bN`，`newLabel` 生成 `.L<fi>_<kind>N`），不再把完整符号名嵌入本地标签，避免重复长前缀膨胀文本与对象局部符号表；`TestEmitX64OmitsUnusedBlockLabels` 同步更新为验证 `.L0_b0:` 被省略。归因记录：`tools/testmatrix` x64-mir smoke `x64-mir-att 1814→1749→1710→1680→1606→1584→1538→1522→1397→1320→1288→1270→1144→1019→929→891→875→874→847→843→811→760→688`、`x64-mir-obj 1864→1848→1824→1808→1792→1768→1752→1640→1624→1592→1576→1560→1488→1368→1328`，RV32 asm smoke `1333→1313`、disasm `1946→1910`，共享 pass 使快照 RV32 asm 从 `13581` 降到 `13423→13395`（基线仍作为不增长上界通过 snapshot 门禁）；`bench/input` `-emit-x64-asm` 指令数 `calls_input 54→48→46→42→38→37→34→33→28→25`、`sort_input 150→136→126→117→101→100→99→97→88→84→83→76→73→72→71`、`array_sum 87→82→80→78→72→71→68→67→63→58→56→55→49→42→37→34→33→32`（动态下标测试 `addr.c` asm 45→41→38→37 行，4 比较链 `chain.c` 折叠为 `lea/cmp/ja/mov/bt/jc`）；`coregolden -mir-x64` 82/82，`src/core`/`src/goc` 全测与 `go vet`、`testmatrix smoke,snapshot,abi` 通过，x64 快照保持 `x64_text=1909 x64_file=23040`。待补的是共享 MIR 的通用 tail/branch-body merging、死 store/栈槽复用等 CFG/栈槽类清理，x64 目标 MIR/isel 的更多立即数/访存/load-use 模式迁移，以及文本 peephole 收缩与逐条 `-core-no-peephole` A/B 归因。QBE `simpl`/`gvn`/`copy` 与 LLVM EarlyCSE/MachineCopyPropagation/DSE/MachineBlockPlacement 等 pass 形状可作为后续共享 MIR 迁移参考。完成这些并通过 §5.1 第 4 步归因验收，才视为 P2.4 完成。
5. **开关与 A/B**
   - 旧 x64 路径保留为 oracle；CLI 增加 `-core-mir-x64`；对 82 个 core golden、PE/ELF 输出、`printf("%.2f\n", 3.25)`、`bench/toscc`、`bench/input` 做 A/B；`-O` 大小/速度 gating 保持一致。
   - P2.4 完成并通过 §5.1 归因验收、且第 2 项 parity 清单中阻塞默认切换的项全部通过后，才允许评估把 `-core-mir-x64` 设为默认路径；旧路径移除前至少稳定一轮。
6. **验收**：x64 MIR 路径通过全部黄金/运行测试；`.text`/PE 体积和速度不劣于旧路径验收门槛（允许阶段性指标但不得大幅回退）；旧路径移除前完成 parity 清单签字。

### P3 — RIR8/V2 字节码后端（第三后端，P0–P2 全部完成后启动；当前冻结/旁路）

接入位置：在 **Core SSA IR 之后**与原生 MachineIR 链路并列，直接进入 RIR8/V2 自己的 lowering 和 bytecode IR；不走 `core/machine` 的物理寄存器分配/帧布局/原生 ABI 和 COFF/ELF 汇编对象链路。RIR8/V2 不作为 goc 共享 IL。

> **当前排期（冻结/旁路）**：RIR8/V2 首轮实现已提前落库（`f2e666c`），但当前主线仍是 P2.4；在 P0–P2 全部完成前，P3 只保留已有实现与回归测试，不继续扩展功能、不默认接入；不需要单独 worktree 隔离，直接保留在 `main`。P3 正式续做以 P0–P2 全部完成为前提。

1. **目标边界与复用**
   - 建立 `src/core/rir8`：RIR8/V2 opcode/OpInfo/TargetInfo、bytecode IR（基本块/CFG、虚拟槽/寄存器、常量池、符号引用）、verifier、目标局部 pass 和字节码编码器。
   - 复用 Core SSA IR 的共享优化、Module Global/符号/外部函数签名模型（P0b）以及通用 CFG/Dominators/def-use 思路；字节码专用语义和优化留在 `core/rir8`，不污染 `core/machine` 和共享 pass。
   - 以后需要 64 位字节码时，把 RIR64 作为 RIR8/V2 同一 bytecode 目标家族的宽度/方言配置，而不是把字节码提升为跨 ISA 通用 IL。
2. **Core SSA IR → RIR8/V2 lowering 与类型合法化**
   - 明确 RIR8/V2 VM 的类型宽度、slot/寄存器数量、地址/索引范围、分支偏移、调用约定、栈/全局/导入函数模型；把 goc 全局/符号/常量/字符串映射到 VM 常量池和符号表。
   - 处理 >8 位值（i16/i32/i64/指针）、f32/f64、varargs、聚合体参数/返回和结构体复制：按 VM 能力表示为多字节/多槽序列或 helper 调用；超出 RIR8/V2 能力或暂不支持的特性必须明确诊断，不能静默截断。
   - 8 位操作数/偏移/槽索引约束在 lowering/合法化阶段解决，不要求 Core SSA IR 或共享 MachineIR 了解字节码宽度限制。
3. **Bytecode IR 与 verifier**
   - 在进入编码前保留可验证的 RIR8/V2 bytecode IR：显式 CFG、操作码、虚拟槽/寄存器、常量池索引、调用签名、分支目标。
   - verifier 检查操作数宽度/类型、槽/寄存器范围、栈/控制流一致性、分支目标和符号引用；提供字节码反汇编/统计输出用于调试。
4. **目标局部优化**
   - 在 RIR8/V2 bytecode IR 上实现目标专属优化：槽/局部变量压缩与复用、copy/死指令清理、常量池去重、分支偏移松弛、可合并的 superinstruction 融合等。
   - 可借用通用 CFG/DCE/copy-prop 框架，但 `OpInfo`、指令约束和 verifier 归 `core/rir8`；不把字节码指令形状塞进共享 `MachineIR` 的物理寄存器模型。
5. **字节码发射与运行对拍**
   - 输出符合 RIR8/V2 规范的 bytecode image（入口、全局/常量池、符号/导入声明、调试/反汇编可选）；CLI 提供独立迁移开关（例如 `-emit-rir8` / 目标选择参数）。
   - 用 RIR8/V2 解释器/VM 对拍 `bench/toscc` 等整数/指针语料，逐步覆盖全局/字符串/调用、合法化后的多字节整数/浮点和 varargs（按 VM 支持范围）；结果与 x64/clang 一致。
6. **验收**：选定 C 语料可经 Core SSA IR → RIR8/V2 bytecode 编译并由 VM 执行，输出与 x64 一致；bytecode verifier 全过；不支持特性有明确诊断；`src/core/rir8` 单测、反汇编/golden 测试通过；Core SSA IR/共享 MIR 无目标专用债务；记录字节码指令数/镜像大小和编译耗时。

> **实现状态（P3 首轮里程碑已完成）**：`src/core/target.go` 增加 LP64 `core.RIR8()`；`src/core/rir8` 落地 opcode/`OpTable`/`TargetInfo`、结构化 bytecode IR 与结构化 verifier、Core SSA IR lowering（整数/指针标量、GEP/load/store、全局/字符串/64 位重定位、直接调用、switch/select、phi 边并行拷贝、内部聚合 sret 路径）、目标局部优化（去 nop/跳转线程化/不可达块裁剪）、镜像编码与短/16 位分支松弛、解码、image verifier、反汇编和 VM（256×64 位 slot、staging 240–252、scratch 253–255、常量池/函数表 8 位索引、`0x10000` 起始全局布局、向下栈帧、步数/调用深度/内存/除零/trap 诊断）。新增 `src/core/cmd/rir8run` 独立运行器；`src/goc` 接入 `-target rir8` 与 `-emit-ir/-emit-mir/-emit-bytecode/-emit-disasm`，并更新 CLI 诊断测试。单测覆盖显式拒绝浮点/varargs/间接调用/inline asm/i128、隐藏/非法镜像、分支松弛与反汇编、优化幂等、宿主函数/外部全局及 VM 错误路径；对拍测试 `TestRIR8BenchmarksMatchOracles` 覆盖 `bench/input/{array_sum,calls_input,sort_input}.c` 与 `bench/toscc` 全部 12 个整数/指针语料，结果与 Core 解释器一致，三个 input bench 另与 RV32 及 Windows 下 core x64 可执行退出码一致。当前边界：浮点、varargs/`va_start`、间接调用/函数指针、inline asm、i128、超过 13 个参数/实参、超过 256 个常量池项均明确报错；尚未实现槽压缩复用（单函数超过 240 个 SSA 值会明确报错）、RIR8 libc 宿主/RIR64，以及 `testmatrix` 的 `bytecode_bytes` 快照字段仍保留 JSON `null` 占位。P2 默认 oracle、RV32 快照与旧 x64 路径保持不变。

### P4 — RV64 与 AArch64（延后启动）

- RV64：RISC-V 家族参数化 XLEN、GPR64/i64/f64、压缩指令/变长尺寸/分支松弛、与 RV32 共用 ABI/isel 框架。
- AArch64：独立指令/条件码/csel/寻址模式/ABI，共享 CFG/liveness/RA/槽复用框架，验证跨 ISA 复用边界。
- 每个目标用 QEMU/模拟器对拍；x64/RV32/RIR8/V2 回归保持；记录编译耗时和体积。

### P5 — ARM32 / Thumb（进一步延后）

- Thumb-1/Thumb-2（及必要 A32）可变长编码/块布局/分支松弛；条件执行/IT 块、桶形移位、字面量池、AAPCS32。
- i64/f64、varargs、结构体参数/返回合法化；QEMU/板级对拍。
- 只有 P3 的 RIR8/V2 后端完成并评估后才启动 P4/P5。

## 5. Pass 迁移原则

- **Core SSA IR（共享）**：GVN、GCM、use-width、load 转发、known-bits、LICM、LSR 等继续在 core，不依赖寄存器/编码细节。
- **MachineIR（共享框架）**：copy prop、CSE、DCE、trivial phi、分支/块布局、liveness/RA、栈槽复用；必须先由 verifier 保证 SSA 不变量。
- **目标相关**：flags/条件码、寻址模式选择、指令合并、目标约束、编码/松弛；通过 OpInfo 描述，不进入共享 pass 的目标判断。
- 在引入 phi 消除、ABI move、spill 多定义之前，明确切换到基于 def-use/支配的替换策略，或分阶段禁止依赖全局 `replaceReg` 的 pass。
- 不把文本 peephole 当主要优化层；最终只保留指令编码尾巴。

### 5.1 x64 汇编 peephole 的抽取分层

现状：`src/goc/corepeephole.go` 中包含大量基于汇编文本、物理寄存器和 x64 指令形状的规则。当前端到端 `.text` 结果有效，但这不等于全部收益都来自 peephole，也不能把这些规则整体翻译成 IR/MIR pass。按语义归属分四层处理，最终只保留一个薄的 x64 发射后 peephole。

| 归属 | 规则候选（现 `corepeephole.go`） | 约束 |
|---|---|---|
| **Core SSA IR** | 常量/代数化简、冗余 cast/ext 消除、GVN/CSE、load 转发、DCE、select/branch 简化 | 与 ISA 无关。SSA 中没有 `mov`；诸如 `mov A,B; op A,x; mov C,A` 在 IR 本质是 copy prop + DCE，不照搬汇编模式；已经在 core 实现的不要重复造 |
| **共享 MIR（pre/post RA）** | copy 清理：`matchCopyOpCopy`、`matchCopyUseFold`、`matchCopyDefineUseFold`、`matchDeadMov`、`matchCopyChain`、`matchDeadLea`；栈槽/访存清理：`foldStackReloads`、`matchStackNoopStore`、`matchLoadRMWStore`（先形成 load-op-store/RMW 意图）；CFG/布局：`foldSharedEpilogues`、`foldSharedBranchBodies`、`matchBranchFold`、分支反转与块布局 | 只操作 vreg/slot/OpInfo/TargetInfo，不解析汇编字符串、不出现物理寄存器名。copy/spill/栈槽清理必须在 **RA 之后**的 post-RA MIR 跑，IR/pre-RA 阶段尚无 spill；共享 epilogue/tail merging 由目标提供可共享尾段描述和成本模型；RMW 最终是否落成内存目的 ALU 由目标决定；栈槽转发必须 alias-aware，遇 volatile/atomic/inline asm/未知调用保守终止 |
| **目标 MIR / isel 模式** | 地址折叠：`matchMovAddLea`、全部 `matchGep*`、`matchStoreAddrFold`、`matchLeaStoreFold`、`matchLeaImmStoreFold`、`matchIndexedStoreFold`、`matchStoreRunFold`；立即数折叠：`matchMovImmAluFold`、`matchMovImmStoreFold`；访存/转换合并：`matchLoadUseFold`、`foldMovsxdLoad`、`matchBitcastStoreLoad`；比较链集合：`foldSharedBranchSets` | 依赖 `base+index*scale+disp`、`lea`、内存目的 ALU、imm32 编码、32 位零扩展、位测试/范围检查等目标能力与成本模型。共享 MIR 可提供规范化的地址树或扩展 load 语义，具体形态由 x64 isel/目标 peephole 选择；`foldSharedBranchSets` 的 64 位字约束和 scratch 寄存器条件由 x64 判断，也可作为 switch/if-chain 的分析结果交给目标 lowering |
| **保留在 x64 发射后 peephole** | `foldAlignPad` 的栈帧调整、`foldSetccMovzx`、`foldRedundantSelfMovs`、`foldLoadSelfMovGap`、`matchSelfMovsxByte`、`matchIncChain`/`matchIncDec`、flags liveness 相关局部规则、goa 的 rel8 短跳松弛 | 这些节省的是机器码字节数（inc/dec 短编码、32 位写零扩展、REX/disp、短跳），IR/MIR 看不到对应收益；留在编码前最后一步，规模要逐步缩小，只做标志/编码/ABI 尾部清理 |

迁移顺序与验证要求：

1. **先做共享 MIR 的 CFG/copy/栈槽清理**：优先 `foldSharedEpilogues`、`foldSharedBranchBodies`、copy 链/死 move、栈槽 reload/noop store。它们同时惠及 RV32/x64，并可能通过减少寄存器压力在 RA 前产生比晚期指令形态修补更大的收益。
2. **再做 x64 目标 MIR/isel 模式**：地址折叠、内存操作数融合、立即数折叠、load 扩展合并和比较链集合。共享 IR 不做 `lea`/x86 寻址特判；否则共享层会重新长出一批 x64 特例。
3. **最后收缩 x64 文本 peephole**：每条被删除的旧规则必须确认已有 MIR 等价实现或明确归入保留的编码尾巴；“迁移”不能变成同一规则两处重复维护。
4. **用 `-core-no-peephole` 做逐条归因**：对每条规则对比“新分层实现 + 关 peephole”与“旧路径 + 开 peephole”的 `.text`、golden 和 benchmark；若前移后总体积回退，先检查是否丢失了 RA 后信息或编码收益，再决定规则归属，不能把 x64 晚期收益当成 IR 收益。

**阶段顺序**：`Core SSA IR → MIR pre-RA（copy/CSE/DCE/访存转发/CFG 清理）→ RA/spill → MIR post-RA（copy/栈槽清理、tail merging、块布局）→ 目标 isel/peephole → 汇编文本/编码 peephole`。任何依赖 spill 槽、物理寄存器别名或编码长度的规则不得强行前移。

### 5.2 RIR8/V2 字节码后端接入原则

- **接入点**：Core SSA IR 之后、与原生 MachineIR 后端并列的独立字节码分支：`Core SSA IR → RIR8/V2 lowering/合法化 → RIR8/V2 bytecode IR → verifier/目标局部优化 → bytecode image`。
- **不复用原生机器层**：不经过物理寄存器分配、帧布局、x64/RV32 原生 ABI、COFF/ELF 汇编/对象链路；`core/rir8` 不 import `core/machine` 的物理后端代码，只复用/抽取 CFG、Dominators、def-use、verifier 框架和 Module 符号模型。
- **不作为共享 IL**：x64/RV32 等原生后端不经过 RIR8/V2；RIR64 扩展只作为同一 bytecode target 家族的宽度/方言配置。
- **共享与目标职责**：Core SSA IR 负责目标无关优化；槽压缩、常量池、分支偏移、superinstruction、字节码 verifier/OpInfo 和 8 位宽度合法化全部留在 `core/rir8`，不污染共享 pass。

### 5.3 Pass 与流水线统计指标

目的：现有 `machine.Stats` 只有 `Instrs/Phis/Blocks/VRegs/Moves`，`VRegs = len(fn.VRegs)` 是累计分配过的 ID 数（copy prop/DCE 不回收、spill 还会新增），不能代表 lowering/RA 压力；Core 层尚无统计，RV32 的 RA/槽位/帧统计藏在 `EmitModuleWithOptions` 内部。按以下分层补齐，指标用于定位问题，最终验收仍是正确性与实际 `.text`/运行结果。

> **实现状态（首轮已落地）**：Core/MIR pre-RA/RA/post-RA/phi/frame/emitter 指标、`mirtool`/`goc` 的 `-stats`/`-stats-json`/`-pass-trace`、旧 x64 peephole A/B 计数均已实现并有单测；`amd64` post-RA/frame 等 x64 MIR RA/emitter 落地后再补，RIR8 指标随 P3 补。详见 §8 第 9 条。

1. **Core SSA IR 层（轻量计数）**
   - 为 `core.Function`/`Module` 提供 `Stats`：`Blocks`（区分 total/reachable）、`Instrs`、`Phis`、`Params`、`SSADefs`（按块内指令 `Result != nil` 统计，不直接用 `len(fn.Values)`）、`Allocas`、`Calls`、`Loads`、`Stores`、`GEPs`、`Casts`、`WideDefs`（i64/f64 等需合法化的值）。
   - 统计必须覆盖所有 CFG 终结符和 phi incoming；不把 Core SSA 值叫 `VRegs`。Core 暂无共享 DefUse/liveness，先做轻量计数，`MaxLiveValues` 作为后续可选分析，不阻塞本项。
   - 在 `optimizeCoreForMIR` 外围记录阶段快照：`SROA → PromoteAllocas → Simplify → Inline → Simplify → PruneUnreachableFunctions → LayoutBlocks`；`Simplify` 内部子 pass 先整体统计，后续需要归因再加可选子 pass trace。

2. **MIR pre-RA 层**
   - 保留 `Stats.VRegs` 兼容字段并文档化为“累计分配 vreg 数”；新增 `DefinedVRegs`、`UsedVRegs`、`LiveVRegs`（基于现有 `AnalyzeDefUse`/`ComputeLiveness`）、`MaxLiveVRegs`、`MaxLiveByClass`（按 `RegClass` 分开，优先 GPR/FPR 类）、`PairDefs`（`HasDstHi` 第二输出单独计入 def/use）、`Loads`、`Stores`、`Calls`。
   - 槽位统计：`Slots`、`AllocaSlots`、`SpillSlots`（`Slot.VReg >= 0`）、`SlotBytes`，同时统计真正被 `OpndSlot` 指令引用的 `ReferencedSlots`，避免 `CleanupSpillSlots` 后仍把死槽位算进栈帧。
   - 压力统计必须正确处理 phi 边使用、`ParamSlots` 已溢出参数、`HasDstHi` 成对输出以及 post-RA 的 `OpndPhys`；`Stats()` 保持廉价，`MaxLive*` 通过独立的 `StatsWithPressure`/选项计算，避免默认编译路径增加 liveness 成本。

3. **RA / post-RA / frame 层**
   - 扩展 `RegAllocResult`：明确 `SpillRounds`（现 `Spills` 语义）、`SpilledVRegs`、按 `RegClass` 的分配/溢出统计；当前分配器一次处理一个 `spec.Class`，多寄存器类目标的统计必须按类汇总。
   - RA 后记录 `SpillStores/SpillReloads`、`RemainingSpillSlots`；`CleanupSpillSlots` 前后各取快照；phi 消除记录 `PhiMoves`、因临界边拆分新增的 `EdgeBlocks`。
   - `riscv.layoutFrame` 的 `rvFrame` 统计暴露为发射结果：`FrameBytes`、`OutgoingBytes`、`SavedRegBytes`、`SavedRegs`；提供 `EmitModuleWithStats` 或 `EmitResult`，保留现有 `EmitModule*` 签名兼容调用方。目标帧信息放在目标/发射层，不写回 `machine.Function` 的目标私有字段。

4. **Emitter 与最终产物**
   - RV32 发射统计 `AsmInstrs`、`AsmTextBytes`、prologue/epilogue 指令数；注意 `li`/`la` 是 GNU as 伪指令，文本字节数不等于最终 `.text`，精确机器码大小需在汇编/链接后统计。
   - 旧 x64 路径在 `peepholeCoreX64` 前后统计汇编指令数，并用 `-core-no-peephole` 做临时 A/B，最终 `.text`/PE 大小由对象输出统计；`amd64` MIR 目前只有 lowering，先只提供 pre-RA 指标，待 x64 RA/emitter 落地再补 post-RA/frame。
   - RIR8/V2 在 P3 接入时再定义 bytecode 专属指标：指令数、镜像字节数、常量池项/字节、最大槽位/局部区大小、verifier/VM 统计。

5. **Pass 报告与 CLI**
   - `mirtool` 增加 `-stats`、`-stats-json`、可选 `-pass-trace`；`goc` 增加统一 `-stats`/`-stats-json`，输出阶段快照和按函数/模块汇总，保留现有 `-riscv-mir-opt`/`-x64-mir-opt` 行为。
   - `machine.Optimize` 提供返回分 pass delta 的报告入口（`CopyPropagate/LocalCSE/FoldTrivialPhis/SimplifyBranches/ThreadBranches/DeadCodeElim`）；Core `Simplify` 先保持整体快照。JSON 字段命名稳定、`map[RegClass]` 按固定顺序序列化、输出可复现且统计过程不修改 IR。
   - 统计默认关闭或只走廉价路径；压力/liveness 只在 `-stats`、测试或显式选项计算。最终门禁仍以 verifier/差分测试和 `.text`/benchmark 为准，不以减少某个指标为优化目标。

**统计指标验收**：
- `core.Function.Stats`/`machine.Function.Stats` 覆盖上述字段；单测验证线性链 `MaxLive=1`、菱形/phi 边使用、跨 call 活跃、RV32 `HasDstHi` 寄存器对、spill 槽位和 `CleanupSpillSlots` 后 referenced slot 变化。
- `riscv` 能通过新 API 取得每函数 RA/phi/frame/emitter 统计且不破坏现有 `EmitModule` 调用；`mirtool -stats-json` 与 `goc -stats-json` 输出确定性可复现。
- 统计不改变优化/发射结果，默认路径性能不明显回退；Core→MIR 膨胀、`MaxLiveByClass`、spill/frame 变化能解释 `.text` 或基准变化。

## 6. 测试与验收矩阵

每个阶段必须通过：

- 包级单测：`src/core/machine`、`src/core/riscv`、`src/core/amd64`、`src/core/rir8`（P3 起）、verifier 负例、pass 回归；
- 运行时对拍：小 C 语料在 x64/RV32（后续 RIR8/V2 用 bytecode VM/解释器，P4/P5 用模拟器/QEMU/板）执行结果一致；
- RIR8/V2 专项：bytecode verifier/反汇编/golden 测试通过，VM 执行结果与 x64 一致，不支持特性明确诊断；
- 现有回归：`coregolden` 82/82，`src/goc`/`src/core`/`src/goa` 测试通过，`bench/toscc`/`bench/input` 回退需明确记录；
- 体积门槛：x64 `printf("%.2f\n", 3.25)` 等基线不回退；新后端记录 `.text`；
- peephole 归因：使用 `-core-no-peephole` 对每条迁移规则做“MIR/IR 实现关 peephole”与“旧路径开 peephole”的 `.text`/golden/benchmark 对照，确认收益来源且不重复维护；
- 多后端接口回归（P1.5）：泛型 OpTable 隔离、Target/DataLayout/ABI/Legalizer 一致性、alias/LoopInfo/PassManager 失效单测、Emitter 符号/重定位/输出契约、源位置/unwind 接口预留检查；
- 语义差分与健壮性（P1.6）：Core IR 解释器 vs x64/RV32 结果对拍、pass 级优化前后差分、随机/固定 seed 反例回灌、post-RA MachineVerifier 负例、Go fuzz 无 panic、`go test -race`/`go vet`/VerifyFull；
- ABI/对象互操作（P1.6）：与固定版本 clang/gcc 对象互调结构体/varargs/浮点/栈对齐/全局/导入函数；COFF/ELF 符号、重定位、链接后运行验证；
- 工具链可观测性（P1.6）：统一 CLI emit/dump/verify 开关、RV32/RIR8 反汇编、PE/ELF 最小转储、`tools/testmatrix` 跨 target 矩阵与大小/耗时摘要；按 §5.3 输出 Core/MIR/RA/frame 阶段统计（`-stats-json`）并验证指标单测；
- 编译耗时门槛：大函数（`vfmt`/`tf128_fmt`）不得因 MIR/verifier 超时或明显退化；
- 测试命令：`cd src/core && go test ./...`；`cd src/goc && go test -run 'TestCoreX64|TestCoreGen' .`。

## 7. 主要风险与控制

- **范围膨胀**：P4/P5 明确延后；第三后端按序为 P3 RIR8/V2，排在 x64/RV32 之后；先 RV32 小闭环 + x64 必选 MIR，再推进字节码目标；P0 拆成 P0a/P0b，不让 Module 符号模型阻塞正确性修复。
- **过度设计**：P0 只冻结最小共享接口和条件值语义，不在没有真实目标消费方时冻结完整 flags/条件码/寻址模型；目标私有细节随对应后端落地迭代。对外 API/ABI 同样暂不冻结，先以 Go 包和 CLI 迭代，避免在目标/IR 未稳定时承诺兼容性。
- **阶段顺序**：P1 达到最小整数/指针闭环检查点后，先做 **P1.5 多后端公共基础设施收口** 和 **P1.6 验证与工具链基础设施**，再推进 P2 x64 parity，避免各目标重复实现 lowering/ABI/emitter；P3 RIR8/V2 排在 P2 稳定后。
- **基础设施与验证先于多后端扩张**：P1.5/P1.6 完成前不启动 P3/RIR8 和新原生后端，P2 的 parity 扩展也以接口收口和验证门禁为前提；只允许不固化新 ABI/合法化/输出逻辑的现有缺陷修复。接口优先服务已有 RV32/x64，避免为了假想需求过度设计。
- **验证自我证明**：golden 由同一编译器生成会掩盖系统性错误。必须保留独立语义 oracle（Core IR 解释器/RV32 解释器/x64 原生）和外部 ABI oracle（clang/gcc 对象互调），用随机差分和 fuzz 补盲区；post-RA verifier/ABI 检查在测试/CI 强制开启，生产编译可关闭重验证。
- **统计指标误用**：`VRegs = len(fn.VRegs)` 是累计分配数，不能当活跃压力；必须区分 Core SSA `SSADefs`、MIR 累计/活跃 vreg、按 RegClass 的 `MaxLive`、spill/栈槽与最终 `.text`。统计只用于诊断，禁止为降低某个计数牺牲正确性或最终代码体积；压力统计默认关闭，避免污染编译耗时。
- **外部工具链不可复现**：clang/gcc/QEMU/Wine 等互操作或运行测试须固定版本与命令，缺少环境时明确 skip/标记，不把未固定路径的兄弟仓库工具链作为唯一正确性门禁。
- **字节码后端定位**：RIR8/V2 是 Core SSA IR 之后的独立 bytecode target，不提升为共享 IL，不硬塞进 `core/machine` 的物理寄存器/帧布局/原生对象链路；RIR64 仅作为 bytecode 方言配置，避免共享中端被 VM 宽度/指令语义污染。
- **双重后端维护**：x64 旧路径保留为 oracle，设迁移清单和删除条件；不同时维护多套语义不一致的选择逻辑；x64 MIR 的浮点/varargs/聚合/重定位 parity 未完成前不切默认。
- **目标特性泄漏**：共享 `machine` 通过 OpInfo/TargetInfo 查询语义；目标专用 op/约束留在 ISA 包；目标元数据显式挂在 Module/流水线上，不用 `init()` 全局注册。
- **32 位合法化**：i64/浮点/varargs 是 RV32/ARM32 最大工作量，先建合法化接口并用测试锁定；RV32 运行对拍依赖固定版本工具链/QEMU 或仓内最小模拟器，不能依赖未固定路径。
- **正确性**：先建立 SSA 单定义/支配/phi 前驱 verifier，再让任何优化 pass 依赖它；phi 支配检查按前驱边语义；每次 pass 变更配负例/回归；共享 pass 必须在 x64/RV32 两目标上验证。
- **验证开销**：全量 verifier 默认只在测试/CI/`mirtool -verify` 开启，生产路径可关闭；用 `vfmt`/`tf128_fmt` 等大函数监控编译耗时；发现不可接受退化时优化 verifier 复杂度而不是直接删检查。
- **性能/体积回退**：每项改动做旧路径/clang/gcc A/B，不以估计替代实测。
- **peephole 迁移失真**：晚期汇编 peephole 能利用 RA 后的 spill 形状和 x64 编码长度，前移可能丢失信息。共享 MIR 只接语义/CFG/栈槽类规则，目标 MIR 接寻址/imm/内存操作数模式，编码与 flags 规则留在 x64 尾部；用 `-core-no-peephole` 逐条归因，不在共享层复制汇编文本匹配。

## 8. 立即可执行的下一步

> **当前优先：P1.5 多后端公共基础设施收口 + P1.6 验证与工具链基础设施（可并行）**。P0/P1 已完成项以下保留为验收基线；P2/P3 在 P1.5/P1.6 验收后启动。

1. **P0a**：完成 `machine` CFG/Dominators/def-use + 强 `Verify`（单定义、按边语义的 phi 支配、前驱一致、OpInfo 操作数检查）；验证器在测试/CI 默认开关、生产可关闭。
2. **P0a**：补 `SimplifyBranches` 宽度和不可达块/phi 清理；switch 改为显式 `OpSwitch` 终结符并修掉 `lowerSwitch` 的 pseudo 前驱/phi 问题。
3. **P0a**：冻结最小 OpInfo/TargetInfo 接口与所有权（显式挂载、无全局注册、opcode 隔离）；统一 `OpCmp -> 条件值 -> CondBr/Select` 语义，目标 flags 融合规则留到对应原生后端（P2/P4/P5）。
4. **P0a**：增加 `src/core/cmd/mirtool` 与 verifier/pass 负例测试，确保 x64/RV32 双 MIR 通过强 verifier；同时记录大函数验证/优化耗时。
5. **P0b**：补 Module Global/符号/外部函数签名模型，随后开启外部调用签名/参数数量校验。
6. **进入 P1**：先实现 RV32 `StackSlot` + ABI + liveness/phi 消除 + 参数化 Chaitin-Briggs RA + 汇编文本发射，固定可复现的 RV32 运行验证环境；先跑通 `bench/toscc` 纯 32 位整数/指针用例。
7. **P1.5（当前优先）**：按 §4 P1.5 补齐多后端基础设施：统一 Target/DataLayout/ABI/Legalizer；清理 `machine` 泛型表中的 RISC-V 专有 opcode；抽取 AliasAnalysis/MemoryEffects、LoopInfo/分析缓存；定义 Emitter/输出契约；预留 machine 层与 source location/unwind 接口，并用 RV32 解释器、x64 golden 验证不回退。
8. **P1.6（与 P1.5 并行，当前优先）**：落地 Core IR 参考解释器与跨目标差分 runner；补 post-RA MachineVerifier、Go fuzz、`-race`/`go vet` 门禁；与 clang/gcc 对象互调测试结构体/varargs/浮点/栈对齐/重定位；统一 CLI emit/dump/verify、反汇编/转储和 `tools/testmatrix`；接入 §5.3 的 Core/MIR/RA/frame 分层统计（`mirtool`/`goc` 的 `-stats`、`-stats-json`、压力指标单测）；RIR8 在 P3 接入 bytecode verifier/反汇编/VM 对拍。
9. **统计指标实现（§5.3，首轮已落地）**：
   - 已完成：`core.Function.Stats`/`Module.Stats` 与 `optimizeCoreForMIR` 阶段快照；MIR pre-RA `Defined/Used/Live/MaxLiveByClass`、`PairDefs`、槽位/引用槽位/spill load-store 统计（`Stats` 保持廉价，压力由 `StatsWithPressure` 显式计算）；`RegAllocResult` 的 `SpillRounds/SpilledVRegs/ColoredVRegs/ParamSpills/Class`；`CleanupSpillSlots` 前后快照、phi 消除统计、`riscv.EmitModuleWithStats` 暴露 frame/emitter 统计且保留旧 `EmitModule*` 签名；`machine.OptimizeWithReport` 分 pass 记录；`mirtool`/`goc` 的 `-stats`、`-stats-json`、`-pass-trace`；旧 core x64 `EmitCoreX64WithStats`/`asmLineStats` 记录 peephole 前后汇编计数与 `-core-no-peephole` 标记。单测覆盖线性链、菱形/phi、跨 call、pair 输出、槽位清理、RV32 spill/loop 发射与统计 JSON 确定性。
   - 剩余：`amd64` MIR 目前只有 lowering，post-RA/frame/emitter 指标随 P2 x64 MIR RA/emitter 落地补；RIR8/V2 的 bytecode 指标随 P3 补；精确 `.text` 仍在对象/链接产物上统计，现有 `AsmTextBytes` 只是诊断口径。
10. **P1.5/P1.6 验收通过后**：启动 P2 x64 MIR 的 flag 融合、XMM/浮点/varargs/聚合/重定位 parity 工作，并明确“发射汇编给现有 `goa`”的边界；peephole 按 §5.1 先迁共享 MIR 的 CFG/copy/栈槽清理，再迁 x64 目标 MIR 地址/访存模式，最后用 `-core-no-peephole` 归因并收缩文本 peephole。
11. **P2 稳定后进入 P3（第三后端 RIR8/V2）**：新建 `src/core/rir8`，在 Core SSA IR 之后接独立 lowering → bytecode IR → verifier/局部优化 → bytecode image 链路；先跑通整数/指针和 >8 位类型合法化语料并用 RIR8/V2 VM 对拍 x64，再评估常量池/槽压缩/superinstruction 与后续 RIR64 方言；不经过原生 MachineIR 的物理 RA/帧布局/汇编对象层。
12. **P1.6 第 1 项（语义 oracle 与差分验证，已完成）**：新增 `src/core/interp` Core IR 参考解释器，以及 `src/goc/interp_diff_test.go`、`src/goc/interp_observe_test.go` 的退出码/标准输出/全局哨兵/外部数据符号三路对拍（Core 解释器 vs RV32 仓内解释器 vs Windows x64 原生执行）；`src/core/interp/passdiff_test.go` 固定 seed 逐 pass 差分已覆盖 i32 CFG、聚合+浮点、varargs 三类语料并支持 `testdata/diff_failures` 反例回灌；`tools/coregolden` 已接入 82 例特性矩阵标注与 `-features/-list-features/-feature`。
13. **P1.6 第 2 项（post-RA MachineVerifier 与 fuzz，已落地；flags 随 P2）**：`src/core/machine/postra.go` 新增 `VerifyRA`（vreg 类/调色板颜色、参数颜色与 `ParamSlots`、溢出参数、干涉冲突、call-live 不得用 CallerSaved）与 `VerifyPhysical`（物理目的/读操作数、只读寄存器、栈槽边界/对齐/访问宽度、alloca 槽、call/ret 操作数、禁止残留 phi）；`src/core/riscv/postra.go` 新增 `VerifyPostRA` 校验 `rvFrame`（16 字节对齐、outgoing 大小、savedRegs 以 ra 开头且均为 callee-saved、槽/保存区不重叠且不越界、alloca 偏移和参数颜色一致），已接入 `emitModule` 的 `VerifyFull`（phi 消除前 + frame layout 后）；单测覆盖正例与 live interval/寄存器类/call-clobber/栈槽/frame/参数量负例。Go fuzz 已覆盖 `machine.ParseModule`（解析-打印-回环-verify-Optimize）、`riscv`/`amd64` lowering（结构化 Core IR 字节生成）、`riscv.EmitModule` 与 `frontend.Lex/Parse`，均设输入/节点上限，畸形输入返回错误不 panic；fuzz 已发现并修复 `switch default=-1` 打印为 `default=b-1`、无操作数 `cmp` 打印越界两个问题并固化回归语料。`.github/workflows/ci.yml` 已把 `src/core` 加入 vet/单测循环，并新增 core+frontend `go test -race` 与 fuzz 3s 冒烟步骤。当前 MIR 条件值为 SSA vreg，无 EFLAGS 隐式 def-use；该检查在 P2 x64 MachineIR 落地。
14. **P1.6 第 3 项（ABI/对象/链接互操作，已完成）**：新增 `src/goc/abi_interop_test.go`，覆盖四组门禁：
   - `TestABIInteropWin64`：goc 旧默认 x64 后端 vs clang/gcc 对象双向互调；正反向覆盖 8 整数参数、int/double 混合、f32/f64 返回、`Pair`/`Small4`/`Small2`/`One`/`Big` 结构体按值传参与返回及实参修改隔离、整型/混合 varargs、外部全局与字符串直接读写、goc 回调、`-O0` frame 的 Win64 shadow space/16 字节栈对齐、`__imp_GetCurrentProcessId` DLL 导入。
   - `TestABIInteropCoreX64ScalarSubset`：`-core-x64` 后端标量/浮点/varargs/全局/字符串/回调/shadow space/栈对齐/DLL 导入子集（结构体按值留给 P2 parity）。
   - `TestCOFFObjectSymbolsRelocationsLinkRun`：clang/gcc 对象含 `static` 函数、函数指针 `.data` 重定位、`.bss` 数组、double 常量、switch、超长 COFF 符号名，经 goc 链接后运行验证。
   - `TestELFCrossObjectLinkAndRun`：goc Linux 目标 ELF64 对象与 clang `--target=x86_64-unknown-linux-gnu` 对象跨对象链接，检查定义/未定义符号与 `SHT_RELA`，用 `tools/elfcheck` 模拟执行读写跨对象全局。
   - 为通过互调补齐的生产实现：旧 x64 后端 Win64 1/2/4/8 字节 struct/union 按值走单个 GP 槽/从 RAX 返回、其余聚合体指针传参+调用方私有副本、RCX 隐藏 sret（`src/goc/codegen.go`）；公开全局以裸 C 名导出别名、仅声明 `extern` 全局不生成存储且按 C 声明宽度读写（`src/common/link/global.go`、`src/common/link/emit.go`、`src/goc/corex64.go`、`src/goc/codegen.go`）；COFF `__imp_<name>` 解析到 `IAT:<name>`（`src/gocld/coffmerge.go`）。
   - 外部工具链通过 `GOC_CLANG`/`GOC_GCC` 覆盖，未设置回退 `PATH`，缺失时跳过子测试；已验证版本 clang 23.1.4 / gcc 16.2.0（MSYS2 UCRT64），完整说明与运行命令见 `docs/toolchain.md`。当前验收：`go test ./...` 在 `src/goc`、`src/common`、`src/gocld` 全通过，相关包 `go vet ./...` 通过。第 4 项见第 15 条，下一步为第 5 项 `tools/testmatrix`。
15. **P1.6 第 4 项（统一 CLI/可观测性，已完成）**：
   - `src/goc/main.go` 增加统一目标/阶段开关：`-target win64|linux64|rv32|rir8`（含别名，顺序无关）、`-emit-ir`（Core IR）、`-emit-mir`（按目标映射 x64/riscv MIR）、`-emit-asm`（x64 `-S` 语义/RV32 asm）、`-emit-obj`（`-c` 语义）、`-emit-disasm`（RV32 反汇编文本）、`-emit-bytecode`（RIR8 保留，当前明确诊断）、`-verify-mir`（`VerifyFull`）、`-dump[=core|mir|all]`（stderr 确定性阶段快照）；旧开关保持原语义。`-target rv32` 的 `-emit-ir` 按 `core.RV32()` 布局生成，RV32 原生对象/链接与 RIR8 均返回明确诊断而非静默回退。
   - 诊断：`machine.SourceLoc{File,Line,Col}` 预留在 `Instr.Loc`（纯元数据，不影响打印/解析回环）；`riscv`/`amd64` lowering 从 `core.Instr.Line` 传播 `Loc.Line`；light/strong verifier 报错带 `func @f: bN:i` 与可选 `(file:line)`，`VerifyPhysical`/RV32 `VerifyPostRA` 的指令级报错带 `bN:i`（RA/frame 级报错带 vreg/参数/槽位/帧区域索引）；`mirtool` 新增 `-dump`（pass 前后快照到 stderr）。
   - 反汇编/转储：`src/core/riscv/disasm.go` 的 `Disassemble` 输出带 4 字节地址和标签的确定性 RV32 反汇编文本（与 CLI `-emit-disasm` 贯通）；`src/gocld/objdump.go` + `src/cmd/objdump` 提供 PE/COFF/ELF32/64 的最小段/符号/重定位转储，支持过滤和确定性输出；`tools/goldenguard` 提供文本 golden 的生成（`-update`）、检查与统一 diff（CRLF 归一化）。RIR8 反汇编与 `-emit-bytecode` 随 P3 bytecode 编码/verifier 一起落地。
   - 新增测试：`src/goc/p16_cli_test.go`（统一开关解析/顺序无关/不支持项诊断、RV32 `-emit-mir/-emit-disasm/-emit-ir` 两次运行逐字节一致）、`src/core/riscv/disasm_test.go`、`src/core/machine/source_loc_test.go`（错误含 `b0:0` 与 `(a.c:7)`）、`src/gocld/objdump_test.go`、`tools/goldenguard/main_test.go`。CI 更新 gofmt/vet/构建（`objdump`、`goldenguard`）。完整约定与命令见 `docs/cli.md`。
16. **P1.6 第 5 项（统一测试矩阵与门禁，已完成）**：
   - 新增 `tools/testmatrix`（CLI + 单测）与 `docs/testmatrix.md`：类别 `unit`（7 个模块/Cell，`src/goc` 默认快速子集、`-full` 跑全包）、`smoke`（x64 MIR/rv32 asm × `off/light/full` + `-dump=core` + RV32 反汇编）、`golden`（`tools/coregolden`，仅 Windows）、`diff`（Core 解释器 + `TestInterp|TestPassDiff`）、`abi`（clang/gcc ABI 与 COFF/ELF 互操作，工具缺失由测试 skip）、`snapshot`（`bench/input` + `bench/toscc` 15 个源文件）。
   - 快照解析：PE 用 `debug/pe` 取 `.text/.text.*/.text$*` 的 `VirtualSize` 合计并裁剪 COFF 节名空格/NUL 填充；ELF 用 `debug/elf` 取 `.text*` 的 `Size` 合计；同时记录文件大小、RV32 汇编文本大小和编译耗时（`-time-slack` 默认 0 只记录，显式 >0 才按 `baseline*slack+100ms` 门禁）。`bytecode_bytes` 在 P3 前固定 JSON `null`。
   - 基线：`tools/testmatrix/snapshots/windows-amd64.json`（`x64_target=win64`，15 例，x64 `.text` 合计 1909 B、文件 23040 B、rv32 汇编 13581 B）与 `linux-amd64.json`（`x64_target=linux64`，15 例，x64 `.text` 7912 B、文件 29167 B、rv32 汇编 13581 B；当前由 Windows 交叉编译生成，`-core-x64` 只支持 Win64，Linux64 暂用 legacy `-target linux64` ELF 口径，P2 补齐 core x64 SysV 后切换并更新基线）。`-update` 按用例名合并以保留未选中目标字段；基线 target 与当前 `-x64-target` 不一致直接报错；大小增长输出结构化 `Regression` 摘要并退出 1，基线缺失为 `missing` 提示 bootstrap 不阻塞。
   - 验证：新增 `tools/testmatrix/main_test.go`（解析规范化、COFF 填充裁剪、大小回归排序/零值跳过、耗时门禁、跨目标合并、摘要 delta、JSON 往返与 schema/坏对象拒绝）；Windows 实测 `unit` 8 pass/1 skip、`smoke` 9 pass、`golden` 82 pass（约 334s）、`diff+abi` 4 pass（约 71s）、Windows/Linux 基线 snapshot 均 `ok`；注入 `arith.x64_text_bytes` 下调用例得到 1 条回归、`fail=1`、退出码 1。
   - CI：`.github/workflows/ci.yml` gofmt 列表加入 `tools/testmatrix`；Linux 构建 `testmatrix` 并跑 `-categories smoke,snapshot`（golden 按 Windows-only 规则跳过），Windows 在模块单测之外构建并跑 `-categories smoke,snapshot` 对 PE/RV32 基线门禁。RIR8 bytecode verifier/disassembler/VM 对拍按计划随 P3 接入，P1.6 第 1–5 项至此全部收口。
17. **P1.5 第 2 项（清理共享 MachineIR 的 opcode 边界，已完成）**：
   - `src/core/machine/machine.go`：移除 `OpAddi/.../OpSltiu/OpSeqz/OpSnez/OpLb/.../OpSt`；立即数运算改为 `OpAddImm/OpAndImm/OpOrImm/OpXorImm/OpShlImm/OpShrImm/OpSarImm/OpSltImm/OpSltuImm`，内存访问统一为 `OpLoad`/`OpStore`，访问宽度（bits，8/16/32/64）存 `Instr.Width`，符号/零扩展存 `Instr.Signed`；文本打印为 `load.s32`/`load.u8`/`store.32`，`Module.String` 通过模块 `OpTable` 解析目标私有 op 名称。
   - `src/core/machine/opinfo.go` / `parse.go`：`OpTable` 增加 `LookupName`/`NameOf` 表内反向查询，泛型表不再暴露 RISC-V 助记符；新增 `ParseModuleWithTargetInfo`，显式绑定目标表解析私有 op，泛型 `ParseModule` 对 `seqz` 等私有名称报错。
   - `src/core/riscv/target.go`：`OpSeqz/OpSnez` 定义在 `machine.OpTargetBase+` 并由 `newTargetInfo()` 注册为 `riscv32` 私有 op；`LowerModuleWithOptions` 挂载该表，`FuzzEmitModuleParsed` 用显式目标表解析；`riscv/target_test.go` 覆盖泛型表隔离、私有 op 仅目标表验过、打印/解析往返与泛型解析负例。
   - 共享 pass：`cfg.go` verifier 校验 load/store 宽度；`postra.go` 按 `Instr.Width/8` 检查栈槽访问边界；`slotcleanup.go` 仅跟踪 32 位 `OpLoad/OpStore` 栈槽访问；`regalloc.go` spill/reload 发射 `Width:32` 的通用 `OpStore/OpLoad`。
   - 目标 lowering/emitter：`amd64/lower.go` 与 `riscv/lower.go`、`riscv/lower_wide.go` 全部改用通用立即数/访存 op；`riscv/asm.go` 按宽度/符号映射回 `lb/lbu/lh/lhu/lw` 与 `sb/sh/sw`，立即数 op 映射回原 RISC-V 助记符；`cmd/mirtool` 夹具改用 `OpAddImm`。
   - 验证：`cd src/core && go test ./...`、`go vet ./machine ./amd64 ./riscv ./cmd/mirtool`、`goa` 测试、`src/goc -run 'TestCoreX64|TestCoreGen|TestCoreRiscv'`、`tools/testmatrix -categories smoke,snapshot` 全部通过，Windows 快照保持 `x64_text=1909 x64_file=23040 rv32_asm=13581` 不变。
18. **P1.5 第 1 项（统一 Target/DataLayout/ABI/Legalizer，已完成）**：
   - 单一数据布局：`core.TargetInfo` 增加 `WordBits()`，`machine.TargetInfo` 的 `PointerBits()`/`WordBits()`/`DataLayout()` 从 `Layout *core.TargetInfo` 投影（`NewTargetInfoFromLayout`）；`riscv`/`amd64` 的 `LowerModuleWithOptions` 将模块 `m.Target` 挂到 `out.Info.Layout`，文本解析器仍可用旧 `NewTargetInfo(name,ptr,word)` 构造仅用于解析的合成布局。
   - 共享接口：新增 `src/core/target_lowering.go`，定义 `LegalType`/`LegalKind`、`ABIClass`、`ABILocation`、`LoweredParam`/`LoweredSignature`（含 `Locations`/`ResultLocations`/`Variadic`/`SRet`/`StackBytes`/`ShadowBytes`）、`AddressingModel`、`TargetABI`/`ABIInfo`、`TargetLowering`/`Lowering` 及 `LoweringConfig.LegalizeHook`/`ABIConfig.ClassifyHook`。`Lowering` 实现整数/指针合法化（RV32 i64→双 32 位 pair，x64 64 位 scalar）、签名合法化与寄存器/栈位置分配；浮点、聚合、聚合 byval 参数与 sret 返回均返回明确诊断（不做静默截断）。`TargetABI` 暴露 `StackAlign/WordBytes/ShadowBytes/IntArgRegs/ReturnRegs/CallerSaved/CalleeSaved/CallClobber/Addressing/ClassifyType`。
   - 目标适配：`riscv/abi.go` 定义 ILP32 ABI（a0–a7 参数、a0/a1 返回、s0–s11 被调用者保存、16 字节栈对齐、12 位立即数寻址模型）；`riscv/regs.go` 的 callee/caller 保存集合与分配器共用同一分区。`amd64/target.go` 定义 x86-64 寄存器号及 Win64/SysV64 ABI（按布局名选择参数寄存器、shadow space、caller/callee 保存与返回寄存器）；`NewTargetLowering()`/`NewTargetABI()` 两侧均导出，lowering 接受 `core.TargetLowering` 并经其 `DataLayout()` 做 GEP/alloca 尺寸计算。
   - 公共 lowering：新增 `src/core/lowering`，`LowerExternalFunction` 用合法化签名构造外部函数 vreg（含 RV32 pair 返回值/参数），`LowerGlobals` 统一按 `core.TargetInfo` 计算大小/对齐/字段偏移及编码初始化数据；删除 `src/core/riscv/globals.go` 与 `src/core/amd64/globals.go` 约 500 行重复实现。
   - 测试：`core/target_lowering_test.go`（标量/指针/pair/浮点/聚合/128 位/方法 hook/签名寄存器与栈位置/Win64 shadow space/byval+sret 诊断/参数回退）、`machine/target_layout_test.go`（布局投影与带布局目标表的解析往返）、`riscv/abi_test.go`（ILP32 ABI、pair 参数/返回、栈参数与诊断、lowering 挂载布局）、`amd64/abi_test.go`（Win64/SysV64 ABI 差异、栈/shadow 位置、诊断、布局挂载）、`lowering/lowering_test.go`（共享外部函数与全局编码）。
   - 验证：`cd src/core && go test ./...`、`go test -race ./...`、`go vet ./...`、`goa` 测试、`src/goc -run 'TestCoreX64|TestCoreGen|TestCoreRiscv'`、`tools/testmatrix -categories smoke,snapshot` 全部通过；Windows 快照保持 `x64_text=1909 x64_file=23040 rv32_asm=13581` 不变。P1.5 剩余 3–7 项。
19. **P1.5 第 3 项（Alias/Memory-effects 共享接口，已完成）**：
   - `src/core/alias/alias.go`：新增独立共享包，定义 `Object`/`Location`（Root、Offset/OffsetKnown、Size、Align、Escaped）、`AliasResult`、`Access`/`Effect`、`AliasAnalysis`/`MemoryEffects` 接口与保守 `Analyzer`。语义：distinct concrete globals/allocas/stack slots 为 `NoAlias`；同根在 offset/size 精确且对齐有效时按字节范围返回 `NoAlias`/`MustAlias`/`MayAlias`；未知 offset/size、未知对齐或非 2 次幂/未对齐访问保守 `MayAlias`；未知/逃逸指针按逃逸状态区分别名，未逃逸 alloca/private spill slot 不被未知指针或 call 触发；call/inline asm/unknown clobber 仅影响 global/escaped 对象；volatile/atomic 为 barrier（`IsBarrier`），`MayRead`/`MayClobber` 对其保守返回 true，`CanForward`/`CanEliminateStore` 拒绝 volatile/atomic。
   - `src/core/alias_analysis.go`：Core SSA 适配器，集中实现 concrete root 判别（globals、allocas、GEP 零偏移折叠、BitCast、Phi 同根合并）与 `Location`/`Effect` 构造；默认将 Core 对象标为 escaped，`memcfg` 通过流敏感 escape map 重新覆盖 alloca 的 escaped 状态，避免未经逃逸分析的 pass 误优化。
   - Core pass 迁移：`memopt.go` 删除本地 `memoryRoot/memoryRootsMayAlias`，load/store barrier、DSE 观察与 store 消除改走 `MemoryEffects`；`loadcse.go` 的 load/store 失效改走共享 `MayClobber`/`IsBarrier`；`memcfg.go` 的跨块 store 失效改走共享 `Alias`（结合 `out.escaped`），`collectAllocaRoots`/`markPtrEscape` 复用适配器 root 判别。
   - MIR 迁移：`machine/slotcleanup.go` 为 spill slot 构造共享 `StackSlotObject` 精确地址范围，冗余 store 用 `CanEliminateStore`/`Alias==MustAlias`，跨指令 load 转发用 `CanForward`，call/目标私有未知访存用 `MayClobber` 校验 private slot 不受 clobber。
   - 测试：`src/core/alias/alias_test.go` 覆盖 distinct roots、GEP/范围/对齐/溢出、未知与逃逸指针、private stack slot、volatile/atomic/call/unknown clobber、`CanForward`/`CanEliminateStore` 负例；`src/core/alias_mem_test.go` 覆盖零偏移 GEP、distinct globals、volatile barrier、call clobber、未知指针保守别名及 CFG 流敏感 escape 正例；`machine/cleanup_test.go` 覆盖 private spill slot 跨 call 转发与 escaped/non-spill slot 不转发负例。
   - 验证：`cd src/core && go test ./...`、`go test -race ./...`、`go vet ./...`、`goa` 测试、`src/goc -run 'TestCoreX64|TestCoreGen|TestCoreRiscv'`、`tools/testmatrix -categories smoke,snapshot` 全部通过；Windows 快照保持 `x64_text=1909 x64_file=23040 rv32_asm=13581` 不变。Core/MIR 当前 IR 尚无 atomic 位字段，pass 侧按 false 传入，共享接口与单测已预留 atomic 语义，待 IR 增加字段后直接接线。P1.5 剩余 4–7 项。
20. **P1.5 第 4 项（LoopInfo 与 PassManager 分析管理，已完成）**：
   - `src/core/loopinfo.go`：新增共享自然循环分析 `LoopInfo`/`Loop`/`ComputeLoopInfo(fn)`。对每条满足头部支配的回边（含自环）合并同 header 的自然循环，记录 `Header`、`BackEdges`（回边源/latch）、`Blocks`/`BlockList`（按 `Function.Blocks` 顺序）、`Predecessors`（头部的循环外前驱）、`Preheader`（仅当唯一循环外前驱以 `br` 跳到头部时设置；`condbr` 入口保持 nil）、`Parent`/`Children`/`Depth` 嵌套关系；`LoopFor(header)` 按 header 查询，`InnermostFirst()` 保持原循环 pass 的“块数升序、header 名升序”顺序。
   - 现有循环 pass 迁移：`pureloop.go` 删除本地回边/自然循环区域计算，改用 `LoopInfo.LoopFor` 与 `lp.Blocks`/`lp.BackEdges`/`lp.Preheader`；`lsr.go` 删除 `lsrLoop`/`lsrFindLoops`，改用 `InnermostFirst` + `BackEdges`/`Predecessors`（保留单 latch、前驱 `br/condbr`、latch `br` 条件）；`simplify.go` 的 `runLICM` 删除本地循环发现，改用 `Preheader`/`Blocks`。语义与旧实现一致（简单循环、嵌套循环、自环及既有 LICM/LSR/pureloop 单测均通过）。
   - `src/core/pass.go`：新增 `ChangeSet`（`ChangeNone/ChangeInstructions/ChangeCFG/ChangeFunctions/ChangeModule/ChangeAll`）、`AnalysisDeps`（`DepInstructions/DepCFG/DepFunctions/DepModule`）、`AnalysisKey`/`AnalysisManager`（按模块与函数惰性缓存、`RegisterModuleAnalysis`/`RegisterFunctionAnalysis`/`GetModule`/`GetFunction`/`LoopInfo`、`Invalidate`）。失效规则：指令变化使依赖指令的分析失效；CFG 变化按“隐含指令变化”同时失效 CFG/指令分析（如 `LoopInfo` 依赖 `DepCFG`）；函数列表/签名变化保守清除全部函数级缓存并使依赖 `DepFunctions` 的模块分析失效；模块变化只使依赖 `DepModule` 的分析失效；未实现 `ChangeAware` 的 pass 默认 `ChangeAll`，`VerifyPass` 声明 `ChangeNone`。另加 `PassContext`（`ModuleAnalysis`/`FunctionAnalysis`/`LoopInfo`）、`ContextPass`（`RunContext`）与 `PassManager` 自动缓存绑定/失效（pass 出错或后置 verifier 失败时清空缓存）。
   - 测试：`src/core/loopinfo_test.go` 覆盖简单循环、双嵌套循环（含非专用 `condbr` 前驱、父子/深度、内层优先顺序）与自环；`src/core/pass_analysis_test.go` 覆盖缓存命中、`ContextPass` 复用 `LoopInfo`、`VerifyPass` 不失效、仅指令变化保留 CFG/模块/LoopInfo、CFG 变化同时失效 CFG+指令并重算 LoopInfo、函数变化清函数缓存与函数列表分析但保留模块分析、模块变化只失效模块分析、未声明 `ChangeAware` 的 pass 清空全部缓存。
   - 验证：`cd src/core && go test ./... -count=1`、`go test -race ./... -count=1`、`go vet ./...`、`goa` 测试、`src/goc -run 'TestCoreX64|TestCoreGen|TestCoreRiscv'`、`tools/testmatrix -categories smoke,snapshot` 全部通过；Windows 快照保持 `x64_text=1909 x64_file=23040 rv32_asm=13581` 不变。P1.5 剩余 5–7 项。
21. **P1.5 第 5 项（Emitter/object 输出契约，已完成）**：
   - `src/core/emit/contract.go`：新增目标无关输出契约包。`OutputKind` 明确 `OutputAssembly`（汇编文本；最终字节偏移/分支松弛/编码交汇编器）与 `OutputObject`（可重定位对象字节 + 节/符号/重定位/常量池元数据；链接与可执行布局不在 emitter 边界内）；`Artifact` 包含 `Target`、`AssemblyDialect`、`ObjectFormat`、`Text`/`Object`、`EntrySymbol`、`Sections`、`Symbols`（Function/Object/Constant；External/Internal/Weak/Import；Entry/Runtime/AliasOf）、`Relocations`（Section/Function/Offset/Addend/Symbol/Kind/Width/PCRelative；Offset=-1 表示汇编器决定）、`Constants`、`Calls`（直接/间接、Runtime、Offset=-1）、`Branches`（`RelaxNone`/`RelaxEmitter`/`RelaxAssembler`、ShortBranches、fixups）。`Capabilities` 声明支持输出类型/方言/对象格式/常量池/运行时 helper 并预留 `SourceLocations`/`UnwindMetadata`/`Disassembler`；`ValidateRequest`、`TargetEmitter`、`Run` 在调用前检查 capability 并在返回后检查 target/output/format 与 `Artifact.Validate` 结构不变量（段/符号唯一、引用段存在、重定位边界、常量池标签唯一、call/branch 目标与入口符号有效、alias 目标存在等）。`Request` 明确输入边界：`Machine`（MachineIR；RV32 与未来 x64 MIR）或 `Core`（旧 x64 goa 链路直到 P2 parity）二选一，`TargetOptions` 留给适配器类型化选项。
   - `src/core/riscv/emit.go`：`riscv.Emitter` 适配现有 `EmitModuleWithOptions` 为 `emit.TargetEmitter`。能力：GNU asm、无内置对象输出（显式报错并指向外部 RISC-V toolchain）、无常量池（空列表）、运行时 helper 符号可见。元数据从 post-emission 模块与汇编文本生成：`.data`/`.text` 段，函数入口与 internal/external 可见性，global 符号与大小/对齐，`.data` 全局初始化 `riscv_abs32` 重定位（含 addend），MIR 代码符号引用 `riscv_asm_fixup` 与直接调用 `riscv_call`（PC-relative）重定位，直接/间接调用点与 Runtime 标记（`__goc_udivdi3`/`__goc_uremdi3` 与内嵌 softfloat 的 `.globl` helper 全部列入符号），按最终块布局过滤 fallthrough 后的 `OpBr`/`OpCondBr`/`OpSwitch` fixup（目标 `.Lfn_bN`）及 `RelaxAssembler` 策略。
   - `src/goc/emit_x64.go`：`X64Emitter` 适配现有 Core IR → x64 Intel 汇编（`EmitCoreX64WithOptions`）→ `goa` 链路为 `emit.TargetEmitter`。输入边界为 `Request.Core`（`Request.Machine` 显式报 P2 x64 MIR emitter 未实现）；能力：Intel 汇编 + COFF 对象（`goa.AssembleObject` 带 `InternalSyms`/`LibSyms`，临时目录固定 basename 保证对象头稳定）、常量池；`Request.Format` 非 COFF 显式报错。元数据：`_start` 入口（非 relocatable 或对象含 `main` 时）、函数入口/可见性、`G_<name>` 全局（scalar/pointer 为 8 字节 `.data` 槽；零聚合/数组 `bss` 否则 `data`）与公开 C 名 alias、import 符号（含 `extern` 行如 `ExitProcess`）、`.rdata` 常量池（`__goc_f64_*`/`__goc_f32_*`/`__goc_vec_*` 的 `db` 字节）、数据 `dq` 指针 `x64_abs64`、`call` 的 `x64_rel32` 调用重定位/调用点（寄存器/内存间接调用标记 `Indirect`）、`jcc/jmp` 分支 fixup、`RelaxAssembler` + `ShortBranches=true`（goa autoRelax rel8→rel32）。
   - 测试：`src/core/emit/contract_test.go` 覆盖有效 assembly/object artifact、27 类结构校验负例、capability 支持矩阵、`Run` 在 capability/请求/目标/输出/格式/无效 artifact 失败时不调用或拒绝、目标错误传播与别名前向引用；`src/core/riscv/emit_contract_test.go` 验证 RV32 汇编契约全量元数据（internal helper、`.data` reloc、call/fixup、global 符号、无常量池）与限制（Core 输入/对象输出/TargetOptions 显式错误）及 64 位除法 runtime helper 符号/调用/重定位；`src/goc/emit_x64_test.go` 验证 x64 汇编/COFF 对象双边界、`_start`/`main`/internal helper/global alias/import、`.rdata` 常量池、数据/调用重定位、分支 fixup 与限制（MachineIR/ELF64/非法选项显式错误）。
   - 验证：`cd src/core && go test ./...`、`go vet ./...`、`cd src/goc && go test .`（含新契约测试）、`cd tools && go test ./rv32qemu ./testmatrix`、`testmatrix -categories smoke,snapshot`、`coregolden` 82/82、x64 `-core-x64` `printf("%.2f")` `.text` 保持 `0x41e6`；旧生产发射路径字节不变。P1.5 剩余 6–7 项。
22. **P1.5 第 6 项（Machine 层接口预留，已完成）**：
   - `src/core/machine/ra_hooks.go`：新增 `SpillCostFunc`、`SpillSlotSpec`/`SpillSlotHook`、预留 `LiveRange`/`LiveInterval`、`CoalescingPolicy`、`RematerializationHook`、`ShrinkWrapPolicy`。
   - `src/core/machine/regalloc.go`：`RegAllocSpec` 增加 `CallClobber`（与旧 `CallerSaved` 并集，向后兼容）、`Precolored map[int]int`（校验 vreg/class/palette/预溢出冲突；固定寄存器不受邻居抢色、不参与溢出；两个相互干涉 vreg 固定同色、跨 call 使用 caller-saved 固定寄存器、非调色板固定寄存器均显式报错）、`SpillCost`（由 hook 返回每个 vreg 的代价，负值报错）、`SpillSlot`（返回 spill 槽 Size/Align，Size<4 或非 2 次幂 Align 报错）；预留 `Coalescing`/`Rematerializer`/`ShrinkWrap` 字段（当前存储但不调用）。`colorGraph` 初始化 precolored 颜色并排除固定邻居颜色，空缺色/无候选时给出明确错误；`riscv/regs.go` 改用 `CallClobber`。
   - `src/core/machine/postra.go`：`VerifyRA` 校验 precolored 颜色一致性/调色板/class，并按 `CallClobber ∪ CallerSaved` 检查跨 call 着色。
   - 测试：`src/core/machine/ra_hooks_test.go` 覆盖 precolored 取色/干涉冲突/call-live caller-saved 拒绝/非调色板拒绝/VerifyRA 负例、CallClobber/CallerSaved/并集语义、spill 代价 hook 选择顺序与负值拒绝、spill 槽 hook 尺寸/对齐与非法对齐拒绝、预留 hook 接受。
23. **P1.5 第 7 项（调试/EH/IPA 边界预留，已完成）**：
   - Source location：`frontend.FuncDecl.Line`（parser 设置）、`core.Function.Line`（coregen 定义/原型均复制）、`machine.Function.Loc`（riscv/amd64 lowering 从 `core.Function.Line` 填入）；`machine.Instr.Loc` 指令级位置沿用并将 `curLine` 复制到每条指令。
   - Unwind：新增 `src/core/machine/unwind.go`（`UnwindRuleKind`、`UnwindRule`、`UnwindInfo.Validate`、`UnwindFDE`/`UnwindTable`）；`machine.Function.Unwind *UnwindInfo` 并在 `verifyLight` 中校验（非法 CFA/对齐/重复规则报错）；RV32 发射器在 frame layout 后填充 `rvUnwindInfo`（CFA=`sp+frame.size`，ra/callee-saved 的 CFA-relative 规则），暂不输出 CFI/eh_frame/pdata 段。
   - IPA/内联边界：`core.Function.NoInline` 供 `InlineSimpleCalls` 跳过简单函数（克隆保留 Line），既有 `PruneUnreachableFunctions` 的 main/exit/函数地址可达传播与 inline asm 保守策略保留；调用图/全局 DCE 留待后续。新增 `core/inline_attrs_test.go`、`machine/unwind_test.go`、`riscv/unwind_test.go`、`src/goc/function_line_test.go` 与文档 `docs/debug-unwind.md`。P1.5 第 1–7 项全部完成。
