# 小 LLVM：新的 64 位优先 typed SSA 核心计划

> 文档说明：本文兼作设计与进展日志，后续章节按时间顺序追加，其中的基准数字是当时快照；当前基线以本节和 `bench/*/README.md` 为准。

## 当前状态快照（截至 95b1ef5）

- 默认后端：仍为旧原生后端（oracle）；新路径通过 `-core-x64` / `-emit-core-ir` 使用。
- core-x64 可用范围：Windows x64，PE 可执行与 COFF 对象；前端 goclib 可达闭包、多对象库符号去重、黄金用例、VLA、`_BitInt` 已接入。
- 黄金用例：`tools/coregolden` 82/82 通过（输出逐字节一致、退出码正确）；旧原生路径 82 例 × `-O0/-O1/-Os` 246/246 通过；全部 Go 模块测试与 `go vet` 通过。
- M2 状态：Win64/PE/COFF 子集基本完成；尚未达到“默认切换到新核心”的退出标准；Linux SysV/ELF64、Linux x87 long double、完整链接期按需抽取尚未实现。
- M3（toscc/RV32/Thumb）：只有 `goc/core` 共享 IR 与 TargetInfo 骨架，后端迁移未开始。
- 当前 benchmark 基线（详见 `bench/toscc/README.md`、`bench/input/README.md`）：
  - toscc 12 例 `.text` 总计 core 1620 B vs clang `-Os` 2720 B（core 小 40.4%，12/12 更小；sieve 因 SSE2 向量化为 277 B）。
  - input 3 例 `.text` clang/core：array_sum 160/450 B、sort_input 608/274 B、calls_input 128/125 B；速度 clang/core 为 186/88 ms、162/186 ms、240/370 ms（core/clang 0.47x/1.15x/1.54x）。
- 当前主要遗留风险：
  1. 大函数体积：本轮把 regalloc 改为全 SSA 值 bitset 图着色（取消 600 值热点预算）、peephole 改为全函数 liveness 驱动的多轮 fixpoint（取消 >500 行局部规则限制），补齐 XMM 直接着色、XMM↔GPR 位转换、浮点常量池、帧槽按访问密度排序、CFG 逃逸状态/load CSE，以及 goa 自动局部短跳松弛（rel8）和一批发射层 peephole。`printf("%.2f")` 的 PE 从 30,720 B 降到 19,968 B（`.text` 18,850 B），已小于 clang `-Oz` 基线 23,040 B（`.text` 11,168 B，约为 clang 的 1.69×）；剩余大函数（`vfmt`、`tf128_fmt`、`double_to_hex` 等）仍有继续压缩空间，后续候选包括 CFG 块布局 chain-cover、常量池/大整数和分支表优化，同时需关注大函数编译耗时。
  2. 黄金用例未覆盖的语义 bug（如刚修复的指针 `++/--` 步长）说明需要更多差分/随机测试再切默认后端。
  3. 对象模式链接已在 `gocld` 实现链接期函数级 `.text` GC（`ef883b8`）、重复库代码删除与 `.rdata/.data` 顶层数据块回收（`e59434a`）；并修复了内联汇编局部标签被误当作函数起点导致函数尾部被 GC 的问题（`ab7f138`）。`-c` 对象内部仍保留完整 goclib 副本，COMDAT/函数分段对象格式、库归档按需抽取仍未实现。

目标：给 goc 做一个**范围小、纯 Go、自包含**的机器无关中端，替代已经接近天花板的
x86 指令级优化路径；后续让 TinyOS 的 toscc（RV32/Thumb）和 goc（x86-64）共用同一套
IR、优化 pass 和 legalization 框架，但**不**复刻完整 LLVM IR，也不依赖 libLLVM。

## 1. 定位与边界

“小 LLVM” = typed virtual-register SSA + CFG/PHI + 机器无关优化 pass + TargetInfo/
DataLayout + Legalization/ABI lowering + 可插拔后端。不是：

- 不兼容完整 LLVM IR（不支持 vector/SIMD、异常、协程、GC、debug metadata、复杂
  attributes/intrinsics、poison/undef/freeze 体系）
- 不要求短期达到 LLVM O2/O3；目标是比当前 goc 指令流优化明显更强、可持续演进
- 不把物理寄存器写进 IR；保留寄存器 SSA（虚拟寄存器 SSA），物理寄存器只在分配阶段出现

## 2. 分层

```text
C AST (goc/frontend)
  -> 新核心 IR (goc/core): typed virtual-register SSA
  -> 机器无关 pass (verify, constfold, copyprop, DCE, CSE, load/store forwarding,
                    SROA, inline, LICM, LSR, knownbits, switch/select)
  -> TargetInfo + Legalization + ABI lowering
  -> register allocation (按目标寄存器类)
  -> instruction selection / emission
       goc    -> x86-64 (Win64 / SysV, COFF / ELF64)
       toscc  -> RV32 / Thumb-2 / Thumb-1 (TinyOS LZ4TOS)
```

## 3. M0（当前落地）：核心骨架

新模块 `src/core`（module `goc/core`，零外部依赖）：

- `type.go`：类型系统（i1/i8/i16/i32/i64、指针、f32/f64、数组、结构体、函数），
  结构等价比较和打印。
- `target.go`：`TargetInfo`/DataLayout（x86_64-windows、x86_64-linux、rv32、arm32），
  指针宽度、C 类型宽度、对齐和结构体布局；目标合法整数宽度表。
- `ir.go`：`Module`/`Global`/`Function`/`Block`/`Value`/`Instr`；虚拟寄存器 SSA，
  常量/参数/全局值，算术/比较/转换/内存/GEP/PHI/调用/分支/switch/select/ret。
- `builder.go`：无 panic 的构造入口（错误留给 verifier），便于测试和后续前端 adapter。
- `print.go`：稳定的文本 dump（`-emit-ir` 的基础）。
- `dom.go`：CFG、前驱/后继、dominator 集。
- `verify.go`：结构、类型、SSA 定值/支配、PHI 入边、终结符、调用/分支目标等验证。
- `pass.go`：最小 Pass/PassManager 接口（先带 VerifyPass）。
- 单测：布局、builder、打印 golden、合法/非法 IR 验证。

退出标准：`cd src/core && go test ./...` 通过；核心无外部依赖；能验证后续前端 lowering
生成的 IR。

## 4. M1：goc AST -> 新 IR

- 在 `src/goc` 增加 `coregen`：只覆盖整数/指针/控制流/内存/函数调用，保留 goc
  现有前端语义和 goclib 注入。
- 新旧路径并存：新路径先通过测试/内部 flag/独立命令输出 `.s`/`.o`，旧 goc 后端作为
  differential oracle。
- 目标：goc 示例与测试中整数/控制流/指针/结构体子集能由新 IR 生成 x64 代码。
- 退出标准：新旧 goc 对固定语料输出一致；IR verifier 无错误；不改变默认 goc 行为。

## 5. M2：x86-64 后端与完整 goc 语义

- 从 IR 生成 x86-64，覆盖 Win64/SysV ABI、栈帧/callee-save、全局/重定位、
  结构体参数/返回、varargs、f32/f64、long double（按 goc 语义）、`_BitInt`、atomics/TLS、
  PE/ELF64 对象与 gocld/goa/goclib 现有链接路径。
- 建立 goc 全量测试、示例和 gocl/LLVM 差分对照。
- 退出标准：goc 默认路径可切到新核心，旧后端可回退一个版本。
- 当前落地状态：Win64/PE/COFF 子集已通过黄金 82/82；默认切换、SysV/ELF64 与 Linux long double 尚未完成（见开头“当前状态快照”）。

## 6. M3：toscc / RV32 / Thumb 接入同一核心

- toscc 使用 `goc/core` IR；保留 TinyOS 预处理、汇编器/链接器/LZ4TOS 发射。
- Legalization：RV32/Thumb 合法宽度 i32；i64 拆成两个 i32 vreg；i64 乘除/移位/
  helper 展开；f32/f64 先软浮点；ABI 参数/返回在 legalization 处理。
- 保留 toscc 现有 RV32/Thumb 后端发射能力，逐步迁移到新 IR。
- 退出标准：toscc `go test ./...`、`scripts/toscc-regress.py` 全部通过；TinyOS 板级
  链路不回归。

## 7. M4：优化 pass 与性能迭代

- 基础：CFG simplify、常量折叠、copy prop、DCE、ICmp/Select/Switch 折叠。
- 内存与聚合：CSE、load/store forwarding、DSE（保守 alias）、SROA。
- 过程/循环：内联、循环信息、LICM、归纳变量/LSR、已知位、强度削减。
- 每个 pass：可开关、有单测、有 IR/行为/性能回归；先正确再速度。
- 以 goc 回归、CoreMark/bench 和 toscc TinyOS 程序为基准逐步调优。

## 8. 32/64 位与 C 类型规则

- IR 不写死机器字长；指针宽度、对齐、合法整数宽度由 `TargetInfo` 提供。
- C 类型布局由前端查 `TargetInfo`：Windows x64 `long=32`、Linux x64 `long=64`、
  RV32/ARM32 `long=32`；IR 中统一用显式位宽（`i32`/`i64`）和显式转换。
- 32 位目标上的 i64 在进入寄存器分配前拆成两个 i32 vreg；64 位目标上原生 i64。
- 不接受“两个 IR”或“每个 pass 里写两套 32/64 分支”；只按 value bitwidth/type 驱动。

## 进展记录

- **M0 已完成（提交 196cde1）**：`src/core` 模块、类型系统、TargetInfo/DataLayout、
  typed SSA IR、builder、printer、CFG/dominator、verifier、GEP、PassManager 和测试。
  `cd src/core && go test ./...` 通过。
- **M1 初始子集已完成**：`src/goc/coregen*.go` 把 goc 前端 AST 降到 `goc/core` IR，
  当前支持：
  - 整数（KInt/KBool）与指针、局部/全局变量、局部数组、alloca/load/store/GEP
  - 算术/位运算/比较/逻辑短路/三目/复合赋值/自增自减/显式 cast
  - if/switch/while/for/do-while、break/continue、return、直接函数调用（含递归）
  - 外部函数原型自动转为 core `declare func`
  - `GenCoreModule(prog, linux)` + `goc -emit-core-ir`（/`--emit-core-ir`）文本输出
  - 明确拒绝：Linux x86-64 的 long double（需 x87 后端）等未列出的特性
    （goto/label、varargs/stdarg、聚合可变实参、内联汇编、基础 struct/union
    （含 bit-field）、窄/宽字符串、float/double、外部 DLL 聚合按值 ABI、
    导入 DLL 聚合/变参聚合函数地址与 Windows MSVC 语义的 long double 已支持）
  - `src/goc/coregen_test.go` 覆盖简单调用/if、循环/数组/指针、globals/外部声明/
    递归、逻辑短路/三目、零初始化指针，并验证旧 goc 路径仍可工作。
- **M1 之后的下一步**：把 `coregen` 接入新的 x64 后端（M2），在此之前可先扩展
  mem2reg / IR 文本/打印测试和数组初始化器支持；旧 goc 继续作为回归 oracle。

## M2 初始切片进展

- `src/goc/corex64.go`：从 core IR 生成 Win64 x86-64 Intel 语法汇编（goa 可直接汇编为 PE）。
  - SSA 值/参数经图着色寄存器分配优先使用 Win64 非易失寄存器，未着色值溢出到栈槽；
    phi 在分支边上做并行拷贝（寄存器/栈槽混合目标，带循环 temp 破环）；含内联汇编
    的函数禁用分配以保持变量栈绑定
  - 支持 M1 coregen 的整数/指针/数组/控制流/递归/直接调用/全局标量
  - Win64 ABI 入口 `_start`（ExitProcess）、前 4 个参数走寄存器、其余走栈参数、16 字节栈对齐
  - 支持 `-c` 生成可重定位 COFF 对象和函数指针/间接调用；暂限：仅
    `x86_64-windows`，可执行模式的外部调用需在原型上给出 DLL
- CLI：`goc -core-x64 -o app.exe prog.c` 走新核心 + 新 x64 后端；
  `goc -emit-core-ir prog.c` 输出文本 IR。
- 测试：`corex64_test.go` 汇编并运行生成 PE，覆盖 if/call、循环/数组/指针、
  globals/递归、逻辑短路/三目、for/while/do/break/continue，并在 Windows 上与旧 goc
  可执行文件退出码差分对比；无 DLL 的外部调用按预期拒绝。所有 `src/goc` 测试保持通过。

## M2 优化切片：mem2reg

- `src/core/mem2reg.go`：第一个核心优化 pass `PromoteAllocas`。
  - 将地址未逃逸的标量/指针 `alloca` 提升为 SSA 值，在迭代支配边界插入 PHI，
    删除对应的 load/store/alloca；数组、volatile 访问、GEP/传参/phi 等逃逸地址保留在内存。
  - 重命名沿支配树进行，PHI 入边与并行拷贝按确定性顺序生成；无效输入在入口/出口
    `Verify` 中拒绝。入口前无写入路径的局部值使用确定性零初值（C 未初始化读为 UB）。
- `src/core/dom.go`：新增 `DominanceFrontiers`。
- `src/goc/corex64.go`：`EmitCoreX64` 在降级前运行 `PromoteAllocas`，后端直接消费 SSA PHI；
  该 pass 可重复运行（幂等）。
- 测试：`src/core/mem2reg_test.go` 覆盖支配边界、菱形分支 PHI、循环双 PHI、逃逸/数组
  保留、纯死存储删除与非法模块拒绝；`corex64_test.go` 校验后端确实消除了标量 alloca。

## M2 语义切片：switch

- `src/goc/coregen_stmt.go`：把 C `switch` 降为 core `OpSwitch` + 每个 case/default 一个
  源顺序基本块；保留 C 的 fallthrough 语义，`break` 跳到 switch 退出块，`continue`
  跳到最近的外层循环；无路径到达的 exit 块会被删除，避免不可达块。
- switch 控制表达式按 C 整数提升（bool/char/short -> `i32`）；case 常量按操作数类型
  规范化（有符号符号扩展、无符号零扩展），避免 32/8/16 位负数/无符号 case 比较错位。
- `src/goc/corex64.go`：`OpSwitch` 比较前把操作数和 case 常量规范化到 64 位寄存器
  表示，继续在 case 边拷贝 PHI。
- 测试：`coregen_test.go` / `corex64_test.go` 覆盖 case/default、负 case、fallthrough、
  default 在 case 前、switch 内 continue 外层循环、无 default 退出，并与旧 goc 差分。

## M2 存储期切片：static 局部变量

- `src/goc/coregen_stmt.go` / `coregen.go`：函数内 `static` 变量提升为模块级 core
  Global（唯一生成名 `__goc_static_<seq>_<name>`，不会进入源码全局命名空间）。
  - 支持标量/指针常量初始化（复用 `constInit`，含单元素标量花括号）
  - 支持零初始化数组合成对象（无初始化器或 `{}`），持久化跨调用状态
  - 非空 static 数组初始化器仍明确报不支持；不静默误编译
- 测试：`coregen_test.go` 校验生成 Global 名称/初值/零初始化数组及非空数组拒绝；
  `corex64_test.go` 验证标量计数、同名 static 在不同函数中互不干扰、静态数组跨调用
  持久化，并与旧 goc 差分。

## M2 数据切片：数组花括号初始化器

- 局部数组：`emitArrayBraceInit` 先递归把每个标量叶子（含嵌套数组）清零，再按源顺序
  写入显式元素；支持 `int a[5] = {1,2,3}`、`int b[] = {...}`（前端已推断长度）、
  嵌套 `{{...},{...}}` 和 `[i] =` 指定初始化；支持标量 `{x}` 与 C23 `{}` 零初始化。
- 全局/static 数组：`core.Global` 新增 `InitElems []*Value`（行主序平坦叶子，`nil`
  表示零），`core.ArrayLeafTypes` 提供叶子类型；`constArrayBraceInit` 折叠常量
  （支持嵌套/指定初始化），零初始化数组仍进入 `.bss`。
- x64 后端：带初值数组按目标布局以 `db` 字节序列写入 `.data`；标量全局仍用 `dq`。
- 前端 `coregen` 明确拒绝非恒定 static/global 初始化器（窄/宽字符串见后续章节）。
- 测试：`core_test.go` 覆盖 `ArrayLeafTypes`、平坦初值打印/验证/错误；`coregen_test.go`
  覆盖局部/全局/static/嵌套/指定/零初始化与拒绝用例；`corex64_test.go` 运行生成 PE
  验证局部、全局、static 数组初始化，并与旧 goc 差分。

## M2 Windows PE 加固：Win64 ABI 与 DLL 导入

- 参数超过 4 个：`emitCall` 在 32 字节 shadow space 之上按 `[rsp+32+8*(i-4)]`
  放置额外参数，并把调用区大小向上取整到 16 字节保持栈对齐；被调函数序言按
  `[rbp+48+8*(i-4)]` 读取第 5 个及之后的参数。覆盖 7 参数直接调用和转发调用。
- 外部 DLL 调用：`core.Function.ImportLibrary` 携带原型的链接提示（如 `, kernel32`），
  `coregen` 从 `FuncDecl.DLL` 复制；x64 后端生成 `extern Name, dll` 并允许直接
  `call`（goa 转为 IAT 调用）。无 DLL 的外部调用明确报错。测试通过 kernel32
  `GetCurrentProcessId` 实际运行并与旧 goc 差分。
- core `verify` 拒绝在已定义函数上设置导入库；printer 输出 `import "dll"`。

## M2 Windows PE 对象文件：`-c` COFF

- `CoreX64Options{Relocatable:true}` / `EmitCoreX64WithOptions`：对象模式不生成
  `_start`/`ExitProcess` 入口，跨单元未声明 DLL 的原型输出裸 `extern name`，
  带 DLL 提示的原型仍输出 `extern name, dll` 供 goa 记录导入。
- CLI：`goc -core-x64 -c -o foo.o foo.c` 通过 `goa.AssembleObject` 写 COFF；
  `goc main.o add.o -o app.exe` 由既有 gocld 链接并选择 `main` 为入口。
- 多单元符号隔离：`GenCoreModuleUnit(prog, linux, unit)` 给文件内 static 函数、
  file-scope static 全局和函数内 static 变量加单元前缀，避免不同 `.o` 的私有符号
  冲突；CLI 自动从源文件名取 unit。
- 测试：核心对象单元（main + add/global）和 Win32 导入对象通过 gocld 实际链接并运行；
  多单元含同名 static 局部/全局/函数验证互不干扰；裸 extern 对象引用可链接到另一单元。

## M2 函数指针与间接调用

- core IR：新增 `ValueKind VFunc` + `Value.Func` 与 `Builder.FuncAddr`；`VFunc` 类型为
  `*func`，验证器检查函数属于本模块且地址类型匹配。printer 以 `@func` 输出。
- x64：`VFunc` 通过 `lea reg, [rip+func]` 取地址；`OpCall.Indirect` 先把目标装入
  `r10`，再按 Win64 规则装载参数，最后 `call r10`（支持超过 4 个参数）。
  对象模式下裸跨单元函数地址允许由链接器重定位；外部 DLL 函数取地址走运行期
  IAT 读取 / 全局 IAT thunk（见下文）。
- coregen：函数标识符/`&func` 求值为函数指针；`*fp` 作为函数指示符不再错误 load；
  `fp(args)`、`(*fp)(args)`、函数指针参数/返回值、全局/局部函数指针变量、函数指针
  数组初始化都通过 `Builder.CallIndirect` 降低；变量会按 C 语义遮蔽同名函数。
- 取外部 DLL 函数地址：运行期通过 `mov reg, [rip+IAT:name]`，全局/static 数据初值
  通过 IAT thunk 支持（见下一节），PE 与 COFF 对象路径均可。
- 测试：core IR 验证/打印；coregen IR 检查；x64 实际运行 `fp`/`*fp`/函数指针参数、
  函数指针数组、全局函数指针、6 参数间接调用；多单元 COFF 对象用外部函数地址
  跨单元链接，并与旧 goc 差分。

## M2 Windows PE 数据重定位：函数指针常量

- `goa` 的 `dq` 现在与 AT&T `.quad` 一样支持符号操作数：保留 8 字节并记录
  `absolute+wide+virtual` 修正；PE 可执行文件解析为 `ImageBase+RVA`，COFF 对象记录
  `IMAGE_REL_AMD64_ADDR64` 供链接器跨单元重定位。整数/浮点 `dq` 语义不变。
- core IR：`Global.Init` 允许 `VFunc`；验证器检查函数属于本模块且地址类型匹配；
  printer 输出 `global @gp : *(...) -> ... = @add`。
- `coregen.constInit`：支持函数设计符、`&func`（以及外层 cast）作为函数指针常量初值，
  全局/static 标量以及全局/static 函数指针数组都可初始化；非函数指针目标仍拒绝。
- x64 `emitGlobals`：标量函数指针初值生成 `dq func`；数组叶子按类型混合生成 `db`
  字节和 `dq func` 符号，支持全部或部分初始化、嵌套数组和指定初始化。
- 测试：全局/static 函数指针和函数指针数组初始化实际运行；多单元 COFF 对象中
  `unitB` 的全局函数指针指向 `unitA` 定义函数，经 ADDR64 重定位链接并运行。

## M2 Windows PE 加固：IAT 取地址与 COFF 内部链接

- 外部 DLL 函数地址：x64 `VFunc` 在函数带 `ImportLibrary` 时生成
  `mov reg, [rip+IAT:name]`，经 goa/gocld 解析到导入地址表槽；实际运行
  `int (*fp)(void) = GetCurrentProcessId; fp()` 在 PE 可执行和 COFF 对象链接路径均通过。
- core `Global`/`Function` 新增通用 `Internal bool`；`Module.InternalSymbols` 返回语义
  名称。coregen 将 C 的 static 函数、file-scope static 全局和函数内 static 变量标为
  Internal；x64 后端提供 `CoreX64InternalSymbols`（映射到实际汇编标签），CLI 的
  `goa.AssembleObject` 通过 `InternalSyms` 让 COFF 输出 `IMAGE_SYM_CLASS_STATIC`。
- CLI 的单元前缀改为“源文件名 + 完整路径 FNV32”，避免不同目录下同名源文件的
  生成静态标签冲突（gocld 仍按名字处理 COFF 静态符号，前缀作为额外保险）。
- 测试：外部 Win32 函数指针在 exe/object 路径运行；内部符号元数据与汇编标签映射；
  多单元对象链接。

## M2 Windows PE：IAT thunk 支持全局函数指针初值

- x64 后端扫描模块全局标量/数组初值：若 `VFunc` 指向带 `ImportLibrary` 的外部函数，
  为该函数生成一个 text thunk：

```asm
__goc_iat_thunk_GetCurrentProcessId:
    jmp [rip+IAT:GetCurrentProcessId]
```

  数据槽通过 `dq __goc_iat_thunk_*` 重定位到本地 thunk；调用它等价于经 IAT 间接
  跳到真实导入函数，避免把 IAT 槽地址误当成函数地址。
- 同一导入函数只生成一个 thunk；普通直接调用仍走 `call` 的 IAT 路径，运行期取地址
  仍走 `mov reg, [rip+IAT:name]`。
- 测试：Win32 `GetCurrentProcessId`/`GetCurrentThreadId` 作为全局函数指针和函数指针
  数组初值，在 PE 可执行与 COFF 对象链接路径实际运行；coregen 校验 IR 初值和导入声明。

## M2 Windows PE 数据重定位：全局对象指针初值

- `coregen.constInit` 支持 `&global`（包括文件级 static 和函数内 static 对象）作为
  指针常量初值，生成 `core.VGlobal`；`verifyConstant` 已有的对象类型匹配规则生效。
- x64 `dataPointerLabel` 统一解析 `VFunc`/`VGlobal` 数据指针初值：标量生成
  `global dq G_target`，数组叶子继续与 `db` 字节混合排列；goa 用绝对 64 位重定位
  在 PE 可执行中填入虚拟地址、在 COFF 对象中输出 ADDR64。
- 测试：`int *p = &g;`、`int *arr[2] = {&g, 0};`、`static int *sp = &g;`
  在 PE 可执行和 COFF 对象链接路径实际运行，结果一致；coregen 校验 IR global 打印。
- 数组衰变与元素地址：`int *p = arr;`、`int *p = &arr[0];`、`&arr[i]`（常量下标，
  含常量表达式/枚举）、指针数组 `{&arr[1], &arr[3]}` 以及文件级/函数内 static 指针
  均可生成带 `Offset` 的 `VGlobal`；验证器检查对象指针或数组元素指针类型、元素偏移
  对齐及范围（允许 one-past-end）。

## M2 Windows PE 数据重定位：数组元素偏移 addend

- core `Value` 新增 `Offset`（`VGlobal` 字节偏移），printer 输出 `@arr+8` 形式。
- `coregen.constIntExpr` 折叠静态下标常量表达式（字面量、枚举、一元/二元算术、移位、
  位运算、cast）；`constInit` 支持 `&arr[i]`，检查下标范围并计算
  `Offset = i * sizeof(elem)`；非恒定下标、越界仍明确报错。
- x64 `dataPointerLabel` 输出 `G_arr+offset`。`goa` 的 `dq` 解析符号加数并写入
  `Fixup.addend`；PE 可执行路径直接加到目标 RVA；COFF 对象路径在
  `WriteCOFFObject` 中把 addend 写入未重定位的 8 字节字段，`gocld` 读取
  `IMAGE_REL_AMD64_ADDR64` 字段作为 addend 后应用。
- 测试：core 校验偏移对齐/范围与打印；coregen 校验 IR `@arr+4/@arr+12` 与拒绝
  越界/非常量下标；x64 实际运行全局/static/指针数组 `&ga[i]` 初始值，并在 PE
  可执行与 COFF 对象链接路径都验证通过；`goa`/`gocld` 原有测试保持通过。

## M2 Windows PE 数据重定位：多维下标与指针常量算术

- core 验证器新增递归的数组子对象指针检查：允许指向任一维元素（含 one-past），
  例如 `[2 x [2 x i32]]` 中 `&m[1]`（`*[2 x i32]`, offset 8）与
  `&m[1][1]`（`*i32`, offset 12），同时拒绝错位/越界类型。
- `coregen` 新增 `constLValueAddr`（全局对象 + 多维常量下标链）与 `constPtrEval`
  （数组衰变、`&global[i][j]`、`ptr + const`、`const + ptr`、`ptr - const`、
  数组值下标表达式的衰变、指针 cast 透传），`constInit` 对非函数指针统一走此路径；
  负偏移明确报错。
- 支持例子：`int *p = &m[1][0] + 1;`、`int (*row)[2] = m + 1;`、
  `int *pa[] = {&m[1][0], &m[1][1], m[0] + 1};`、static/局部 static 指针。
- 测试：core 验证多维合法/错位偏移；coregen 校验 IR `@m+8/@m+12/@m+4` 及
  负偏移拒绝；x64 在 PE 可执行和 COFF 对象链接路径实际运行多维下标/指针算术
  初始化并得到一致结果。

## M2 Windows PE 运行时加固：大栈帧栈探针

- 函数栈帧 >= 4096 字节时，prologue 不再直接 `sub rsp, frame` 一步跳过栈守卫页，
  而是逐页 `sub rsp, 4096` 并读取 `[rsp]` 触及每一新页，最后处理余数（保持 16 字节
  对齐）；使用 `rax/r11` 临时寄存器，发生在参数寄存器保存之前，不破坏 Win64 参数。
- 小帧保持单条 `sub rsp` 不变。大局部数组（例如 `int a[3000]`）在 Windows 栈守卫页
  机制下可正常增长，PE 可执行和 COFF 对象链接路径都实际运行通过。
- 测试：`corex64_test.go` 构造 >12KB 栈帧并读写首/尾/中部元素，验证退出码。

## M2 Windows PE 入口：argc / argv

- 当 `main` 声明了参数时，PE `_start` 不再传 0，而是调用生成的
  `__goc_core_get_args` 帮助函数：调用 kernel32 `GetCommandLineA`，按空格/Tab
  分割参数，双引号分组并去掉引号，把参数复制到 `.bss` 缓冲区，构造以 NULL 结尾的
  `argv` 指针表；通过 `eax=argc`、`rdx=argv` 返回，`_start` 再按 Win64 ABI 放入
  `rcx/rdx`，第三个参数 envp 置 0 后调用 `main`。
- 帮助函数只在 main 带参数时生成（同时导入 `GetCommandLineA, kernel32`）；无参数
  main 保持原来的零参数入口。缓冲区容量覆盖 Windows 32K 命令行和 8193 个参数。
- 可重定位对象模式：定义 main 的单元现在自身生成 `_start` 入口（库单元仍不生成），
  这样通过 COFF 对象链接出的程序同样获得 argc/argv，链接器按 `_start` 选择入口。
- 测试：PE 可执行路径验证带引号多参数与无参数分支；COFF 对象链接路径运行同一
  程序；并调整对象测试以其入口符号 `_start` 或 `main` 为准。
- 参数解析已实现 Windows 的反斜杠/引号规则：2n 个反斜杠后接引号生成 n 个反斜杠
  并切换引号状态；2n+1 个反斜杠后接引号生成 n 个反斜杠加字面引号；反斜杠后接普通
  字符按字面复制。测试覆盖 `a"b`、`C:\temp\file`、带空格且以反斜杠结尾的参数。
- 同时修复 goa 8 位寄存器-寄存器算术/`test` 的宽度编码：`test al, al` 之前被错误
  编码为 64 位 `test rax, rax`，现按字节操作码编码并为 spl/bpl/sil/dil 补 REX；
  增加 `goa` 宽度回归测试。

## M2 C 语言特性：窄字符串字面量

- core `Global` 新增 `InitBytes []byte`：byte 数组全局的精确原始初值，与
  `Init/InitElems` 互斥；验证器检查数组类型、字节长度等于目标布局大小；printer
  以 `bytes [104, 105, 0]` 输出；x64 后端用 `db` 写入 `.data`。
- `coregen.stringLiteralGlobal` 将字符串字面量去重为内部 `[N x i8]` 全局（含 NUL，
  名称带 unit 前缀并标记 Internal）；表达式中的字符串字面量衰变为指向首字节的
  `*i8` 指针。
- 全局/static 字符指针初值、字符串指针数组（`char *garr[] = {"ab", "cd"};`）、
  局部/全局/静态 `char s[] = "..."` 与固定长度 char 数组（尾部自动补零）均支持；
  局部 char 数组初始化先清零再写入字面量字节。
- 测试：core 验证/打印 InitBytes 与冲突/长度错误；coregen 校验去重字符串全局、
  指针数组与 char 数组字节 IR；x64 实际运行全局/static/局部字符串和本机循环 +
  kernel32 `lstrlenA`，PE 可执行与 COFF 对象链接路径结果一致。
- 宽字符串字面量支持见后续“宽字符串”章节。

## M2 C 语言特性：基础 struct 与 float/double

### struct
- `convertType` 将 C `struct` 映射为 `core.StructOf`（字段顺序/类型），布局、大小、对齐
  和字段偏移由 core `TargetInfo` 统一计算；bit-field 布局与访问见后续章节。
- `evalLValue` 支持 `.` 与 `->` 成员访问（按结构字段索引生成 `gep base, 0, field`），
  支持嵌套成员、结构体数组、指向结构体的指针以及 `&s.member`。
- 局部 struct 支持位置/指定 `.field =` 花括号初始化：先递归清零所有标量叶子（含
  嵌套 struct、数组、浮点/指针），再按源顺序写入字段；支持 struct 数组嵌套括号初始化。
- 零初始化全局/static struct 进入 `.bss`；全局/static struct 花括号常量初始化和
  struct 整体拷贝赋值和按值参数/返回见后续章节。
- 测试：PE 可执行与 COFF 对象路径运行 `struct Point p = {3,4};`、`->`、全局 struct、
  嵌套 struct/浮点字段和 struct 数组初始化。

### float / double
- core 新增 `fadd/fsub/fmul/fdiv` 与 `fpext/fptrunc` 指令（验证/打印/builder）。
- `coregen`：`float -> f32`、`double -> f64`；浮点字面量/负号/全局/static/数组常量；
  算术、比较（IEEE 有序谓词，处理 NaN 的 `==/!=` 基本语义）、条件真假、自增自减、
  复合赋值；整数↔浮点转换、float↔double 扩展截断；`long double` 在 Windows 按
  MSVC ABI 降为 `f64`（见后续章节），Linux x86-64 的 x87 80-bit 暂未实现。
- x64 后端：使用 SSE2 标量指令（`movss/movsd/addss..`、`ucomiss/ucomisd`、`cvtsi2ss/sd`、
  `cvttss2si/sd2si`、`cvtss2sd/cvtsd2ss`）和 XMM 临时寄存器；值槽保存原始浮点位型；
  浮点全局/数组按位写入 `.data`。
- Win64 ABI：前 4 个参数按位置分别进入 `rcx/rdx/r8/r9`（整数/指针）或
  `xmm0..3`（float/double），第 5 个起放栈上；浮点返回值经 `xmm0`，调用结果保存回
  栈槽；间接调用/多参数继续走统一调用序列。
- `goa` 补齐单精度 SSE 指令编码：`ucomiss`（无前缀）、`cvtsi2ss`、`cvttss2si` 等。
- 测试：`double`/`float` 函数参数与返回、全局/数组常量、条件比较、int/double/float
  转换、struct 内浮点字段，PE 可执行与 COFF 对象路径结果一致。已知边界：极端
  unsigned 64-bit 浮点转换未做完整范围处理。

## M2 C 语言特性：union

- core `Type` 新增 `Union` 标志（仍为 StructKind），`UnionOf` 构造 union 类型；
  类型相等区分 struct/union，printer 输出 `@U union{...}`。
- `TargetInfo.LayoutStruct` 对 union 将所有字段偏移设为 0，大小为最大字段大小按最大
  对齐向上取整；GEP 字段访问复用 `FieldOffset`，所有成员共享偏移 0。
- `coregen` 支持 union 类型转换、`.`/`->` 成员访问、局部 union 位置/指定花括号初始化
  （支持第一个成员默认、`.member =` 指定成员）、union 内嵌 struct/数组/浮点字段；
  零初始化全局/static union 进入 `.bss`；union 字节位型在不同成员间按原始字节读写
  （`a.f = 1.0f; a.u == 0x3f800000` 验证通过）。
- 匿名成员提升见后续章节；全局 union 花括号常量初始化、union 整体拷贝赋值和按值
  参数/返回也见后续章节。
- 测试：core union 布局/打印/类型区分；coregen IR 全局 union 和 struct 内嵌 union；
  x64 在 PE 可执行与 COFF 对象路径运行 union 成员重解释、局部/全局/指针访问及
  struct 内嵌 union 初始化。

## M2 C 语言特性：聚合常量初始化与整体拷贝

- 全局/static struct/union 花括号常量初始化：`constAggregateInitBytes` 按 core
  `TargetInfo` 布局递归展开为精确字节（含 padding 自动补零），支持位置/指定成员、
  嵌套 struct/union、数组、字符串 char 数组、整数/浮点/空指针字段；指针字段
  （`&global`/函数指针/字符串指针）通过 `Global.InitPtrs` 记录重定位槽并在 x64
  `.data` 中混合输出 `db` 与 `dq symbol`。
- `core.Global` 的 `InitBytes` 现在也允许 struct/union 对象（长度必须等于布局大小），
  x64 后端写入 `.data` 的 `db` 序列；零初始化聚合仍进入 `.bss`。
- 局部/全局/静态聚合整体拷贝：`emitAggregateCopy` 将对象指针 bitcast 为 `*i8`；≤32 字节按 8 字节块 load/store + 字节尾巴内联展开，>32 字节调用按需生成、内部静态命名的 `void __goc_agg_copy(dst, src, n)` 字节循环 helper（含 padding 复制），用于 `q = p;`、`struct P q = p;`、`union U u = gu;`、大结构体复制和局部聚合数组元素拷贝；不同聚合类型赋值明确报错。
- 全局聚合指针字段：`Global.InitPtrs []GlobalReloc` 标记 `InitBytes` 内需要符号重定位
  的指针槽（offset + VGlobal/VFunc）；验证器检查对齐、范围、互不重叠；x64
  `aggregateDataLines` 将字节段与 `dq` 重定位段按偏移混合输出，支持字符串指针、
  `&global`、函数指针和 IAT thunk。测试运行 `struct S gs = {&g, "hi", inc, 5};`。
- 测试：core struct InitBytes/InitPtrs 验证/打印/大小错误；coregen 校验全局 struct/union
  初始化字节（含 padding 与 double 字段）、static struct 初值和 bitcast 拷贝 IR；
  x64 在 PE 可执行与 COFF 对象路径运行全局/static 聚合初值、数组/union 拷贝，
  结果一致。

## M2 C 语言特性：bit-field

- core `Field` 新增 `BitWidth`，`TargetInfo.LayoutStruct` 实现与前端一致的 MSVC 风格
  位域布局：低比特优先、不跨基础类型存储单元、基础类型宽度变化开新单元、零宽无名
  位域作为对齐标记；类型相等区分位域布局。
- `coregen` 复制结构体字段的 `BitWidth`，成员读取通过 `lshr + mask + 可选符号移位`
  提取；赋值/复合赋值/`++/--` 读取原存储单元、用 `~(mask<<BitOff)` 清除目标位、
  移位合入并写回；`&bitfield` 明确拒绝。支持无符号/有符号、int/char 等基础类型
  位域以及普通字段与位域混排。
- 测试：core 位域布局/类型区分；coregen IR 校验 lshr/ashr/shl；x64 在 PE 可执行与
  COFF 对象路径运行 3/5/6/10/4/4 位混合结构体读写、复合赋值和自增，结果 341。

## M2 C 语言特性：聚合按值传参 / 返回（core 内部 ABI）

- `coregen` 把 C 函数签名统一转换为内部 core ABI：struct/union 参数变成
  `*aggregate` 指针，调用方先把实参复制到新的栈临时对象再传地址（保证被调修改参数
  不影响调用方原对象）；struct/union 返回值变成隐藏首参数 `__sret` 指针（core 函数
  返回 void），调用方分配临时对象并传入。定义、原型、函数指针类型共用同一转换。
- 聚合表达式（局部/全局/成员/数组元素/调用结果/赋值结果）在 coregen 层以“对象地址”
  表示；成员访问、局部初始化、整体赋值、`return` 自动从该地址复制字节。
- 外部 DLL 函数按值传/返聚合的 Win64 ABI 及其函数指针 wrapper 见后续章节；
  函数指针间接调用、递归、聚合参数内部修改隔离均支持。
- 测试：`make/add/sum` 结构体返回、按值传参、调用结果成员访问
  `make(5,6).x`、函数指针 `fp(a,c)`，在 PE 可执行和 COFF 对象路径运行并验证
  调用方对象不被被调修改，结果 43。

## M2 C 语言特性：目标相关 long double（Windows MSVC 语义）

- 前端新增 `SetLongDoubleABI(size, align)`；默认仍保持历史 16/16。核心 Windows
  模式在解析/检查前设置为 8/8，使 `LongDoubleType`、`sizeof`、`_Alignof`、数组
  步长和结构体布局与 MSVC Windows x64 ABI 一致（`long double == double`）。
- `coregen` Windows 将 `KLongDouble` 映射为 core `f64`：字面量、算术/比较、转换、
  全局/数组/结构体字段与函数参数/返回统一使用已有 SSE/XMM 路径；`sizeof` 改为通过
  core `TargetInfo` 计算，不依赖前端硬编码大小。Linux x86-64 的 long double 明确
  报“需要 x87 支持”，等待未来 Linux 后端的 x87 80-bit lowering。
- 测试：coregen 校验 Windows long double IR 全部为 f64、结构体布局为 16 字节
  （char + padding + f64）且 sizeof(long double)=8；x64 在 PE 可执行与 COFF 对象
  路径实际运行 long double 字面量、函数参数/返回、全局变量与结构体字段，结果 62；
  Linux coregen 拒绝路径有明确错误测试。

## M2 C 语言特性：宽字符串字面量

- `stringLiteralGlobal` 支持 `L"..."`：UTF-16LE 字节 + 2 字节 NUL，生成内部
  `[N x u16]` 全局（按 `w:`/`n:` 分别去重），表达式衰变为 `wchar_t*`/`*u16`。
- 支持全局/static 宽字符指针、`unsigned short a[] = L"..."`、固定长度宽 char 数组
  （尾部补零）、struct 内宽 char 数组成员以及局部/static 数组初始化：局部初始化先
  清零再写入每个 16-bit code unit；全局聚合初始化经 `writeConstStringBytes` 展开为
  `InitBytes`。
- 测试：coregen 校验 `*u16` 指针、`[N x u16]` 字节序列（如 `L"hi"` ->
  `[104, 0, 105, 0, 0, 0]`）、struct 内宽字符串；x64 在 PE 可执行与 COFF 对象路径
  实际运行全局/static/局部宽字符串与 NUL 终止，退出码 850。

## M2 C 语言特性：匿名 struct/union 成员提升

- `coregen.convertType` 跳过前端 `AnonBase != nil` 的提升别名，只把匿名 shell 本身
  作为实际字段纳入 core 结构体布局；core `TargetInfo` 布局与前端匿名 shell 对齐。
- `memberPath` / `memberPathForDecl` 把提升成员名解析为“匿名 shell 字段索引 + 内部
  字段路径”，核心字段索引压缩掉前端交错的提升别名；成员访问、位域访问、零初始化、
  局部/全局花括号初始化及常量聚合字节展开都通过该路径定位。
- 测试：匿名 struct + 匿名 union 嵌套结构，使用 `.x/.y/.u` 指定初始化、局部/全局
  初值、整体拷贝和字段修改；coregen 校验 IR，x64 在 PE 可执行与 COFF 对象路径运行
  并得到 59。

## M2 C 语言特性：goto / label

- `collectLabels` 在函数发射前预创建每个 C 标签的 core block，前向/后向 `goto`
  都能直接引用目标；重复标签明确报错。
- 局部变量 `alloca` 统一用 `Builder.AllocaAt` 插到函数 entry（含 goto 跳过的声明），
  保证 SSA 定义支配所有标签块；普通声明在不可达路径上只绑定存储而不执行初始化。
- 终止后的代码不再简单丢弃：`startDeadBlock` 创建不可达块并继续结构化发射，使
  `if`/循环/`switch`/嵌套块内的标签（及 goto 后重新可达的后续代码）都能正确生成；
  `pruneUnreachable` 在结束前按入口可达性删除死块并清理函数值表。
- 支持从标签路径 `break`/`continue`、switch case 内标签、goto 跳过声明/初始化以及
  不可达代码中的标签；缺失 terminator 的活块仍报“控制流到达非 void 函数末尾”。
- 测试：coregen 校验标签块、前向/后向 goto、嵌套不可达区域标签和死块裁剪，重复标签
  报错；x64 在 PE 可执行与 COFF 对象路径运行循环 goto、标签路径 continue/break、
  跳过初始化及 return 后死代码，退出码 26。

## M2 C 语言特性：可变参数与 stdarg

- 可变参数函数统一采用 Win64 变参 ABI（内部与导入 DLL 一致）：位置 0..3 的参数
  按 GP/XMM 位置传递，浮点实参同时在 XMM 与对应 GP 中复制位型；第 5+ 个参数在
  home space 之后的栈槽；函数序言把 rcx/rdx/r8/r9 溢出到 home space，连续 8 字节槽
  组成 va_list 游标数组。聚合固定参数/返回按 Win64 聚合规则（1/2/4/8 字节原始
  整数载体，更大用指针 / 隐藏 sret）。
- core IR 新增 `OpVaStart`（结果 `*i8`，仅允许在 variadic 函数中）：返回首个可变
  参数槽地址 `rbp+16+8*len(fn.Params)`，自动计入隐藏 sret 参数。
- coregen 实现 `va_start`/`va_end`/`va_copy` 编译器内建与 `va_arg(ap, T)`：
  - `va_list` 仍为 `char*` 游标；`va_arg` 读 va_list 左值地址、取 8 字节槽、
    游标加 8 写回，再按目标类型 `inttoptr`/`trunc`/`bitcast` 还原为指针、整数或浮点。
  - 尾部可变实参做 C 默认实参提升：`float` -> `double`，`_Bool`/`char`/`short`
    整型提升为 `int`（按源类型符号/零扩展）。
  - `va_copy` 直接内建时先读源再写目标；Windows `<stdarg.h>` 下宏展开为指针赋值。
  - `va_arg`/`va_start` 在非可变参数函数中明确报错；聚合类型可变实参见后续章节。
- x64 内部与导入 DLL 变参调用共用同一 Win64 变参路径；浮点实参规则见后续
  “导入 DLL 浮点可变参数 ABI”章节。
- 测试：core 校验 `va_start` IR 与非可变函数拒绝；coregen 校验变参函数 IR、
  `va_copy` 拒绝；x64 在 PE 可执行与 COFF 对象路径运行包含 7 个实参跨栈、
  有符号/无符号窄类型提升、float->double 提升、指针 va_arg、va_copy、固定 float
  命名参数、函数指针间接变参调用，退出码 136；并覆盖变参聚合固定参数/返回和
  导入 DLL 变参聚合函数地址，退出码 42。

## M2 C 语言特性：外部 DLL 聚合按值 Win64 ABI

- `convertDLLFuncSignature` 仅对带 DLL 提示的导入声明（`extern ... , user32;`）
  按真实 Win64 聚合 ABI 降低 core 签名：
  - 大小 1/2/4/8 字节的 struct/union 参数用无符号整数载体 `u8/u16/u32/u64`
    传递（调用方从聚合临时对象按小端原始字节 load 到整数槽）；返回同样用
    `u8/u16/u32/u64` 从 RAX 接收，再写回调用方聚合临时对象。
  - 其他大小（如 12 字节 struct）按指针传递调用方副本；返回使用隐藏首参数
    `__sret` 指针并返回 void，自动计入固定参数位置。
- 非可变参数内部 goc 函数、无 DLL 提示的跨单元声明和函数指针仍使用内部“指针副本
  + sret”ABI；可变参数函数与导入 DLL 共用 Win64 聚合/变参 ABI。非变参导入 DLL
  聚合函数地址通过内部 ABI wrapper 桥接，变参导入 DLL 聚合函数地址直接使用
  IAT thunk，见下一节。
- 测试：coregen 校验 1/2/4/8 字节返回载体、大聚合指针参数与隐藏 sret 声明及
  IR 调用形态；x64 在 PE 可执行与 COFF 对象路径实际调用 user32 `PtInRect`
  （POINT 8 字节按值参数）和 kernel32 `GetLargestConsoleWindowSize`（COORD
  4 字节按值返回），并同时通过函数指针调用 wrapper，退出码分别为 7 和 42。

## M2 C 语言特性：导入 DLL 聚合函数地址（ABI wrapper）

- `coregen.dllAggregateWrapper` 为带聚合按值签名的导入 DLL 函数按需生成内部
  ABI wrapper core 函数（缓存并带单元前缀/序号，避免多单元 COFF 符号冲突）：
  - wrapper 使用内部签名（聚合参数为 `*aggregate` 指针、聚合返回为隐藏
    `__sret` + void），与普通函数指针类型完全一致。
  - wrapper 体内调用真实 Win64 降低签名的 DLL 函数：小聚合参数从指针 load
    `u8/u16/u32/u64` 载体，大聚合直接转发指针；大聚合返回转发隐藏 sret 指针，
    小聚合返回从 RAX 载体 store 回调用方 sret 临时对象；标量参数/返回直接转发。
  - 变参导入 DLL 函数带聚合按值签名时不再需要 wrapper：内部变参函数已统一为
    Win64 聚合/变参 ABI，函数指针类型与导入声明直接一致，取地址走普通 IAT thunk。
- 函数标识符/`&func` 与全局函数指针初值在需要时解析到该 wrapper（非变参）或直接
  解析到导入函数（变参）；直接调用仍走原始导入声明。
- 测试：coregen 校验 wrapper 内部签名与 DLL 调用/小聚合 store 形态，以及变参聚合
  导入函数地址不使用 wrapper；x64 在 PE 与 COFF 对象路径通过函数指针调用
  `PtInRect`（小聚合参数）和 `GetLargestConsoleWindowSize`（小聚合返回）wrapper
  （结果 7 / 42），并验证变参聚合导入函数地址加载（结果 42）。

## M2 C 语言特性：导入 DLL 浮点可变参数 ABI

- 可变参数调用（内部与导入 DLL 统一）使用真实 MSVC x64 规则：
  - 位置 0..3 的浮点实参放入对应 `xmm0..xmm3`，同时把相同位型复制到对应的
    `rcx/rdx/r8/r9`，使被调 DLL 可以把 home space 溢出成连续 8 字节槽并用
    `char*` va_list 顺序遍历；整数/指针实参仍只进对应 GP 槽。
  - 位置 4 起第 5+ 个实参按正常 Win64 栈槽传递，浮点写 8 字节（float 已按 C
    默认提升转为 double），整数写 8 字节。
  - 固定命名浮点参数也按正常 XMM 位置传递并附带 GP 复制，不破坏 DLL 侧固定
    参数读取；coregen 的尾随参数 float->double 提升仍生效。
- coregen 继续保持 DLL 签名检查与默认实参提升；coregen 变参测试增加 `fpext` 断言。
- 测试：x64 在 PE 可执行与 COFF 对象路径实际调用 msvcrt `sprintf`，覆盖
  `float` 提升后的 5 个 double（含跨栈槽）、寄存器与栈混合整数/浮点格式化参数；
  校验输出字符串及 NUL 结尾，退出码 7。

## M2 C 语言特性：聚合类型可变实参

- 可变参数聚合统一按 Win64 规则传递：大小 1/2/4/8 字节的聚合在 8 字节槽内传原始
  整数载体（`load u8/u16/u32/u64`），更大的聚合传调用方临时对象副本指针。
- `va_arg(ap, struct/union)`：小聚合把槽内原始整数位 `trunc`/`bitcast` 存入新
  临时对象；大聚合从槽读取指针（`inttoptr` 到 `*aggregate`）并拷贝字节到新临时
  对象，调用方原对象不受被调修改影响。
- 测试：coregen 校验内部/DLL 聚合可变调用 IR（`inttoptr`、`load u64`、DLL 声明
  与调用）；x64 在 PE 可执行和 COFF 对象路径运行 8 字节 P 与 12 字节 Q 的
  直接及函数指针间接变参调用，校验值、调用方对象隔离及修改后结果，退出码 42。

## M2 C 语言特性：内联汇编

- core IR 新增 `OpInlineAsm`：`Instr.Asm` 保存原始 `__asm { ... }` 文本，
  `Instr.AsmNames` 与 `Instr.Args` 平行记录被引用 C 变量的名字与存储指针；
  printer 输出 `inline_asm "..." (name=%ptr, ...)`；verifier 要求无结果、绑定名与
  指针数量一致且每个绑定是指针。
- coregen 扫描 asm 文本中的候选 C 标识符（跳过字符串、注释、`label:`、`x[...]`、
  `.L`/`$`/`@` 前后缀和保留汇编字），只把当前作用域可见局部/参数/全局/static
  局部名字绑定到其存储地址；无法栈寻址的变量（如非变参聚合参数直接绑定的指针
  形参）明确报错；未绑定单词原样留给汇编器（寄存器、助记符、符号）。
- mem2reg 自动把出现在 `OpInlineAsm` 绑定 args 中的 alloca 视为逃逸，保留为栈对象，
  避免被提升后 asm 读写失效。
- x64 后端把绑定渲染为 `[rbpN]`（alloca 帧对象）或 `[rip+G_x]`/`G_x`（全局/static），
  在行内重写变量名并保留 `[x]` 形式、字符串/注释/标签；原始汇编按指令顺序输出，
  其余 SSA 值仍存栈槽，不被 asm 寄存器 clobber 影响。
- 测试：core 验证 IR 打印/非指针绑定拒绝；coregen 校验绑定名与 IR；x64 在 PE 与
  COFF 对象路径运行局部变量、参数、全局变量读写与跨函数调用的 `__asm` 块，
  退出码 43。

## M2 x64 后端：图着色寄存器分配（toscc 路线）

- 新增 `src/goc/coreregalloc.go`：在 SSA core IR 上做活性分析、干涉图构造与
  Chaitin-Briggs 简化/选择式图着色，参考 toscc 的 `regalloc.go` 结构与 spill
  cost 思路。
  - 物理寄存器调色板：GPR 混合 caller/callee-saved（`r8-r11` 与
    `rbx/rsi/rdi/r12-r15`），XMM `xmm6-xmm15`。跨调用/调用实参使用的值被标记
    `crossesCall`，只用非易失 GPR；非变参参数避开 `r8/r9` 以免装参覆盖后续入参；
    非易失寄存器在 prologue/epilogue 仅按实际使用保存/恢复。
  - SSA 活性：phi operand 计入前驱边使用，phi result/parameters 计入块入口定义；
    def-vs-live-out、块入口同时活跃值团、entry defs 两两干涉。
  - spill cost 按自然循环嵌套加权（1/8/64/512，上限 6 层），度数/代价启发式选择
    溢出候选；phi 关系提供偏向着色提示，能无冲突合并 phi 源/目的寄存器。
  - 未着色值继续使用原有栈槽，属于真正 spill；所有使用寄存器在 prologue 保存、
    每个 return 前恢复（GPR 8 字节槽、XMM 16 字节对齐槽 + `movdqa`）。
  - 函数含 `OpInlineAsm` 时跳过分配，保证手写汇编变量仍是栈对象。
- x64 后端集成：
  - `loadVal`/`loadFloat`/`storeResult`/`storeResultFloat` 统一处理“已分配物理寄存器
    或栈槽”；支持 int<->float bitcast 经 `movq` 在 GPR/XMM 间传位型、变参调用
    浮点实参从已分配 XMM 复制原始位到 GP。
  - `emitPhiCopies` 泛化为寄存器/栈槽混合位置的并行拷贝，并按“目标不再被其余
    move 读取”的顺序调度，环用 8 字节 scratch 槽破环（修正了原先仅按栈槽的
    链式复制顺序）。
  - prologue 按参数位置装入分配寄存器或 spill 槽；变参函数先把 rcx/rdx/r8/r9
    溢出到 home space，再按槽位把固定参数装入寄存器/XMM 或栈槽。
- 新增 core SSA 化简 pass `src/core/simplify.go`（`core.Simplify`，在 mem2reg 后、
  后端降低前运行）：
  - 折叠 `icmp ne (zext i1 %x), 0` → `%x`（消除 C 条件经 i32 布尔中转的比较链）、
    `icmp ne i1 %x, false` → `%x`、`icmp eq (icmp pred a,b), false` 原地反转为
    反向比较谓词（消除 `!cond` 的双重比较物化），以及常量条件 `select`
  - 支配树作用域 GVN：对纯算术/比较/转换/GEP/select 做全局值编号，复用支配位置
    已有的相同表达式；同时对非 volatile load 做 load CSE（store/call/inline asm 清除
    可用 load 集合）
  - 整数常量折叠与代数化简：常量算术/比较、`x+0`/`x-0`/`x*0`/`x*1`/
    `x&0`/`x|0`/`x^0`/`x-x`/`x^x`/`x&x`/`x|x`、`icmp x,x`；
    `mul pow2` → `shl`、`udiv pow2` → `lshr`、`urem pow2` → `and`；
    x64 后端支持 `imul rax, imm` 与立即数移位（`shl/shr/sar rax, imm`）
  - 传递删除无使用的纯指令并清理函数值表
  - 自然循环 LICM：`runLICM` 识别自然循环和唯一 preheader，按内到外顺序把纯、
    无陷阱且操作数在循环外定义的指令（算术/比较/转换/GEP/select）提升到 preheader，
    循环嵌套时可继续提升
  - 比较-分支融合：前端相邻 `icmp` + `condbr` 且结果单用时，后端直接发
    `cmp` + 条件跳转（必要时在边上做 phi 并行复制），跳过 `setcc/movzx/test/jz`
  - CFG 清理：常量条件 `condbr`/`switch` 折叠为直接分支；空的无条件分支块
    线程化（含向带 phi 目标传播对应 incoming）；删除不可达块并按新 CFG 修剪
    phi incoming 与函数值表；`threadBlockEdge` 对冲突 incoming 保守放弃
  - 小函数内联：`core.InlineSimpleCalls` 在 Simplify 之后、寄存器分配之前，将
    单块、无调用、无 alloca、无 variadic、≤64 条指令的直接调用内联（映射参数、
    克隆常量/全局与指令、返回值替换调用结果），有内联发生时再跑一次 Simplify
  - GEP 寻址折叠：常量索引直接编码为 `add base, imm`；比例 2/4/8 的变址使用
    `lea base, [base+idx*scale]`，避免 `imul+add`
  - 立即数操作与直接寻址：add/sub/mul/and/or/xor/shl/shr/sar/icmp/condbr 的
    32 位立即数直接用 `op reg, imm`/`cmp reg, imm`；load/store 地址若已是全局
    符号或已分配 GPR，直接使用 `[rip+label]`/`[reg]`，省去复制到 rcx 的 `mov`
  - 直接寄存器比较：`icmp` 与融合比较分支在操作数已分配 GPR 时直接发
    `cmp rN, rM`/`cmp rN, imm`，不再先搬入 rax/rcx
  - 直接目的寄存器整数 ALU：结果已分配 GPR 时，add/sub/mul/and/or/xor 直接在
    结果寄存器计算并调用 `canonReg` 做 i1/i8/i16/i32 规范化（如循环自增由
    4 条指令缩为 `add rN, rd; movsxd rN, rNd`）
  - GEP 索引扩展折叠：GEP 索引若是同符号性的 `sext`/`zext`（canonical i32 已
    带满 64 位），直接使用源窄整数，GEP 允许任意整数索引宽度；扩展指令由
    DCE 删除，减少数组访问前的符号扩展链
  - 循环强度削减（LSR）：`runLSR` 对简单计数归纳变量识别的自然循环，把
    `gep base, ..., i`（及常量偏移 `i+C`）替换为指针 phi：
    `p = phi [gep base,...,init, pre], [gep p, step, latch]`；相同
    `(base, leading indices, induction)` 的 GEP 共享指针 phi，常量偏移变为
    `gep p, C`。指针宽度索引或 C 有符号索引才转换；窄无符号索引可能按自身
    宽度回绕，保守跳过以避免 miscompile
  - GEP 直接目的寄存器：结果已分配 GPR 时直接用 `lea dst, [dst+idx*scale]`/
    `add dst, offset` 计算，省去 rax/rcx 中转与回写；单索引且结果与索引同
    寄存器时用一条 `lea dst, [base+index*scale]` 原地完成；`loadVal` 也支持
    全局值带 Offset 的符号地址
  - 基本块内存优化（`src/core/memopt.go`）：store-to-load forwarding 与
    store DSE。按地址键跟踪最近 store；同地址后续 load 直接替换为已存值，
    中间无可见读的覆盖 store 标记删除。别名分析将不同具体 global/alloca
    根视为不相交，参数/逃逸指针/Call/InlineAsm/volatile 保守失效；被转发的
    load 不算观察旧 store，因此全局变量连续复合赋值链可折叠为单次 store。
    同时修复 goa 的 `movzx/movsx` 8 位源寄存器（sil/dil/bl/bpl）在 32/16 位
    目的寄存器上漏发 REX 前缀的问题
  - 分支 fall-through 与冗余跳转消除：记录当前函数下一发射块，无条件 `br`
    目标若为下一块则省略 `jmp`；融合/非融合 `condbr` 在无 phi 边或仅下一块
    边需要 phi 复制时调整条件方向或省略跳转，让下一块直接 fall through；
    已删去 `ifexpr`/`loops`/`crc32` 等大量紧随标签的冗余 `jmp`
  - 直接寄存器访存：load 结果或 store 值已分配 GPR/XMM 时，直接将内存 load
    到目标寄存器或从源寄存器 store，省去 `rax/xmm0` 中转（覆盖 i1/i8/i16/i32/
    i64/指针及 f32/f64，含符号/零扩展）；RIP 相对的全局标量保持 `rax` 路径，
    避免小函数代码布局回退
  - 常量 cast 折叠与直接目的移位：Simplify 在首轮扫描中解析前序替换并折叠
    `trunc/zext/sext/bitcast` 的整数常量（按位宽掩码/符号扩展/位型解释），
    使 `bitcast 2 to u32` 等常量直接进入后续移位/算术常量折叠；x64 后端对已
    分配 GPR 的 shl/lshr/ashr 直接发 `shl/shr/sar dst, imm` 或先捕获 `rcx`
    后 `... dst, cl`，并做 `canonReg`。`arith` 全常量表达式折叠为直接常量返回
  - toscc 通用算术移植（`src/core/arithopt.go`）：① `runSignedPow2DivMod` 将
    有符号除以/余以 2^k 常量转为 `ashr(bit-1)` + `lshr(bit-k)` 偏置 + 加 +
    右移序列（余数再 `shl`/`sub`），避免 idiv；② `foldNarrowExtends` 折叠
    `(and x,mask)<<k >>k` 在 mask 可证不溢出时的冗余扩展；③ `foldTruncCasts`
    消除被后续 trunc 丢弃的低位 mask；④ 修复 x64 移位对 i32/i16/i8 使用 64 位
    移位寄存器导致 `lshr/sar` 借位到高半部的语义问题，按类型宽度发对应指令
  - 平凡 phi 清理：`foldTrivialPhis` 将非自环 incoming 全相同（或 CFG 剪枝后
    只剩单个 incoming）的 phi 直接替换为公共值；与 `simplifyCFG` 迭代执行，
    把常量大分支链/逻辑短路产生的 phi 折叠为常量分支并删除死块（`ifexpr`
    481→303 B、235→153 ms；`unsigned` 260→245 B）
  - 仿射线性式规范化（`src/core/linear.go`，移植 toscc `linearizeFunc`）：
    对局部 add/sub/常数乘/常数左移表达式归一化为
    `const + Σ(coef_i * atom_i) (mod 2^bits)`，按规范形式的指令数与原子树
    代价比较，仅在严格更小时重建；单次使用的子树折叠进根，`spill` 的
    `(n+1)*3 + (n+2)*5 + ...` 折叠为 `n*566 + 7231`（1284→170 B、
    210→27 ms），其余用例体积保持不变
  - 菱形选择 if-conversion：`foldDiamondSelect` 把“一边直入 merge、另一边为空
    br merge、merge 顶部 phi”的菱形转为 `OpSelect`；x64 `emitSelect` 对单用
    `icmp` 条件融合为 `cmp + cmovcc`，结果直接写分配寄存器并复用规范值，不再
    产生 `setcc/test/分支`（`ifexpr` 303→275 B；cmov 分支预测收益较低，
    ifexpr 速度从 152→232 ms，按当前优先缩小体积接受该交换）
  - 直接目的寄存器 cast 与返回精简：整数/指针 trunc/zext/sext/bitcast 结果已
    分配 GPR 时直接载入目标寄存器并原位 `canonReg`，不再经 rax 和回写；SSA
    整数返回值已规范，`ret` 仅对原始常量补做 `canon`，每个用例再省 2–9 B
  - 不可达函数裁剪（`src/core/prune.go`，移植 toscc
    `pruneUnreachableFunctions`）：对含定义 `main` 的完整可执行模块，从 main、
    全局函数指针初值出发扫描直接调用与函数地址操作数，删除不可达的函数定义；
    COFF 可重定位对象和含 inline asm 的模块保守跳过。`calls` 407→227 B、
    `globals` 389→347 B、`ifexpr` 269→224 B、`spill` 164→122 B
  - 线性块合并与 Simplify 定点迭代：`simplifyCFG` 在 A 唯一 `br B`、B 唯一前驱
    A、两者无 phi 时把 B 并入 A，更新后继 phi incoming；x64 后端在 inline 后
    再跑 3 轮 `Simplify`，使合并后的直线区域被内存转发/GVN/常量折叠继续化简
    （`globals` 347→291 B、`ifexpr` 224→67 B、`matmul` 540→523 B、
    `calls` 227→208 B；`ifexpr` 速度 220→87 ms）
  - 去除固定临时栈槽与无帧函数：parallel phi copy 环改用固定 scratch
    `rcx/xmm0` 打破，不再为每个函数预留 8 字节 tempSlot；无栈槽/保存寄存器/
    alloca 的函数若含调用只 `push/pop rbp` 对齐栈，否则完全省略
    push/mov/sub/restore 帧序言，使用 `push rbp` 但不改 rbp 时也省去
    `mov rbp,rsp`/`mov rsp,rbp`。总 `.text` 3017→2889 B（每个小函数省 4–12 B）
  - 优化驱动化：`Simplify` 拆成返回 changed 的独立子 pass（`foldScalarPass`、
    `foldNarrowExtends`、`runSignedPow2DivMod`、`runMemoryOpt`、`runGVN`、
    `runLICM`、`runLinearize`、`foldTrivialPhis`、`foldDiamondSelect`、
    `simplifyCFG`、`runLSR`、`runDCE` 等），按函数循环到不动点（有上限），
    每个改写 pass 后应用替换表；x64 后端不再写死额外 3 轮 Simplify。
    `PassManager` 仍对每个模块 pass 自动 Verify
  - 跨基本块内存转发（`src/core/memcfg.go`）：对 scalar load 做 must-available
    store value 前向数据流：按 pointer key 维护 top/concrete/bottom 三态单元，
    块入口取前驱 out 的 meet，store 按现有 global/alloca root 别名失效其他键，
    call/inline asm/volatile 清空，收敛后把 load 替换为所有路径一致的存储值；
    只转发非指针标量以保持指针键稳定。`globals` 279→228 B，总 `.text`
    2889→2838 B（与 clang `-Os` 2720 B 仅差 4%）
  - SROA（`src/core/sroa.go`）：`ScalarReplaceAllocas` 在 `PromoteAllocas`
    之前把 ≤64 字节、地址未逃逸、按常量偏移访问且不重叠的局部 struct/array
    拆成每个已访问标量字段一个 scalar alloca（偏移/对齐/大小全部查
    `TargetInfo`，支持 32/64 位布局），随后由 mem2reg 提升为 SSA。动态索引、
    volatile、部分重叠/类型双关、未对齐字段、传参/存储地址逃逸均保守放弃；
    原聚合 alloca 与地址计算由后续 DCE 删除。toscc 12 例无局部聚合访问，
    `.text` 保持 2838 B；新增核心/端到端测试验证局部 struct 字段全部消成 SSA
    且运行结果正确
  - KnownBits（`src/core/knownbits.go`）：按 `Value.Type.Bits` 泛化的
    zero/one 已知位前向 must 分析（and/or/xor/add/sub/mul 尾零/常量移位/
    zext/sext/trunc/bitcast/select，phi 用乐观 top 迭代，未收敛则退回仅常量）；
    改写包括全已知结果折叠为常量、冗余 `and`/`or` 去操作数、已知非负值的
    `ashr` 降为 `lshr`、按已知位推导无符号/有符号区间并折叠恒真/恒假比较、
    `icmp eq/ne` 的冲突位判定及已知常量条件 select 选臂。toscc 12 例本轮
    无可受益模式，`.text` 保持 2838 B，结果与速度无回退
  - 双非空菱形 if-conversion：扩展 `foldDiamondSelect`，当条件分支两侧都是
    小型纯算术基本块且汇合块只有少量 phi 时，把两侧指令投机提升到分支块、
    用 `select` 合并 phi，再交给 GVN 合并公共子表达式。限制每臂 ≤3 条、总
    ≤4 条、phi ≤2 个，排除 load/store/call/div/rem/alloca/volatile 等可能
    陷阱或副作用的操作，并要求两臂都有实际工作（避免把单边计数 if 变成
    select 而增大循环压力）。`crc32` 的热循环变为无分支 `lshr/xor/cmov`
    （减速 303→262ms），`unsigned` 的 `mix` 因消除分支变成单块可内联，
    随后常量折叠整个调用（`.text` 212→39 B、231→82ms）。toscc 总 `.text`
    2838→2673 B，已小于 clang `-Os` 2720 B（约小 2%）
  - x64 选择性融合修复：`emitSelect` 会把只供该 select 使用的 `icmp` 融合成
    `cmp + cmov`，但寄存器分配原先只让 icmp 操作数活到 icmp 本身；新增
    `coreregalloc.go` 在活性、跨调用、干涉和 spill cost 中把这些操作数延长
    到 select，避免后移的 cmp 读到被复用的寄存器（修复 `crc32`/`sieve`
    无分支化后的错算）。新增
    `TestCoreX64FusedSelectCompareLiveness` 回归测试
  - 布尔 phi 分支穿透（`src/core/thread.go`）：`runThreadPhiBranches` 识别只含
    单个 i1 phi + condbr 的 merge 块（phi 仅被该 condbr 使用），按每条前驱边的
    入值重定向：常量 0/1 直接把该边改到 false/true 目标；动态 i1 值把无条件
    jmp 改成 condbr，若前驱本身已是条件分支且需保留另一条边，则插入小型 edge
    块承载第二个分支；同时把目标块 phi 中来自 merge 的入边替换成新的前驱/
    edge 块入边。短路的 `&&`/`||` 不再物化 i1 phi 再测一次，后端可直接融合比较
    与分支。`sort` 的 `j >= 0 && a[j] > key` 热循环 `.text` 437→404 B、
    314→264 ms；总 `.text` 2673→2640 B（比 clang `-Os` 2720 B 小约 3%）
  - 嵌套比较分支推导（`src/core/cmpthread.go`）：`runThreadImpliedCompareBranches`
    在一条分支边进入仅含 `icmp + condbr` 的块时，利用源边已证明的 x 取值集合
    直接推断第二个比较结果并重定向，更新目标块 phi 入边。取值集合用按
    `Value.Type.Bits` 映射的有符号/无符号有序 key 表示区间/排除单值，支持
    Eq/Ne 与有序比较，严格检查同一操作数、同宽度、第二比较结果仅用于该分支；
    混合有符号/无符号或无法证明时保守放弃。新增
    `TestThreadImpliedCompareBranch`、`TestThreadImpliedCompareNoImplication`、
    `TestThreadImpliedCompareWideUnsigned`。toscc 12 例无新增可证明模式，
    `.text` 不变
  - x64 直接目的 ALU 复用与 32 位操作：直接目的 ALU 在结果寄存器已经持有
    第二操作数时不再经 `rax` 捕获，交换律运算（add/imul/and/or/xor）直接
    `op dst, src`，subtraction 用 `neg dst; add dst, x`（同一值则直接清零）；
    i32/u32 直接 ALU/移位改用 32 位指令（少 REX.W 字节且硬件自动零扩展高 32
    位），u32 结果跳过冗余 `mov r32, r32`，signed i32 仍保留一次 `movsxd`。
    `calls` 184→178、`fib` 209→201、`crc32` 306→292（速度 261→237 ms）、
    `matmul` 523→512、`sort` 404→398 B，总 `.text` 2640→2595 B（比 clang
    `-Os` 2720 B 小约 5%，12 例中双方各赢 6 例）
  - callee-saved GPR 改用 push/pop：不再在帧内为 rbx/rsi/rdi/r12-r15 预留
    保存槽并用 `mov [rbp-x], r`/`mov r, [rbp-x]`，改为 prologue `push`、
    epilogue `pop`（每寄存器 2 B 代替约 8 B）。无局部栈/XMM 保存槽的函数
    因而是 frameless：按 push 数量的奇偶自动用 `push rbp` 对齐（仅当有调用
    且 push 数为偶数）；有栈帧的函数在 `sub rsp` 后 push，奇数个 GPR 时帧
    分配补 8 B 保持调用栈 16 字节对齐。XMM6-15 仍用对齐帧槽。
    `fib` 201→158 B 且速度 341→218 ms（相对 clang 从 2.42x 降到 1.55x），
    `crc32` 292→262 B、`matmul` 512→482 B、`sort` 398→380 B；总 `.text`
    2595→2474 B（比 clang `-Os` 2720 B 小约 9%）
  - 指令级 mild coalescing：寄存器分配的 hints 从 phi 扩展到普通指令，结果
    优先复用可共享颜色的操作数寄存器（call/inline asm 除外，干涉图保证仅在
    操作数死亡后共享）；`calls` 178→172 B，总 `.text` 2474→2468 B
  - 零比较用 `test reg, reg`：`emitICmp`/融合分支/融合 select 比较立即数 0
    时生成 `test reg, reg`（3 B，与 `cmp reg, 0` 的 ZF/SF/CF/OF 完全一致），
    每处省 1 B；`calls` 172→171、`crc32` 262→261、`sieve` 323→321、
    `sort` 380→379 B，总 `.text` 2468→2463 B（比 clang `-Os` 2720 B 小约 9%）
  - phi 两寄存器交换用 `xchg`：parallel phi copy 遇到恰好两个 GPR 之间的
    2-cycle 时用单条 `xchg r64, r64`（3 B）替代 scratch+3 条 mov（9 B）；
    `gcd` 循环回边 `calls` 171→165 B，总 `.text` 2463→2457 B（比 clang
    `-Os` 2720 B 小约 10%）
  - 跳过冗余整数规范化：signed i32 的 `and` 常量 bit31=0 或 `lshr` 常量
    >0 时高 32 位已由 32 位指令清零且符号位为 0，省去 `movsxd`；宽化
    `zext`（无符号源）和 `sext`（有符号源到有符号目标）在 64 位规范表示下
    是恒等变换，省去多余 `movzx/movsxd`。`crc32` 261→258、`spill` 110→107 B，
    总 `.text` 2457→2451 B
  - 纯常量循环求值（`src/core/pureloop.go`）：对单 preheader、头部 phi 初值
    均为常量的纯自然循环（仅整数算术/位运算/移位/比较/select/整数 cast、
    Br/CondBr，无 memory/call/asm/浮点）按 `Value.Type.Bits` 宽度和 opcode
    有符号/无符号语义做 100000 步上限的具体模拟；成功后将 preheader 重定向
    到观测 exit、把外部使用的循环值替换为最终常量、把 exit phi 的原入边值
    转接给 preheader。除零、`INT_MIN/-1`、未知值、超预算循环均保守保持原样。
    `Simplify` 外层不动点上限提升到 64，单次折叠后立即 CFG 清理并继续下一轮
    常量折叠。`loops` 220→39 B（速度 372→20 ms，因整程序常量折叠）、
    `spill` 107→39 B（26→7 ms），总 `.text` 2451→2202 B（比 clang `-Os`
    2720 B 小约 19%，core 在 8/12 例更小）
  - LSR 仿射动态基址/缩放/decrement：`runLSR` 的索引匹配扩展为
    `coeff*iv + base + off`（base 可为本循环不变的动态整数表达式，支持
    add/sub 常量偏移、`iv*C` 与 `iv<<k` 缩放、`iv-C` 递减步长），并允许
    preheader 为条件分支（仅对新的动态基址/缩放形式启用，避免简单 guard
    循环额外占用指针寄存器）。指针 phi 初值在 preheader 计算
    `base + coeff*init`，latch 增量 `step*coeff`，原 GEP 替换为 ptrPhi 或
    `gep ptrPhi, off`。`matmul` 内层 A/B 访问变成自增指针，速度 238→161 ms
    （`.text` 482→490 B）、`sort` 368 B/222 ms（旧 379/267）、
    `sieve` 保持 321 B/约 370 ms；总 `.text` 2202→2199 B（比 clang `-Os`
    小约 19%）。新增 `TestLSRAffineDynamicBase`、`TestLSRDecrementScaledIndex`
  - DCE 改为根可达标记：非纯指令（memory/call/asm/volatile/terminator）作为
    根沿 SSA 定义反向标记活指令，未标记的纯指令全部删除；解决 use-count
    worklist 无法删除死自环 phi（如 sieve 外层残留的 j 死 phi 环）的问题，
    也减少寄存器压力和代码体积。`matmul` 490→470、`sieve` 321→298 B
    （速度 370→302 ms）、总 `.text` 2199→2156 B（比 clang `-Os` 2720 B
    小约 21%，core 在 8/12 例更小）；新增 `TestDCERemovesDeadPhiCycle`
  - 全局数组基址缓存（`src/core/globalcache.go`）：把至少 4 个索引 GEP 使用的
    一维全局数组基址 `gep @arr, 0, 0` 提升到 entry，并把各 `gep @arr,0,idx`
    改为 `gep base, idx`，让后端可把基址常驻寄存器并直接 `lea base+idx*size`；
    直接标量 global load/store、常量 0 访问和少于 4 个站点的数组不处理。
    阈值 4 经 A/B 选择（阈值 2/3 时 matmul 因额外活跃基址寄存器增 5–8 B）。
    `sort` 368→338、`sieve` 298→291、`globals` 228→223 B；`globals` 速度
    187→168 ms；总 `.text` 2156→2114 B（比 clang `-Os` 2720 B 小约 22%）。
    新增 `TestCacheGlobalArrayBase`
  - 固定出站调用区：函数 prologue 按本函数所有 `OpCall` 的最大
    `roundUp(32+8*stackArgs,16)` 一次性预留 shadow space/stack args 区
    （`g.callArea`），`emitCall` 不再为每次调用生成 `sub rsp`/`add rsp`；
    epilogue 统一释放一次（frameless 与 framed 的对齐/callee-saved push 顺序
    保持不变）。多调用函数如 `fib` 每个递归函数省掉两对栈调整：
    158→154 B（两个 return 各自 add，总净省 4 B）；单调用函数大小持平。
    新增 `TestCoreX64FixedCallArea`
  - 块布局（`src/core/layout.go`）：`LayoutBlocks` 按确定性贪心 fallthrough
    重排块（entry 保持第一；优先未布局的 true/default 后继，其余放进
    deferred 栈；更新 `Block.Index`），x64 后端在降级前调用。让
    `condbr` 的一条边 fallthrough，减少无条件 `jmp`；`sort` 插入排序内层分支
    不再需要 `jge→jmp` / `jg→jmp` 两次绕跳，速度 221→180 ms；`crc32`
    258→253、`matmul` 470→465、`sort` 338→328、总 `.text` 2110→2090 B
    （比 clang `-Os` 小约 23%）。新增测试
    `TestLayoutBlocksPrefersFallthroughSuccessor`
  - i32 low-word 表示约定：32 位整数不再在每条算术/load/cast 后符号扩展成
    64 位，只保证低 32 位有效（`i32`/`u32` 的高 32 位忽略）；32 位直接
    ALU/shift/fallback 运算统一用 32 位指令，除法改用 32 位 `div/idiv`，
    load 用 `mov r32,dword`，call/ret/FP cast 跳过 i32 canon；比较/branch/
    select/switch 改用 32 位 `cmp/test`；GEP/IntToPtr/SIToFP 等在真正需要
    64 位时按符号显式 `movsxd`/`mov r32,r32`；narrow 8/16 仍保持完整 64 位
    规范形式。`arith` 39→36、`calls` 165→149、`crc32` 253→231、
    `fib` 154→135、`globals` 223→211、`ifexpr` 55→52、`loops` 39→36、
    `matmul` 465→427、`sieve` 291→285、`sort` 328→314、`spill` 39→36、
    `unsigned` 39→36 B；总 `.text` 2090→1948 B（比 clang `-Os` 2720 B
    小约 28%，core 在 10/12 例更小）；`matmul` 165→110 ms、`globals`
    165→140 ms、`calls` 183→158 ms。输入驱动三例同步下降：
    array_sum 239→219 B/328→239 ms、sort_input 369→351 B/236→188 ms、
    calls_input 182→159 B。新增 `TestCoreX64I32LowWordRepresentation`
  - LSR 条件 preheader 放宽：在 globalcache/DCE/i32 表示约定落地后，重新
    A/B 允许简单索引在条件 preheader 上也做指针归纳（此前为避免额外活跃
    指针寄存器而跳过）。`globals` 211→210、`sort` 314→312；`sort` 速度
    201→159 ms（总和 loop 也被指针化），`matmul` 430 B/107 ms；
    `globals` 210 B/152 ms；输入驱动 array_sum 219→207 B、sort_input
    351→343 B、calls_input 159→147 B
  - 直接 call-return 结果复用：当 `OpCall` 的结果仅被紧邻的 `OpRet`
    使用且类型无需额外规范化（float/pointer/i32/i64）时，call 结果直接留在
    rax/xmm0，跳过 storeResult 与 emitRet 的两次搬运；`fib` 135→129 B
    （仅比 clang 128 B 大 1 B），输入 calls_input 147 B。新增
    `TestCoreX64DirectCallReturn`
  - x64 定向 SSE2 向量化原型（`src/goc/vecx64.go`）：识别单一 preheader
    边（无条件或条件 guard 边）、header 两个归纳 phi（i=i+1、ptr=gep ptr,1，
    可选 i32 累加 phi）、连续 i32 数组、单块 body 的 store map 或
    load+add reduction 循环；body 表达式限制为 i32 add/sub/mul/and/or/xor
    与常量移位。在 pre->header 边上先运行 4-lane SSE2 pre-loop，把更新后的
    phi 值写回原寄存器/栈槽，再落入原 scalar header 处理 0..3 次尾部与短循环
    回退；因此标量循环始终保留为语义 fallback。实现直接复用寄存器分配已着色
    的 phi 寄存器（无入/出搬运、无额外 push/pop），常量与 {0,1,2,3} lane 偏移
    放入 `.rdata` 常量池，乘法用 SSE2 `pmuludq` + `pshufd` 序列，归约水平求和
    后加回累加器；仅当表达式使用索引时才装载 lane 偏移常量。条件 preheader
    与常量上界 <128 的短循环跳过向量化，避免小循环只增体积不加速。
    `src/goa/asm.go` 同步增加 `movdqu`、`paddd/psubd/pmuludq`、
    `pshufd/shufps` 与立即数移位 `pslld/psrld/psrad/psrlq` 编码。
    正确性覆盖运行时上界 0..17（含所有 4 字节尾部）、有符号/无符号 32 位、
    负常量、移位/位运算/乘法、`-3*i+100` 常量上界 131 循环以及 COFF 对象链接；
    测试见 `TestCoreX64VectorReductionRuntimeBound`、
    `TestCoreX64VectorStoreOpsRuntimeBound`、`TestCoreX64VectorUnsigned`、
    `TestCoreX64VectorConstantBoundAndNegativeConst`、
    `TestCoreX64ObjectModeVectorLoop`、`TestCoreX64VectorEmitsSSE2Body`、
    `TestCoreX64VectorSkipsSmallConstantLoops`。
    选项控制：`buildCfg.optSet` 记录是否显式传入 `-O`，`-core-x64` 把
    `OptLevel/OptSet` 传入 `CoreX64Options`；未传 `-O` 保留默认开启，
    显式 `-O0/-O1/-Os/-Oz` 关闭向量化，`-O2/-O3/-Ofast` 开启（速度换体积）。
    A/B：输入 `array_sum` 两个运行时上界循环均被向量化，`.text` 207→480 B
    （另有 80 B `.rdata` 常量），速度 217→88 ms（clang `-Os` 186 ms）；
    toscc `sieve` 的 200 次清零循环向量化，`.text` 285→333 B，速度
    317→285 ms；其余 toscc 受影响循环均为 <128 的常量上界按启发式保持标量
    （`crc32` 64、`matmul` 64、`sort` 40），总 `.text` 1942→1990 B（比
    clang 2720 B 仍小约 27%）。这是有意的体积换速度取舍，未启用长期
    vector IR/自动向量化。
- 测试：`TestCoreX64RegisterAllocationPressure` 在 PE 与 COFF 对象路径运行
  12 个整数和 12 个 double 的循环轮换 phi（强制 GPR/XMM 压力与 spill）、
  跨调用浮点值保活及 helper 调用，结果 42；`TestSimplifyConditionsGVNAndDCE`、
  `TestSimplifyAlgebraicAndConstants`、`TestSimplifyCFGConstantBranches`、
  `TestSimplifyLICM`、`TestInlineSimpleCalls`、`TestSimplifyGEPIndexExtension`、
  `TestSimplifyLSRPtrInduction`、`TestSimplifyLSROffset`、
  `TestSimplifyLSRSkipsNarrowUnsignedIndex`、`TestSimplifyStoreToLoadForwarding`、
  `TestSimplifyMemoryDSEChain`、`TestSimplifyMemoryDSEConservativeAlias`、
  `TestSimplifyMemoryDSEDisjointGlobals`、`TestSimplifyMemoryCallBarrier`、
  `TestSimplifyConstantCasts`、`TestSimplifySignedPow2DivMod`、
  `TestSimplifyNarrowExtends`、`TestSimplifyTruncMasked`、
  `TestSimplifyTrivialPhiSameValue`、`TestSimplifyLinearize`、
  `TestSimplifyDiamondSelect`、`TestPruneUnreachableFunctions`、
  `TestSimplifyMergeLinearBlocks`、`TestSimplifyCFGMemoryForwarding`、
  `TestSimplifyCFGMemoryCallBarrier`、`TestSROASplitsStructFields`、
  `TestSROAUsesTargetLayout`、`TestSROARejectsDynamicIndex`、
  `TestSROARejectsPartialOverlap`、`TestSROARejectsEscapingAddress`、
  `TestSROARejectsMisalignedField`、`TestKnownBitsMaskFolds`、
  `TestKnownBitsComparisonFolds`、`TestKnownBitsSignedComparisonFolds`、
  `TestKnownBitsSignedUnknownSignRange`、`TestKnownBitsEqualityConflict`、
  `TestKnownBitsAShrToLShr`、`TestKnownBitsOptimisticLoopPhi`、
  `TestKnownBitsWide64AndNarrow`、`TestSimplifyDiamondBothArmsIfConvert`、
  `TestThreadBoolPhiDirectSwitch`、`TestThreadBoolPhiSplitsCondEdge`、
  `TestThreadImpliedCompareBranch`、`TestThreadImpliedCompareNoImplication`、
  `TestThreadImpliedCompareWideUnsigned`、`TestFoldPureLoopSum`、
  `TestFoldPureLoopUnknownBoundPreserved`、
  `TestFoldPureLoopDivisionByZeroPreserved`、`TestFoldPureLoopWideUnsigned`、
  `TestLSRAffineDynamicBase`、`TestLSRDecrementScaledIndex`、
  `TestDCERemovesDeadPhiCycle`、`TestCacheGlobalArrayBase`、
  `TestCoreX64FixedCallArea`、`TestLayoutBlocksPrefersFallthroughSuccessor`、
  `TestCoreX64I32LowWordRepresentation`、`TestCoreX64DirectCallReturn`、
  `TestCoreX64VectorReductionRuntimeBound`、
  `TestCoreX64VectorStoreOpsRuntimeBound`、`TestCoreX64VectorUnsigned`、
  `TestCoreX64VectorConstantBoundAndNegativeConst`、
  `TestCoreX64ObjectModeVectorLoop`、`TestCoreX64VectorEmitsSSE2Body`、
  `TestCoreX64VectorizationOptGating`、
  `TestCoreX64VectorSkipsSmallConstantLoops`
  校验条件折叠、常量代数化简、常量 cast 折叠、有符号 2 次幂 div/rem、窄扩展
  折叠、trunc 前冗余 mask、平凡 phi 折叠、仿射线性式规范化、菱形选择
  if-conversion（含双非空纯臂投机+select）、不可达函数裁剪（含全局函数指针
  保活）、线性块合并、跨块存储值转发与调用屏障、SROA 字段拆分/目标布局/保守
  拒绝、KnownBits 掩码/有符号无符号比较/乐观循环 phi/32 与 64 位泛化、
  布尔 phi 分支穿透（直接改边与拆分已有条件边）、嵌套比较分支推导
  （有符号/无符号/宽整数及不可证明保留）、纯循环具体求值（成功折叠/未知
  上界保留/除零保留/64 位无符号）、LSR 动态基址/缩放/递减索引、DCE 死 phi
  环清除、全局数组基址缓存（4 站点阈值）、GEP 索引扩展折叠、
  CFG 常分支/phi 修剪、简单函数内联、LSR（含窄无符号回绕跳过）、存储转发/DSE
  （含别名与调用屏障）、GVN、DCE 与循环不变量外提；x64 端到端
  `TestCoreX64LoopStrengthReductionUnsignedWrap` 验证无符号 32 位回绕循环
  语义正确，`TestCoreX64SignedPow2DivMod` 验证负被除数 div/rem 运行结果，
  `TestCoreX64LinearExpression` 验证仿射表达式运行结果，
  `TestCoreX64DiamondSelect` 验证条件选择运行结果，
  `TestCoreX64PromotesScalarAllocas` 接受提升后经 if-conversion 产生的 select，
  `TestCoreX64SROAPromotesLocalStructFields` 验证局部 struct 字段经 SROA +
  mem2reg 后无 alloca/load/store 且运行正确，
  `TestCoreX64FusedSelectCompareLiveness` 验证融合 select 的 cmp 操作数跨调用
  保持存活，`TestCoreX64DirectALUReusesSecondOperand` 校验直接目的 ALU 复用
  第二操作数、反向减法与 u32 零扩展省略，
  `TestCoreX64BitFields` 回归验证位域复合赋值，
  `TestCoreX64BranchFallthrough` 校验简单循环只剩回边一条无条件跳转；
  goa `isa_test.go` 校验 `movzx/movsx` 字节寄存器编码；全量
  goa/core/goc/frontend 测试通过。
- 基准对比（同一批无 libc 程序，预热后中位数）：
  - 初始分配前 → 当前 core：`sieve 603→200ms`、`compute 145→109ms`、
    `sort 366→85ms`、`fib 40→28ms`；`big` 体积 `31232→19456` 字节。
  - 对照 clang 23.1.4 `-Os`（同机，freestanding start stub；自定义 sort 使用
    MinGW CRT 提供所需栈探测）：clang/core 为 `sieve 59/200ms`、
    `compute 109/109ms`、`sort 26/85ms`、`fib 6/28ms`（clang 将 `fib(30)` 常量
    折叠）；除 compute 持平外 core 落后 clang 约 3.3x–4.7x，下一步继续补
    move coalescing、spill 槽复用与更激进的 CFG/分支块重排。

## toscc 标量 benchmark 对照（12 例，历史快照；当前表见 `bench/toscc/README.md`）

- 将 `TinyOS/toscc/tests/cases/` 的 12 个标量基准复制到 `bench/toscc/` 作为
  clang `-Os` 与 core x64 的对照语料；两者结果全部与 toscc 参考值一致
  （12/12）。clang 使用 23.1.4 `--target=x86_64-w64-windows-gnu -Os -nostdlib
  -Wl,-e,_start` 和最小 freestanding `_start`；core 使用 `goc.exe -core-x64`。
- **代码大小**按原始未缩放 `.c` 的 PE `.text` 节 `VirtualSize` 比较（不用被
  512B 对齐量化的总文件大小），单位字节：
  - 逐例 clang/core：arith 64/36、calls 160/149、crc32 240/231、
    fib 128/129、globals 192/210、ifexpr 80/52、loops 96/36、
    matmul 752/430、sieve 432/333、sort 400/312、spill 80/36、
    unsigned 96/36。
  - 总计：clang **2720 B**、core **1990 B**；core 总大小比 clang 小约 27%，
    clang 在 2 例更小（fib/globals），core 在
    arith/calls/crc32/ifexpr/loops/matmul/sieve/sort/spill/unsigned 更小
    （unsigned 由 if-conversion 暴露内联+常量折叠，212→36 B；sort 经布尔
    phi 穿透、直接 ALU、push/pop 与 LSR 到 312 B；fib 129 B 仅比 clang
    128 B 大 1 B；sieve 因 200 次清零循环 SSE2 向量化 285→333 B）。
- **速度**：每例把 `main` 改名为 `bench_main`，外层重复循环用
  `int (*volatile f)(void) = bench_main; ... acc += f();` 调用，避免 clang 把
  整个基准循环消除或外提；clang/core 使用同一份缩放源码。预热后 3 次中位数，
  单位 ms，越短越快；重复次数分别为
  48M/40M/600k/1300/10M/60M/14M/300k/660k/550k/2.5M/72M：
  - 逐例 clang/core：arith 56/55、calls 155/157、crc32 209/226、
    fib 141/218、globals 47/152、ifexpr 68/69、loops 118/19、
    matmul 48/107、sieve 191/285、sort 123/160、spill 7/7、
    unsigned 80/81。
  - core/clang 比值：arith 0.98x、calls 1.01x、crc32 1.08x、fib 1.55x、
    globals 3.23x、ifexpr 1.01x、loops 0.16x、matmul 2.23x、sieve 1.49x、
    sort 1.30x、spill 1.00x、unsigned 1.01x；两者 scaled 退出码逐例一致。
    volatile 调用阻止整循环消除，但 clang 仍会优化/常量折叠 `bench_main` 函数体
    （如 `fib(24)`、`spill`），这是真实优化差距的一部分。
- 循环旋转实验：按 P1 尝试把 header 条件克隆到 preheader/latch、header 变成
  phi+Br 的通用旋转（含 exit phi/外部直接使用 header phi 的合并）；正确性测试
  通过，但 A/B 结果明显变差：总 `.text` 2090→2217 B（calls 165→193、
  crc32 253→264、sieve 291→325、sort 328→374），速度也变慢（sort
  180→265 ms）。原因是 header phi 边复制在 entry/latch 被复制且引入额外分支。
  因此当前保留 fallthrough 布局、不启用该旋转实现。

## 输入驱动 benchmark（3 例，历史快照；当前表见 `bench/input/README.md`）

- 为降低 12 例闭式程序被 clang 常量折叠/向量化的口径失真，新增
  `bench/input/`：`array_sum.c`（volatile 运行时数组长度初始化+加权求和）、
  `sort_input.c`（volatile seed 初始化+插入排序+求和）、`calls_input.c`
  （运行时 n 的递归 fib）。clang 使用同版本 `-Os -nostdlib -Wl,-e,_start`
  与最小 `_start`，core 使用 `goc -core-x64`；缩放版通过 `-DSCALED` 启用
  文件内 `REPEAT=800000/300000/40000` 的 bench_main 调用循环，4 次中位数。
- 当前（clang/core，SSE2 向量化后）：
  - `.text`：array_sum 160/480、sort_input 608/343、calls_input 128/147 B
    （array_sum 另有 80 B `.rdata` 16 字节向量常量池）
  - 速度：array_sum 186/88 ms、sort_input 162/186 ms、calls_input 240/370 ms
    （core/clang 0.47x / 1.15x / 1.54x）
  - 两侧 unscaled/scaled 退出码逐例一致；array_sum 两个运行时上界循环均被
    SSE2 向量化，速度从 217→88 ms（已快于 clang），代价是 `.text` 207→480 B；
    sort_input 的 64 次求和循环是关键常量 <128，按启发式保持标量，体积/速度
    与标量基线一致。后续可继续扩展多指针点积/双 load 循环并评估代码体积。

## core-x64 goclib / 黄金用例补全

- 新增 `src/goc/corelib.go`：`-core-x64` 通过 `GenCoreModuleUnitWithLibrary`
  把 goclib 中从用户程序可达的函数（包括传递调用的库函数）、全局对象和原型
  并入 core 模块；原型合并保留 Win32 导入的 DLL 名，避免用户头文件里缺少
  inline DLL 信息时无法解析导入。沿用旧的 `SpecializePrintfCall` 常量格式特化
  （纯文本走 `fwrite`，简单 `%d/%s/%f` 走 `printf_lite`/`printf_lite_f`），
  避免一个 `printf` 把整套浮点格式机拖入模块。需要退出语义（`atexit`/
  `stdout`/`stderr`）时拉入 goclib `exit`，core x64 `_start` 改为调用
  `exit(main())`；`PruneUnreachableFunctions` 将 `exit` 作为根保活。
- core 前端补齐：`_Bool` 赋值/常量/自增自减归一化；枚举常量在表达式与静态
  初始化中的解析；移位表达式结果类型按左操作数提升（修复 `__ckd_oflow_signed`
  的算术/逻辑右移错误）；非变参函数通过 `va_list` 参数使用 `va_arg`；全局
  数组 brace 初始化支持结构体数组并按需回退 `constAggregateInit`；`(void)`
  强转、块作用域变量遮蔽、非 void 函数 fallthrough 的零返回兜底；可变参数
  调用与字符串/64 位字面量宽度修正。
- core 优化/后端修复（由黄金用例暴露）：GVN 不再沿支配树转发跨块 load（仅做
  基本块内 load CSE，跨块 must-available 由 `runCFGMemoryOpt` 负责），避免
  循环/分支存储后的陈旧值；`runCFGMemoryOpt` 对超大函数跳过；Dominators 改为
  按块序 bitset 迭代（`scope` 的 Simplify 29s→0.4s）；对 >400 值或 >64 块
  的大型 goclib 函数退化为全栈槽分配、peephole 跳过 >500 行函数，避免图着色/
  正则扫描拖慢编译。
- `goa` 修复 packed move 存储方向编码：`movdqa/movdqu [mem],xmm` 使用 7F，
  `movaps/movapd [mem],xmm` 使用 29（此前误编码成 load，导致 XMM callee-saved
  保存失效）；core x64 标量 alloca 槽按 8 字节布局（匹配旧 goc 的内联汇编/
  int 存指针前提）；i32→ptr 转换对直接来自 `PtrToInt` 的 SSA 值保留完整指针
  位（兼容 `goclib2` 的 `int s = "..."` 旧式写法）。
- 验证：全部 Go 模块测试通过；旧原生路径黄金用例 82 例 × `-O0/-O1/-Os`
  共 246/246 通过；`-core-x64` 黄金用例 82/82 通过（输出逐字节一致、退出码
  正确，编译/运行无超时）。当前 benchmark `.text`：toscc 总
  1620 B（比 clang 2720 B 小约 40.4%），input array_sum/sort_input/calls_input
  450/274/125 B。
- 已完成硬化（截至 ef883b8）：
  - 对象模式 goclib 多单元链接：`CoreLibrarySymbols` 把 core 模块里来自
    goclib 的函数/全局符号表传给 `goa.AssembleOpts.LibSyms`，COFF 的
    `.goc_lib:` 元数据让链接器把多个目标内联的同一库定义识别为同一份库
    而不是重复定义；新增 `TestCoreX64ObjectModeGoclibShared` 验证两个都调用
    `strlen` 的 core 对象可链接运行。
  - float mem2reg：`PromoteAllocas` 纳入 F32/F64 alloca（零初值用
    `VConstFloat`），double/float 参数与局部变量不再全部走栈槽；新增
    `TestPromoteFloatAllocas`。
  - 自动化 core-x64 黄金入口：新增 `tools/coregolden`（`cd tools && go run
    ./coregolden`），逐例 `-core-x64` 编译、运行、对比 `src/expected`，失败
    以非零退出；`unsupported` 映射保留给未来明确的临时跳过项。
  - VLA：块作用域 `T a[n]` lower 为 `malloc(n*sizeof(T))` 存入指针槽并按
    decayed pointer 类型绑定；块正常结束和 `continue`/`break` 越过作用域时
    插入 `free`（循环记录 `vlaMark`）；`corelib` 检测 VLA 自动拉入
    `malloc`/`free`；`vla_loop` 黄金通过，运行输出 `sum=691650`。
  - `_BitInt(N)` lowering：`convertType` 将 `_BitInt(N)` 表示为
    `ceil(N/64)` 个 i64 word 的数组（8 字节对齐地址对象）；新增
    `src/goc/corebig.go` 实现字面量、标量/大整数互转（`__goclib_bi_conv`）、
    `+ - * / % & | ^ << >>`、比较、一元 `- ~ !`、`++/--`、赋值/复合赋值、
    局部/聚合成员/数组元素初始化、条件表达式、按值函数参数与 sret 返回；
    `corelib` 检测 `_BitInt` 类型/字面量后自动拉入全部 `__goclib_bi_*` 辅助
    函数（`bitint.c` 自身的 `malloc/free` 依赖也进入可达闭包）。`bitint`
    黄金用例通过，`-core-x64` 黄金 82/82。
  - 修复 core x64 指针 `++/--` 步长错误：旧实现把 `sizeof(*p)` 当作 GEP
    元素下标，导致 `p++` 前进 `sizeof(*p)` 个元素（`unsigned int *` 前进
    16 字节而非 4 字节）；改为 GEP 下标 1/-1，暴露它的 `bitint.c` Knuth
    除法与字符串转换恢复正常；新增 `TestCoreX64PointerIncDecStride` 和
    `TestCoreX64BitIntArithmetic`。

### 大函数性能退化：后续优化计划

黄金用例接入 goclib 后，为控制编译耗时增加的三处保守阈值会让大函数生成代码明显变差。按下列顺序恢复，改前后用编译时间、栈帧与 `.text`/PE 大小、黄金用例及 benchmark 验收：

- **寄存器分配（`src/goc/coreregalloc.go`）**：当前 >400 值或 >64 块整函数退化为全栈槽，每个 SSA 值独占槽位。先改 bitset/worklist liveness 与增量干涉边；大函数不再一刀切退栈，按循环权重、使用次数和跨块存活挑选热点值做图着色（或先做线性扫描/贪心 spill），其余值留栈；`colorClass` 的 simplify/select 改为增量 degree + worklist，随后逐步提高并取消 400/64 阈值。
- **发射层 peephole（`src/goc/corepeephole.go`）**：当前 >500 行函数整体跳过，且每轮全量重算 liveness、每次只改一处并从 0 重扫。改为 worklist/单遍局部重试，只在必要时重算受影响基本块的 liveness；取消 500 行硬跳过；过渡方案是大函数只跑不依赖 `liveOut` 的局部规则（copy-op-copy、mov+add→lea、load-use 折叠、inc/dec 等）。
- **CFG 内存优化（`src/core/memcfg.go` 的 `runCFGMemoryOpt`）**：去掉 `len(fn.Blocks) > 48 || len(keys) > 24` 的直接跳过，改用稀疏 key 状态和 worklist 数据流（保留 must-available、store/call 屏障和屏障处的状态收敛）；验收分支/循环存储转发、`atan/cbrt/fmtexp` 不挂起且输出正确。
- **GVN 边界**：保持 `runGVN` 只做基本块内 load CSE，不恢复沿支配树的跨块 load 转发；跨块转发只由修正后的 `runCFGMemoryOpt` 负责，避免循环/分支 store 后的陈旧值。
- **聚合拷贝 lowering（已完成，`db8851d`）**：`printf("%.2f")` 原先 PE 411,648 B（`.text` 410,210 B），`bi_to_digits` 的 `bi t = *x`（5164 B）逐字节展开成约 5,168 组 load/store、6.3 万行汇编并整函数全栈槽（129 KB 栈帧）。现改为小对象 8 字节块 + 字节尾巴内联、大对象走共享字节循环 helper；同程序 PE 降到 50,176 B（`.text` 48,920 B，已小于旧后端 74,752 B），`bi_to_digits` 降到约 138 行，栈帧约 5 KB，多值浮点格式化输出与旧后端逐字节一致。剩余大函数退化主要来自 `vfmt`（约 4,127 行）、`tf128_fmt`（约 1,699 行）、`double_to_hex`（约 1,156 行），继续由上面的 regalloc/peephole/CFG 阈值改进处理。

### core-x64 PE 体积与按需链接实测

- 当前工作区 `-core-x64` 单文件整程序编译。文件大小是 512 B 对齐后的 PE 字节数，节大小取 `objdump -h` 的 VirtualSize：

  | 程序 | core 文件 | core `.text` | 旧后端文件 | 旧后端 `.text` |
  |---|---:|---:|---:|---:|
  | `int main(void){return 0;}` | 1,536 B | 28 B | 1,536 B | 89 B |
  | `printf("hello\n")` | 3,584 B | 2,246 B | 6,656 B | 5,388 B |
  | `printf("n=%d\n", argc)` | 3,584 B | 2,354 B | 11,264 B | 10,212 B |
  | `printf("%.2f\n", 3.25)` | 50,176 B | 48,920 B | 74,752 B | 72,277 B |
  | `bench/toscc/sieve.c` | 1,536 B | 277 B | 2,048 B | 689 B |
  | `bench/input/array_sum.c` | 1,536 B | 450 B | 2,048 B | 525 B |

  `printf("%d")` 的 PE 文件虽仅 3,584 B，但 `.bss` 有 0x18008（Windows argv 缓冲），SizeOfImage 114,688 B；`%.2f` 经聚合拷贝 lowering 后 PE 已降到 50,176 B，`.bss` 为 0x2238，较大函数主要剩 `vfmt`/`tf128_fmt`/`double_to_hex` 的阈值退化。
- **已做的前端按需裁剪**：`src/goc/corelib.go` 的 `attachCoreLibrarySyms` 从用户 AST 做符号扫描和传递闭包，只把用到的 goclib 函数/全局对象/原型并入 core 模块；`PruneUnreachableFunctions` 再删除不可达定义。`printf` 常量格式特化把纯文本导向 `fwrite`、简单整数导向 `printf_lite`，避免拉入整套浮点格式机。因此单文件整程序 PE 只含可达的 goclib 代码（`return 0` 仅 28 B `.text`，不会带入 printf/malloc）。
- **实现前的链接期限制**：独立 `-c` 的每个目标会把该翻译单元需要的 goclib 函数内联进自身并写入 `.goc_lib:` 元数据；`gocld` 遇到重复库符号只保留第一个符号定义（`img.deduped`），不会删除后一个目标 `.text` 中已并入的字节（无归档 `.lib/.a` 成员抽取，也无 `--gc-sections` 级段回收）。实测两个都调用 `printf("%d")` 的单元各约 0x7bb `.text`，三对象链接后 `.text` 为 0x101e（近似两份之和）；两个都调用 `strlen` 的单元也各带一份 `strlen`。链接期函数级 GC 已按下节计划落地（见实现记录）。

### 按需链接与重复库代码消除计划

当前只有前端可达闭包，没有链接期按需抽取；按以下顺序补齐，先从收益最大的 COFF 对象路径开始：

1. **函数分段 + COMDAT/段级 GC（优先）**
   - `goa` COFF 输出：让 core x64 的函数按函数分节（`.text$<name>` 或 `.text.<name>`，`IMAGE_COMDAT_SELECT_ANY`，COMDAT aux 记录 selection 与关联段），至少覆盖 goclib 函数；静态数据同样按依赖分节，或在 `.rdata/.data` 中通过重定位保活；同步补齐 COFF 段表、重定位和 `goa` 测试。现有 `coffwrite.go` 整段 `.text` 输出需要扩展，不要改坏 ELF 路径。
   - `gocld` COFF 合并：解析 COMDAT 并按签名/符号名去重副本；生成可执行文件时以 `_start`/`main`、导入表、全局函数/数据指针初值、需要导出的符号为根，沿重定位建立可达性，布局前丢弃未引用段（含未被引用的库函数和死用户函数）；`-c` 产出的可重定位对象保持完整，不做裁剪。无 COMDAT 的旧对象继续走现有 `.goc_lib:` 符号去重和整段合并路径，保证兼容。
   - 验收：两个都调用 `printf("%d")` 的单元链接后 `.text` 从当前两份之和降到单份；两个 `strlen` 单元只保留一份；覆盖跨目标函数指针/全局数据引用、Win64 重定位、`TestCoreX64ObjectModeGoclibShared`、全部 `gocld` 测试、`-core-x64` 黄金 82/82；记录 PE 文件大小、`.text` 与链接耗时。
2. **库对象按需抽取（中期，可选）**
   - 若后续需要真正的独立库链接，把 goclib 按函数或小组预编译成 COFF/ELF 归档/库对象，前端只发未解析符号，链接器按成员抽取；需要同时处理 Windows/Linux 两套平台库、库内静态状态归属，以及 `corelib.go`/`CoreLibrarySymbols`/`gocld` 的输入格式。短期先完成第 1 项，避免改变单文件整程序的前端可达闭包与编译耗时。
3. **多文件路径约束**
   - `goc a.c b.c` 经 `common.Translate` 合并后只计算一次 goclib 可达闭包并生成单模块，不应退化为逐 TU 复制；用测试固化该行为，并在 CLI 帮助/计划中明确它与 `-c` 多对象路径在体积上的差异。

**实现记录（链接期函数级 GC 已完成，行为等价版本）**：

- 采用 `gocld` 侧按函数符号切分对象 `.text` 的方案，不改变 `goa` 对象格式。`coffmerge.go` 合并 COFF 对象时用顶层函数符号划定 `Image.textChunks`（跳过 section symbol 与含 `.L` 的基本块标签）；新增 `src/gocld/gctext.go`，以 `img.Entry`、非代码区 fixup（`.data`/`.rdata` 全局函数指针、跳转表、`.pdata` 等）为根沿重定位做可达性分析，删除不可达 chunk 与重复库定义对应的 chunk，并压缩 `.text`。被删 chunk 的符号移除；指向被压缩区间的 fixup 同步改偏移，section-base+addend 或跨 chunk 的目标改写为映射到新偏移的合成锚点符号；`UWRecs` 同步更新。`BuildPE`/`BuildELF` 入口调用该 pass。
- 当前边界：`-c` 生成的可重定位对象仍完整保留本 TU 的 goclib 副本（不做对象内裁剪），COMDAT/函数分段对象格式和库归档按需抽取仍留作后续增强；`.rdata/.data` 的顶层数据块回收已按下方记录补齐。
- 验证：`gocld` 全测通过（新增 `TestGCTextDropsUnreachableAndDuplicateLibraryCode`，覆盖入口可达、数据段函数指针根保活、死函数删除、重复 `.goc_lib` 函数副本删除）；`goa` 全测通过；`src/goc` 的 `TestCoreX64Object*`、`TestCoreX64Golden`、`TestCoreX64ObjectMode*` 通过。实测两个都调用 `printf("%d")` 的单元加 main 链接：PE 5632 B -> 3584 B，`.text` 0x101e(4126 B) -> 0x88a(2186 B)；两个 `strlen` 单元加 main：`.text` 0x13a(314 B) -> 0x10f(271 B)；输出正确。`goc -core-x64 lib.o main.c` 混合链接（函数指针全局初始化 + 死函数）运行输出 `9`、PE 3584 B；`goc -core-x64 a.c b.c` 整程序路径输出正确、PE 3584 B。

**实现记录（链接期 `.rdata/.data` 数据块 GC 已完成）**：

- 仍不改变 `goa` COFF 对象格式：`coffmerge.go` 在合并 `.rdata/.data` 时，直接用该 COFF 节的顶层非 section 符号（跳过 `.L` 局部/块标签与空名/FILE/越界符号）按地址排序划分半开 `dataChunk`，写入 `Image.dataChunks`；无符号的填充字节始终保留。这样避免把数组内部标签切成可被错误删除的碎片。
- 新增 `src/gocld/gcdata.go`：`gcData()` 在 `gcText()` 之后、布局之前运行。它以存活 `.text` 及固定区域的 fixup 为根，沿数据块自身的 relocations 做数据块图可达性传播；`G_goc_tls_index` 作为 PE TLS 头直接使用的符号额外保活。删除死块及其内部符号/fixup 站点，并把跨块引用/节相对引用改写到按新偏移生成的 `__gclink_danchor_<sect>_<hex>` 锚点；必要时推断 REL32 指令 trailer 调整 addend。任何无法安全重映射的 fixup 会放弃整次压缩并保留原 image，不会生成损坏链接结果。保留块按原偏移的 2 的幂对齐（上限 16 字节）插零填充；`pe.go` 合并数据段的 `.data` 起始偏移由 8 字节改为 16 字节对齐。`BuildPE` 与 `BuildELF` 均在 `gcText()` 后调用 `gcData()`。
- 验证：新增 `TestGCDataDropsDeadAndDuplicateData`（入口代码保活、data→data 指针链、死链删除、重复库数据删除、符号偏移更新）与 `TestGCDataPreservesChunkAlignment`（压缩后 16 字节对齐块仍保持对齐）；`gocld`、`goa` 全测及 `src/goc` 的 `TestCoreX64Object*`/`TestCoreX64Golden`/`TestCoreX64ObjectMode*` 通过。真实对象链接：`dead_data.c`（含 4 KB 未引用 `dead_blob`）单对象 PE 7680 B -> 3584 B，`.data` 0x10d1 -> 0xd1，可执行文件中不再含 `DEADMARK`，运行输出正确；带静态数组/结构体/死数据的 `gc_cases.c` 链接 PE 5632 B -> 3584 B、`.data` 0x929 -> 0x129、死数据 marker 消失且输出一致。

**实现记录（聚合拷贝 lowering 与 gctext 内联汇编标签修复）**：

- `src/goc/coregen.go` 新增按需创建的内部静态 helper `aggCopyHelper`：签名 `void(dst *i8, src *i8, n i64)`，字节前向循环；`emitAggregateCopy` 对 ≤32 字节对象内联 8 字节块拷贝 + 字节尾巴，>32 字节生成一次 Call，避免大结构体赋值展开数千 IR 指令并触发大函数退栈。helper 名称带 unit 前缀并查重，避免多对象链接冲突。
- `src/goc/corelib.go` 的 `typeHasBig` 改为带 visited 集合的 DFS，避免递归类型（自引用结构体）扫描无限递归（递归结构体的 core 类型转换仍未支持，另见后续）。
- `src/gocld/gctext.go` 的 `coffTextFuncStarts` 改为跳过所有含 `.` 的局部标签，而不只跳过含 `.L` 的标签：goa 也会把内联汇编局部标签限定成 `func.next_arg` 这种形式，之前会把 `__goc_core_get_args` 从函数中间切开，链接期 GC 丢掉后半段，对象模式 `argc/argv` 运行访问异常；新增 `TestGCTextIgnoresDotPrefixedLocalLabels` 固化。
- 验证：`src/gocld` 全测、`src/goc` 全包测试（约 323s，含新增 `TestCoreX64LargeAggregateCopy` 大小 137 字节结构体 + 自身赋值、PE 与 COFF 对象路径）通过；`printf("%.2f\n", 3.25)` 输出 `3.25`、PE 50,176 B（`.text` 48,920 B），多值浮点格式化（含 `%f/%e`、负数、0、极大/极小数）与旧后端输出完全一致；137 字节结构体复制程序直接编译与对象链接输出与旧后端一致。

**实现记录（大函数热点值着色与局部 peephole，`aeeea3e`）**：

- `src/goc/coreregalloc.go` 不再对 >400 值或 >64 块函数整函数退栈：新增 `selectCoreHotValues`，用 CFG 循环权重累计每个值的定义/使用/phi 入边权重，最多取 `maxColorValues = 600` 个热点值走原有图着色，其余值保持现有栈槽路径；输出顺序恢复原始 `fn.Values` 顺序，保证确定性。小函数行为不变。
- `src/goc/corepeephole.go` 对 >500 行函数不再整体跳过：新增 `peepholeFuncLocal`，依次执行 `foldAlignPad` 及不依赖 liveness 的 `matchMovAddLea`、`matchGepBaseFold`、`matchIncDec`、`matchBranchFold` 局部规则，单遍线性处理（重写后回退一位以允许与上一行组合，全部规则严格缩短或一次性 add/sub→inc/dec，不会循环）。
- 验证：新增 `TestCoreX64LargeFunctionHotValuesAndLocalPeephole`（360 个链式变量 + 360 次累加 + 40 个条件分支，覆盖 >600 值、>64 块、>500 行三条路径，直接运行退出码正确）；`src/goc` 全包测试通过（`go test -count=1 -timeout 20m .`，439.814s；改动前 323.210s，耗时增长来自大函数也进行着色/局部 peephole，属于体积换编译时间，后续可再按预算调优）；`bigfunc.c`（420 个链式变量）core PE 18,944 B→16,384 B、退出码与旧后端一致（103）。`printf("%.2f\n", 3.25)` PE 50,176 B→30,720 B（`-core-x64` 编译 3 次约 1.56–1.94s，改动前约 1.12–1.15s）；`float_many.c` PE 31,232 B、输出与旧后端 diff=0；生成汇编约 11,050 行→9,017 行（600 值无 peephole 时 31,232 B，400 值约 34,304 B，800 值约 29,696 B）。

**实现记录（CFG 跨块内存转发改为稀疏 worklist，`0e3d9a4`）**：

- `src/core/memcfg.go` 删除 `len(fn.Blocks) > 48 || len(keys) > 24` 的整函数跳过，并重写 `runCFGMemoryOpt`：状态从「每块一整套 key 的 dense map（含 top/bottom 哨兵）」改为稀疏 map，**缺失 key 即 bottom**，只保存当前路径上已 concrete 的 `key -> (value, typ)`；初始 top 通过 worklist 中尚未处理的块/前驱隐式实现（未处理前驱不约束交汇），标准 forward must-available 工作列表从 entry 出发，只在块 out 状态变化时把后继入队，直到不动点，不再受 512 轮固定上限影响。
- 交汇 `meetMemStates` 只遍历较小 map 求交集（仅两边同 key 且同 value 类型/简化键才保留），`memStatesEqual` 做稀疏比较；`OpCall`/`OpInlineAsm`/volatile 访问清空 map 代替逐 key 清零；store 清除 may-alias 时只遍历当前活跃的稀疏 key，不再遍历全部函数 keys。
- 修复/保持语义：入口状态为空（bottom），循环回边经 meet 会把只在一路存储的值收敛掉，避免循环/分支 store 后使用陈旧值；`load` 转发仍只针对非 pointer 标量；调用/内联汇编/volatile 仍是屏障。
- 验证：`src/core` 全测通过（新增 `TestSimplifyCFGMemoryLoopStoreNotForwarded` 覆盖循环体内 store 后出口 load 不被转发、`TestSimplifyCFGMemoryBranchDifferentStoreNotForwarded` 覆盖两分支 store 不同值时交汇不转发、`TestCFGMemoryLargeFunctionForwarding` 用 61 块 + 26 个 alloca 独立 key 验证超过旧阈值仍转发）；`src/goc` 全包测试通过（`go test -count=1 -timeout 20m .`，394.558s，含新增大函数用例）；`gocld`、`goa` 全测通过；82/82 core-x64 黄金用例（含 `mathlib`、`mathlib2`、`fmtexp`、`fmt`、`printf` 相关）通过，无编译超时/挂起；重新构建的 `goc -core-x64` 编译 `printf("%.2f\n", 3.25)` 仍为 PE 30,720 B、运行输出 `3.25`，耗时约 1.62s。

**实现记录（全函数图着色、全量 peephole、XMM/常量池与自动短跳转，95b1ef5）**：

- `src/goc/coreregalloc.go` 重写为全函数 Chaitin-Briggs 图着色：按块维护 SSA liveness 的 bitset use/def 传递集合，干涉关系用 bitset 矩阵，simplify/select 用 degree 工作队列；不再对大函数按 600 值热点预算退化（`vfmt`/`tf128_fmt`/`double_to_hex` 等全值参与着色，未着色值仍留栈槽）。保留 phi move/操作数提示偏置着色与循环权重 spill 代价；XMM 值同步由分配器直接着到 XMM 寄存器。
- `src/goc/corepeephole.go` 取消 >500 行函数的局部规则跳过，所有函数走完整 liveness 驱动 fixpoint：每轮批量执行互不冲突重写、liveness 传递用 bitset；新增共享 epilogue 合并（`foldSharedEpilogues`）、共享分支体合并（`foldSharedBranchBodies`）、比较链折叠为范围检查 + 64 位成员位图测试（`foldSharedBranchSets`）、`setcc+movzx` 前置 xor（`foldSetccMovzx`）、`mov+movsxd` 合并为 `movsxd dword [mem]`（`foldMovsxdLoad`）、冗余自拷贝与 load-selfmov 间隔折叠（`foldRedundantSelfMovs`/`foldLoadSelfMovGap`），并保留 copy-op-copy、mov+add→lea、load-use、inc/dec、地址折叠等局部规则。
- core 中端：`src/core/mem2reg.go` 支持同宽指针 bitcast 别名下的标量 type-punning 提升与 float alloca；`src/core/memcfg.go` 增加 fresh alloca 的流敏感逃逸状态（未逃逸局部 alloca 不被未知指针 store 误杀，稀疏 worklist + escape meet）；`src/core/memopt.go` 规范化零偏移 GEP 基址；`src/core/simplify.go` 的 GVN 不再跨块共享整数比较，避免强制 setcc/movzx 物化；新增 `src/core/loadcse.go` 做跨块 must-available 标量 load CSE（循环回边和 store/call 屏障保持保守）。
- `src/goc/corex64.go` / `vecx64.go`：XMM 值直接着色与寄存器间 XMM↔GPR 位转换（`emitBitCast`/`loadRawBits`，movq/movd）、F32/F64 浮点常量池去重进 `.rdata`、`prepareFrame` 按访问密度排序栈槽以让热点访问使用 8 位 rbp 位移、`OpCondBr` 直接 test 着色、变参浮点参数先物化再寄存器拷贝、整数/浮点 cast 更紧凑序列。
- `src/goa/asm.go` / `api.go`：`AssembleSource`/`AssembleObject`/`AssembleWithObject` 启用 `autoRelax`，对同函数内以 `.` 开头的局部标签迭代尝试 rel8（`jmp` 5→2、`jcc` 6→2，最多 32 轮；只松弛同 section 局部标签，跨函数/全局符号保持 rel32）；低层 `NewAssembler().Assemble` 保持默认不启用，保留 `TestRel32Unaffected` 的显式 rel32 契约；新增 `src/goa/relax_test.go` 覆盖近跳转松弛、远跳转及全局目标保持 rel32。
- 验证与结果：`src/goc` 全包测试通过（`go test -count=1 -timeout 20m .`，339.760s）、`src/goa`（含新增自动松弛单测）、`src/core`、`src/gocld` 全测通过；`tools/coregolden` 82/82 通过；临时构建的 `-core-x64` 编译器编译 `printf("%.2f\n", 3.25)` 输出 `3.25`，PE **19,968 B**、`.text` **18,850 B**（上一轮 opt26 为 PE 22,528 B/`.text` 21,320 B；clang `-Oz` 基线 PE 23,040 B/`.text` 11,168 B，当前 PE 小 3,072 B，`.text` 约为 clang 的 1.69×）。多文件 `a.c b.c` 直接编译与分别 `-c` 后链接均运行输出 `42 3.25`。

**实现记录（XMM/调用参数着色扩展、浮点比较分支融合与栈槽 RMW peephole）**：

- `src/goc/coreregalloc.go`：把调用操作数从笼统的 `crossesCall` 拆出 `callArgXMM` / `callArgGPR` / `callArgIndirect`——真正活过调用的值仍只能用 callee-saved；仅作为调用实参的值使用更窄调色板：GPR 直调用 `r10+r11+callee`、间接调用 `r11+callee`（间接调用目标先装载到 r10，r8/r9 会被后续参数覆盖），XMM 为 `xmm4+callee`（xmm1-xmm3 会被后续浮点实参写入）。新增 `extraXMM` 参数：`-Oz`（`!g.vectorize`）下非跨调用值可用 xmm1-xmm4，默认/向量化开启时退回旧调色板以避免与 `vecx64.go` 的 xmm1-xmm4 向量 scratch 冲突。保留 remat 跳过（`skip` map）避免重复分配常量地址/浮点常量。
- `src/goc/corex64.go`：`emitFCmp`/`emitFusedFCmpCondBr`/`emitFloatBinary` 的第二 scratch 从 xmm1 改为 xmm0/xmm5 组合，与 `moveToLoc` 的 xmm5 scratch 不重叠；新增 `fusedFCmpForTerm` 与 `emitFusedFCmpCondBr`，将相邻 FCmp+CondBr（单 use、谓词 Oeq/Eq/One/Ne/Olt/Ole/Ogt/Oge）直接降为 `ucomisd/ucomiss + jcc`，Oeq/One/Olt/Ole 显式 `jp false` 处理 NaN unordered，带 phi 时用局部 trampoline 完成 edge copies，不再物化 `setcc/setp/or/movzx/test`。保留 `-Oz` 对大函数帧槽密度排序与栈探测逻辑（r11 仅在 prologue 栈探测中使用，早于参数值装载）。
- `src/goc/corepeephole.go`：`foldSharedEpilogues` 通用化，除 `mov rsp,rbp; pop rbp; ret` 外也折叠以 `pop`/`add rsp`/`movdqa [rbp...]` 结尾的多返回 epilogue（要求 ret 前至少两条 tail 指令），重复 epilogue 改为 `jmp .Lepi_<fn>`；新增 `matchLoadRMWStore` 将 `mov R,[rbp-N]; inc/dec/add/sub R,imm; <独立指令>; mov [rbp-N],R`（R 在 store 后死亡、间隙不碰 R/内存）折叠为内存目的操作，`matchStackNoopStore` 删除把刚读出的同一栈槽值原样写回的冗余 store（R 在间隙未改且死亡时连 load 一并删除）。
- `src/goa/asm.go`：`fixupMem` 携带 `Fixup.addend` 保存 `memSymOff`，修复 `[rip+sym+off]` 表达式中 addend 丢失。
- 验证与结果：`src/goa` 全测通过；`src/goc` 全包测试通过（`go test -count=1 -timeout 15m .`，383.132s；共享 epilogue 合并重复 `add rsp` 后把 `TestCoreX64FixedCallArea` 的旧断言 `adds>=3` 调整为 `subs==3 && adds>=2`，仍能捕获逐调用栈调整）；`printf("%.2f\n", 3.25)` 输出 `3.25`，对象 `.text` 0x48ff = **18,687 B**、PE **18,944 B**、指令 **5,019**（上一轮 95b1ef5 为 `.text` 18,850 B / PE 19,968 B / 指令约 5,100；clang `-Oz` 基线 `.text` 11,168 B，当前约 1.674×，PE 仍小于 clang 的 23,040 B）。rsp 帧释放 rbp 在叠加 FCmp 融合等改动后仍比 rbp 帧多约 56 B（`[rsp+disp8]` 的 SIB 编码抵消收益），已完整回退；只保留通用 epilogue 折叠。

**实现记录（CondBr 单边 phi 快速路径与跨调用 caller-saved 活跃区间）**：

- `src/goc/corex64.go`：普通（非融合 ICmp/FCmp）`OpCondBr` 增加单边 phi 快速路径——若真边没有 phi，直接 `jnz trueLbl`，假边 phi 拷贝走 fallthrough（必要时 `jmp falseLbl`）；若假边没有 phi，对称地 `jz falseLbl` 并在 fallthrough 发射真边拷贝。只有两边都含 phi 时才生成 `.Lcf_*` 假边 stub，消除了 `jz .Lcf_N` + `.Lcf_N: jmp block` 的空 stub。该步使 `printf("%.2f")` 对象 `.text` 0x48ff → 0x48f3（18,675 B）、指令 5,019 → 5,012。
- `src/goc/coreregalloc.go`：新增 `coreCrossGPRPalette`（非易失 GPR 优先，后接 r8-r11）与 `coreCrossXMMPalette`（非易失 XMM 优先，后接 xmm1-xmm4）；活性反向扫描 `OpCall` 时记录每个调用点 live-across 的值（`callLive`），并累加 `saveCost[id] += 2*w`。满足 `cost[id] > 4*saveCost[id]` 且不是调用实参/间接调用目标（XMM 还要求 `extraXMM`）的跨调用值才允许使用含 caller-saved 的调色板；实际着色为 r8-r11/xmm1-4 时记入 `callSpill` 与对应调用点的 `callSaves`，其余仍只用 callee-saved（无 save 开销）。
- `src/goc/corex64.go`：`prepareFrame` 为 `callSpill` 值分配 8 字节专用保存槽；`emitCall` 在参数装载/调用之前按值保存（GPR `mov`、float `movss/movsd`），在调用结果规范化并写回之后逆序恢复，因此结果写回/`canon` 可临时占用 caller-saved 寄存器而不影响恢复；`directRet` 路径也执行恢复。阈值实验：k=1 时 `fmt` 产生 15 对 save/restore、`.text` 0x48d7（18,647 B）；k=3/4/6/8 时 `fmt` 实际 0 对 save/restore、`.text` 0x48a7（18,599 B）——此时收益来自 `allowCallerCross` 增大相关值的调色板宽度、改变 simplify/着色顺序后得到更短编码，最终保留 k=4。
- 验证：新增 `TestCoreX64CallerSavedAcrossCall`（8 个循环携带累加器竞争 7 个 callee GPR + 间接调用，断言 `call r10` 前后存在成对 `mov [rbp-N], rX` / `mov rX, [rbp-N]` 并运行校验退出码 212）；另以 11 个双精度累加器手工验证 XMM 路径 `movsd [rbp-8], xmm1` / `movsd xmm1, [rbp-8]`，输出 `67` 与 clang 一致。`src/goc` 全量测试通过（`go test -count=1 -timeout 15m .`，351.279s），`src/goa` 全测通过。最终 `printf("%.2f\n", 3.25)` 输出 `3.25`，对象 `.text` 0x48a7 = **18,599 B**、PE **18,944 B**、指令 **5,014**（较 2a98440：`.text` -88 B；与 clang `-Oz` 基线 `.text` 11,168 B 相比约 1.67×，PE 仍小 4,096 B）。

**实现记录（IR 条件表示 / LICM / 比较分支融合与 RA phi 合并）**：

- `src/goc/coregen_expr.go`：控制流上下文直接生成 i1 比较，新增 `evalCompareRaw`/`evalLogicalRaw`，`if/while/for/&&/||/!` 不再把比较 zext 成 i32 再 `toBool` 还原（`_BitInt` 比较仍走大整数 helper）；消除大量 `sete/test/jcc` 链。
- `src/goc/corex64.go`：比较分支融合允许比较指令与终结符之间仅隔非发射的 `alloca`（`cmpAdjacentToTerm`），修复入口块有局部数组时 `ICmp+CondBr` 无法融合的问题；同时修复 FCmp 分支融合的 NaN 语义：`!=`（One/Ne）无序时应走 true，`==`/有序比较仍拒绝无序（修复 `fpcmp`/`mathlib` 的 NaN 回归）。
- `src/core/simplify.go`：LICM 不再提升 `icmp/fcmp` 到循环外（避免把可融合的廉价比较变成长生命周期 bool 后 spill）；CFG 线性合并允许前驱块带 phi（后继仍要求无 phi、单前驱）。
- `src/goc/coreregalloc.go`：图着色后增加 phi 边的局部 recoloring 合并（允许调色板且无冲突邻居时把 phi result/incoming 改同色），减少 phi edge `mov`。
- 验证：`src/goc` 全量测试、`src/core`/`src/goa`/`src/frontend`/`src/gocld`/`tools` 测试通过；`coregolden` 82/82；相对 1304177，`printf("%.2f\n", 3.25)` 的 `.text` 17,500→17,164 B（-336 B）、PE 18,944→18,432 B；`vfmt` 指令 1530→1491、`__goclib_tf128_fmt` 680→653、`__goclib_double_to_hex` 380→365。新增 `TestCoreX64FusedCompareWithEntryAlloca`、`TestCoreX64FusedFCmpUnorderedBranch`。toscc 总 `.text` 1434 B、input `array_sum/sort_input/calls_input` 422/241/113 B 保持不回退。
- 新增 `-core-no-peephole`（`CoreX64Options.NoPeephole`）临时关闭最终汇编 peephole，按“先 IR/no-peephole 分析、再开 peephole 复验”的流程评估 IR 优化。据此新增 `foldImpliedSelects`：单条件前驱块内若 select 使用同一条件（包括 GVN 不跨块共享而保留的等价 `icmp` 定义），直接选择对应边方向的臂，消除 else-if if-conversion 留下的重复 `cmp`+`cmov`。no-peephole 下 `vfmt` 汇编 7202→7182 行，开 peephole 后 6062→6045 行，`.text` 17,164→17,108 B（0x42d4）；新增 `TestSimplifyImpliedEdgeSelect`。
- `src/goc/corex64.go`：新增 `spillValueLiveBlocks` 做 CFG 级 SSA 活性分析，`prepareFrame` 对活跃基本块集合不相交的 8 字节标量 spill/callSpill 槽做共享复用（局部数组 alloca 仍独立分配），减少栈帧大小和 `[rbp]` 位移编码；`printf("%.2f")` `.text` 17,108→16,986 B（0x425a），no-peephole/peephole 行数保持 7182/6045，黄金 82/82，toscc/input benchmark 不回退。
- `src/goc/corex64.go`：`emitStore` 对能编码的整数/空指针常量直接发射 `mov <width> [mem], imm`（64 位仅在 imm32 符号扩展可表示时，零值宽 store 仍走异或寄存器以缩短编码），不再先物化到 rax 再写入；no-peephole 下 `printf("%.2f")` 汇编 7182→7064 行，开 peephole 后 6045→6044 行，`.text` 16,986→16,984 B，toscc/input benchmark 保持不变。另试验把 RA 着色后 recolor 合并从 phi 对扩展到所有 operand/result hint 对：`printf("%.2f")` `.text` -31 B，但 toscc/input 小 benchmark 回退 +10/+7 B，未保留。
- `src/goc/x64sel.go`（薄 pre-RA 选择层第一步）：新增 `x64Selection`/`buildX64Selection`，在寄存器分配前统一决定 CondBr/Select 的 compare 融合（`fusedCmp`）。RA 的 `opsOf` 直接消费该计划延长比较操作数生命周期，因此同块内非相邻的 compare（可跨普通指令/调用）也能在终结符处发射，不再依赖 alloca 相邻限制；emitter 只读取同一计划。`printf("%.2f")` `.text` 16,984→16,907 B（0x420b）、peephole 汇编 6044→6033 行、no-peephole 7064→7054 行；toscc 总 `.text` 1434→1428 B，input 422/241/113 B 不回退。新增 `TestCoreX64SelectedCompareAcrossCall`。
- `src/goc/x64sel.go`：pre-RA 选择层扩展同块连续整数 `select` 组的共享比较（`emitCmp`）：同一 `icmp` 的所有使用都在该连续组内时，首个 select 发射 `cmp/test+cc`，后续 select 直接复用 flags（中间只有 mov/lea/cmov/store 等不改 flags 的发射）；浮点 select 显式排除在 compare 融合外。`printf("%.2f")` `.text` 16,907→16,870 B（0x41e6）、peephole 6033→6021 行、no-peephole 7054→7036 行，toscc/input 不回退；新增 `TestCoreX64SharedSelectCompareFlags`。
- 多后端 MachineIR 第一层：新增 `src/core/machine`（`goc/core/machine`）轻量 MachineIR：虚拟寄存器/寄存器类、显式 SSA phi、目标相关操作码、稳定文本打印、基本 verifier、`Stats`，以及共享 pass `CopyPropagate`/`DeadCodeElim`。
- 新增 `src/core/riscv`（`goc/core/riscv`）：把 32 位 core IR 降为 RV32 MachineIR（整数/指针/控制流/load/store/GEP/phi/select/call/switch 与 compare 分支融合；`OpCondBr` 直接消费比较生成 `condbr.lt` 等；浮点/i64/varargs 明确报错）。新增 `GenCoreModuleTarget` 支持非 x64 target；CLI 新增 `-emit-riscv-mir`（dump RV32 MIR）和 `-riscv-mir-opt`（运行共享 `machine.Optimize` 并在 stderr 输出 pass 前后统计）。
- 共享 MachineIR pass 扩展：`LocalCSE`（块内纯指令 CSE，含 `li/la` 重复）、`FoldTrivialPhis`（同源 phi 传播）、`SimplifyBranches`（相同目标/常量条件分支折叠），并由 `Optimize` 迭代到不动点。实测 `bench/toscc/matmul.c` RV32 MIR：`instr 77→70`、`moves 3→0`、`phis 17→17`；`bench/input/array_sum.c`：`instr 32→30`、`moves 1→0`；`calls.c` 也可成功 lower。验证：`goc/core`、`goc/core/machine`、`goc/core/riscv`、`goc` 的 `TestCoreX64*`/`TestCoreGen*` 通过，`coregolden` 82/82，`go vet` 通过；x64 `printf("%.2f")` `.text` 保持 0x41e6。
- 第二个 MachineIR 后端 `src/core/amd64`（`goc/core/amd64`）：Core IR → x64 64 位 MachineIR（GPR64，整数/指针/控制流/GEP/phi/select/call/switch、`ld/st/lw/sw/lh/lhu/lb/lbu`、窄类型 cast、compare 分支融合；浮点/聚合/varargs 明确报错）；共享 `machine` 增加 `OpTrunc/OpZExt/OpSExt/OpBitCast/OpCmp/OpLd/OpSt`。同时修复 RV32 lowering 的 SSA 多定义（narrow extend 与 i1 load 中间值使用 temp）。CLI 增加 `-emit-x64-mir` / `-x64-mir-opt`。`matmul.c` 在 RV32 与 x64 两个 MIR 上共享 pass 统计一致：`instr 77→70`、`moves 3→0`；`array_sum.c` 均为 `instr 32→30`、`moves 1→0`。验证：`goc/core`、`goc/core/amd64`、`goc/core/machine`、`goc/core/riscv` 测试与 `go vet` 通过，`coregolden` 82/82。
- MachineIR P0 基础进展：新增 `src/core/machine/cfg.go`：`BuildCFG`（含 switch 后继）/`Reachable`、bitset 支配树 `computeDominators`、强 `verifyStrong`（vreg 单定义、def 支配 use、phi incoming 精确对应 CFG 前驱且无重复、操作数/终结符形状、`Ret` 与返回宽度匹配）；`machine.Verify` 末尾调用强检查。`machine` 增加 `OpSwitch`/`SwitchCase`，RV32/x64 lowering 的 switch 不再生成额外 test 块而是直接生成控制流无破坏的 `OpSwitch`。共享 `SimplifyBranches` 增加比较宽度求值（32/64 位区分）、折叠后清理对应 phi incoming 并调用 `PruneUnreachable` 重新编号块。新增 CFG/支配/switch、单定义与非支配 use 拒绝、32/64 位分支折叠与 unreachable 裁剪测试；两 MIR 后端及 `coregolden` 82/82 均通过。
- MachineIR P0a 第二批：新增 `src/core/machine/opinfo.go`（`OpInfo`/`OpTable`/`TargetInfo`，`OpTargetBase` 目标私有编号区，无 `init()` 全局注册；`Module.Info` 显式持有目标描述）与 `uses.go`（`AnalyzeDefUse`/`Defs`/`UsesOf`/`UseCount`）；`machine.Verify` 改为按模块 `OpTable` 查询操作数/结果元数据并检验目标名一致，RV32/x64 lowering 各自设置 `Info`。统一条件表示：`OpCmp`（带 `Cond`/`Width`）产生 i1 条件 vreg，`OpCondBr` 与 `OpSelect` 都只消费条件 vreg（移除 lowering 内联比较融合和 `fusedCmp` 规划）；`SimplifyBranches` 按同块 `OpCmp` 宽度常量折叠/`OpLi` 条件值折叠并清理 phi/不可达块，`LocalCSE` key 增加 `Width` 避免不同宽度比较合并。新增 `machine.ParseModule` 对 `Module.String()` 的有限回读（`Function.String` 补充返回宽度/指针标记）及 `src/core/cmd/mirtool`（`-verify`/`-print`/`-passes`/`-fixture`）。双目标共享 pass 统计保持一致：`matmul.c` `instr 82→75 moves 3→0 phis 17→17`，`array_sum.c` `instr 34→32 moves 1→0`；`mirtool -passes` 对 goc dump 的 x64/RV32 MIR 复算结果相同。
- MachineIR P0b 符号模型：`machine` 新增 `Global`（`Size/Align/Init/Relocs/Internal/External`）、`Reloc`、`Function.ParamBits/ParamPtr/ImportLibrary`、`Module.Globals` 与 `LookupSymbol`/`Function`/`Global`；`Function.String` 输出返回宽度/变参/import library 及非参数 vreg 元数据（`; vreg vN:class/bits [ptr]`），`ParseModule` 同步支持 globals、external 签名、vreg 声明回读。RV32/x64 lowering 分别填充外部函数签名、定义函数参数签名与 globals（标量/数组/结构体 `InitElems`、`InitBytes`、指针 reloc 编码为小端字节与 `Reloc`）。强 verifier 新增：符号表重名/重复声明检查、global 初始化长度与 reloc 范围和目标符号解析、`OpLa` 符号必须可解析、直接 `OpCall` 必须解析到模块函数并校验参数数量/宽度/指针与返回值类型（变参检查固定参数下限）、`Ret` 值与函数返回宽度/指针类型一致。`bench/toscc/globals.c` 在两个目标均可 lower/优化/回读验证（x64 `instr 50→34 moves 3→0`）；`array_sum/calls_input/sort_input/matmul/calls/globals` 的 goc dump 经 `mirtool -verify` 全部通过。验证：`goc/core/*` 测试与 `go vet` 通过、`src/goc` 相关测试通过、`coregolden` 82/82、x64 `printf("%.2f")` `.text` 保持 `0x41e6`。
- MachineIR P1 基础设施：新增 `machine/bitset.go` 与 `liveness.go`（SSA 感知的块级 live-in/live-out，phi 操作数按前驱边使用、phi 结果按块入口定义）；新增 `machine/regalloc.go`：参数化 Chaitin-Briggs 图着色（乐观 simplify / 调色板排序 / call-live 值仅可用非 caller-saved 寄存器），spill 采用保持 SSA 的 spill-everywhere（新 vreg + `OpLw/OpSw` 栈槽操作数 `OpndSlot`，参数溢出记录 `ParamSlots` 直接由 prologue 写入），新增 `StackSlot`/`Function.Slots`/`OpndPhys/OpndSlot` 操作数。单测覆盖 liveness 边界、两色着色、call-live 着色限制、5 参数强制溢出后仍通过强 verifier 且 `ParamSlots/ParamColors` 正确。
- RV32 P1 最小端到端闭环：新增 `src/core/riscv/regs.go`（RV32 ILP32 调色板/ABI 寄存器与保留 scratch t4/t5/t6）、`phi.go`（RA 后 phi 消除：按前驱边生成并行 copy，关键边拆块并重定向 CondBr/Switch target，循环用 scratch 破环）、`asm.go`（帧布局：outgoing args/spill/alloca/save 槽位与 16 字节对齐；prologue/epilogue、参数并行拷贝、栈传参、caller/callee-save、直接与间接调用、载荷/存储/分支/switch/select/cmp/算术等 GNU 风格 RV32IM 汇编文本发射，以及 globals `.data` 初始化/`.word` reloc 输出），新增 `emu.go`（仓内最小 RV32IM 解释器，仅支持 emitter 产生的有限伪指令/指令，`RunAssembly` 返回 a0），新增 `src/core/cmd/rv32run`。CLI 增加 `-emit-riscv-asm`（`goc -emit-riscv-asm -o x.s file.c`）。验证：`bench/toscc` 中 12/13 个纯整数/指针程序（arith/calls/fib/globals/ifexpr/loops/matmul/sieve/sort/spill/unsigned 等）与 `bench/input` 3/3（array_sum/calls_input/sort_input）经 emit→rv32run 运行结果与宿主 gcc 逐位一致（`matmul=857034624`、`calls=405`、`globals=651`、`array_sum=114688`、`calls_input=2584`、`sort_input=138957`）；`crc32.c` 因 u64 尚未合法化仍显式报错 `RV32 MIR cannot represent u64`。`src/goc` 新增 `TestCoreRiscvAsmRunGlobalsArraysCalls`、`TestCoreRiscvAsmRunFunctionPointerAndRecursion`（全局指针 reloc、函数指针间接调用、递归调用）。
- MachineIR §5.1 共享 CFG/copy/栈槽清理第一批：新增 `machine/cfgcleanup.go`：`ThreadBranches`（空 Br 跳板块穿透，重写 CondBr/Switch 目标与目标块 phi incoming，`PruneUnreachable` 清理并保持强 verifier）、`FoldSharedEpilogues`（相同返回值的多个 Ret 块收拢为一个共享 Ret 块，源块改为 Br；目标可按 epilogue 成本决定调用）；`ThreadBranches` 纳入共享 `Optimize` 迭代。新增 `machine/slotcleanup.go`：`CleanupSpillSlots`（post-RA 针对 RA 私有 spill 槽的块内清理：重复同值 store 删除、立即数 store 后 load 替换为 `li`、vreg 仍活跃时 load 替换为 `mv`；非逃逸/alias 安全由仅处理 `StackSlot.VReg >= 0` 的槽保证；保持 SSA）。RV32 `EmitModule` 在 RA 前调用 `FoldSharedEpilogues`、RA 后 phi 消除前调用 `CleanupSpillSlots`；新增 RV32 emitter 分支反转/fallthrough（Br 到下一块省略，CondBr 单臂为下一块时反转条件只发一条分支，Switch default fallthrough），当次实测 asm 行数下降：`matmul 134→130`、`calls 59→57`、`array_sum 83→80`、`sort_input 119→112`、`globals 63→61`、`sort 99→92`，全部运行结果保持不变。新增单测 `TestMachineThreadBranchesWithCFG`、`TestMachineFoldSharedEpilogues`、`TestMachineCleanupSpillSlots`、`TestMachineCleanupSpillSlotsRegForwarding`。旧 x64 生产路径未改动，x64 MIR 接入这些共享 pass 与 `-core-no-peephole` 归因留到 P2。
- MachineIR P0 收尾（验证开销与默认策略）：`machine` 新增 `VerifyLevel`（`VerifyOff`/`VerifyLight`/`VerifyFull`）：`Verify` 仍为 full（light + strong）；`VerifyLevel(VerifyLight)` 只做低成本结构检查（块/终结符/phi 位置与块索引、vreg 索引、Br/CondBr/Switch 目标）；`VerifyOff` 跳过。`riscv.LowerModule`/`amd64.LowerModule` 保留 full 默认 wrapper，新增 `LowerModuleWithOptions(LowerOptions{Verify})`；`riscv.EmitModule` 保留 full wrapper，新增 `EmitModuleWithOptions(EmitOptions{Verify})`，并把 `FoldSharedEpilogues` 拆为独立阶段以便 full 模式在变换后再验证一次。CLI 新增 `-mir-verify=off|light|full`（默认 `light`，适用于 `-emit-riscv-asm`/`-emit-riscv-mir`/`-riscv-mir-opt`/`-emit-x64-mir`/`-x64-mir-opt`；单元测试、`mirtool -verify` 默认 full，CI/debug 可显式 `-mir-verify=full`）。新增 `TestVerifyLevels` 与 `machine/verify_bench_test.go`：300 块 / ~1200 指令大函数 benchmark（Ryzen 7 255）：full verify 约 193µs/op（181KB、1523 allocs），light verify 约 11.6µs/op（1B、0 allocs），`Optimize`+full verify 约 715µs/op。补充 RV32 重复 `trunc i8` 回归 `TestLowerRV32RepeatedTruncStaysSSA`（Lower→Verify→Optimize/LocalCSE→Verify→Emit→Run 结果 299）。P0a/P0b 清单至此完成；`vfmt`/`tf128_fmt` 实函数计时需等 P2 x64 MIR 覆盖浮点/varargs 后接入。
- P1 合法化第一步（ILP32 指针宽度/字面量，仅 32 位目标生效，64 位 x64 路径逐字节不变）：`coregen` 新增 `ptrIndexCoreType`/`ptrUIndexCoreType`/`ptrWidthFrontendInt`/`numLitTypeTarget`；在 `ti.PointerBits==32` 时，数组下标、GEP 偏移/常量零、字符串/数组 decay、指针 `++/--`、指针 `+/-` 与复合赋值、指针差、`sizeof` 结果类型、VLA 计数、聚合拷贝（helper 参数与 4 字节块拷贝）统一使用 i32/u32 指针宽度类型；无符号 32 位字面量（如 `3988292384u`）在 ILP32 下按 unsigned int 处理，避免合成 u64 zext/xor/trunc。`bench/toscc/crc32.c` 现在可 `-emit-riscv-asm` 并经 `rv32run` 运行，结果 `1271955429` 与宿主 gcc 一致；`bench/toscc` 13/13、`bench/input` 3/3 全部运行对拍通过。新增 `TestCoreRiscvAsmRunCrc32AndPointerWidth`（crc32 与指针差/`sizeof` 回归）。仍未完成的 P1 合法化：真正的 64 位 C 类型（`long long`/`int64_t`/ILP32 `long` 等）寄存器对 lowering、f32/f64 软浮点、varargs、结构体按值参数/返回。
- P1 合法化第二步（RV32 i64/u64 寄存器对 lowering）：`riscv/lower.go` + `lower_wide.go` 将 i64 值表示为 lo/hi 两个 GPR32 vreg；覆盖常量、加/减/与/或/异或/64 位乘法（新增 `OpMulhu` 及 emitter/emulator `mulhu`）、常量与变量 64 位移位（shl/lshr/ashr 含 32 位以上分支 mask 序列）、全部有/无符号 64 位比较（`OpCmp`+逻辑组合）、`zext/sext/trunc/bitcast/ptrtoint/inttoptr`、64 位 load/store（`lw/sw` 两条，hi 用 `RegOff +4`）、select（两个 select）、phi（两个 phi）、GEP 宽索引取低字且 32 位偏移按模 2^32 归一。函数参数按 word 展平（i64 占两个 `ParamBits=32` word，内部调用按同规则展开实参），返回值用 `Function.RetWords=2` + `OpRet` 两个 word（a0/a1），调用结果用 `OpCall.HasDstHi/DstHi` 表示双结果；`machine` 的 DefUse/liveness/干涉图/verifier/spill 全部支持双定义指令，spill 替换保留 operand offset（64 位 hi load/store 正确），`RetWords` 与多目标打印/解析（`-> 64 words=2`、`vX,vY = call`）同步；RV32 emitter 支持 i64 返回值/调用结果并行拷贝到 a0/a1 后落入目标着色寄存器。显式诊断仍未覆盖：64 位除法/取余、64 位 switch、以及 ILP32 标准 ABI 对奇数寄存器位置 i64 参数的偶数寄存器对齐（目前内部调用采用连续 word 约定，外部混合参数 ABI 对齐留待后续）。新增 `TestCoreRiscvAsmRunI64Pairs`（含三元 select，19296）、`TestCoreRiscvAsmRunI64ParamsAndCalls`（含 `int,long long,int` 混合参数与 pair 返回，22375）、`TestCoreRiscvAsmRunI64Spills`（16 个同时活跃 i64 触发 spill，8054）、`TestCoreRiscvAsmRunI64ComparesAndVariableShifts`（全部比较与变量移位，39056），均与宿主 gcc 结果一致；`mirtool -verify -passes` 对 i64 MIR dump 回读/优化通过；`bench/toscc` 13/13 与 `bench/input` 3/3 不回退。
- P1 合法化第三步（i64 除余与 64 位 switch）：`riscv/runtime_helpers.go` 新增随需注入的 RV32IM 运行库汇编 `__goc_udivdi3`（64 轮恢复余数长除法，输出商 a0/a1、余数 a2/a3）与 `__goc_uremdi3`（保存 ra 调用前者后返回余数 a0/a1）；lowering 的 `lowerWideDivRem` 对无符号除/余直接调用对应 helper，对有符号除/余用符号 mask + `absPair` 取绝对值、调用无符号 helper 后按商/余符号恢复（`(x^mask)-mask` 64 位）；LowerModule 自动追加 helper 外部签名声明供强 verifier 校验，EmitModule 仅在引用时追加 helper 汇编文本。`lowerWideSwitch` 将 i64 switch 展开为按 case 常量的 64 位相等比较链（`Cmp Eq + And`）与 CondBr 测试块；标量 switch 不变。新增 `TestCoreRiscvAsmRunI64DivRemAndSwitch`（含 unsigned/signed 边界值与 64 位 switch，结果 `53438`/`600`，与宿主 gcc 一致）；`mirtool -verify -passes` 对含 i64 除余/switch 的 MIR dump 回读优化通过。仍待后续：ILP32 ABI 奇数寄存器位置 i64 实参偶数对齐、f32/f64 软浮点、varargs、结构体按值参数/返回。
- P1 合法化第四步（RV32 variadic 定义与 va_list 布局 + 外部变参调用/printf 输出验证）：`machine` 新增目标无关 `OpVaStart`（`words=N` 打印/解析、OpInfo、结果 vreg）；RV32 lowering 允许定义 variadic 函数并设置 `Function.Variadic`，`OpVaStart` 记录固定参数 word 数；`riscv` 帧布局为 variadic 函数在帧顶（紧邻 incoming stack args）预留 32 字节 a0–a7 保存区（`rvFrame.hasVaArea/vaOffset`，`VerifyPostRA` 检查区域边界/重叠），prologue 在参数拷贝/溢出参数 store 之前保存 a0–a7，`OpVaStart` 发射代码按固定参数字数计算 `sp + vaOffset + fixed*4`（超过 8 word 时指向 incoming stack args）；`coregen` 32 位目标的 `va_arg` 使用 4 字节槽（64 位整数 8 字节槽）解析连续的寄存器保存区 + 栈参数，聚合/浮点 va_arg 显式诊断。已有外部变参调用支持（`printf/puts/putchar` QEMU 弱符号 runtime + `rv32run -host-runtime` 输出 oracle）也覆盖了控制台输出对拍。新增 `TestCoreRiscvAsmRunVariadicDefinitions`（`sum(int n,...)` 与 `sum64` 混合 10 个 int 变参（跨 8 word 到栈）和 6 个 long long 变参，结果 76）；`tools/rv32qemu/testdata/printf.c` 经 QEMU 与 `rv32run` 输出/返回值一致。剩余：浮点 va_arg、聚合按值、i64 ABI 对齐、f32/f64 软浮点。
- P1 合法化第五步（RV32 f32/f64 软浮点位模式 + 内置 softfloat runtime）：`riscv.target.go` 增加 `legalizeRV32Type` hook（f32 => 32 位标量位模式、f64 => 两个 32 位 word 的 LegalPair，f128 明确诊断）；`riscv/lower.go`/`lower_float.go` 将 f32/f64 常量/load/store/bitcast/select/phi/call/ret 按位模式处理，FAdd/FSub/FMul/FDiv 映射 `__add|sub|mul|div` `df3/sf3` helper，FCmp 映射 `__eq/lt/le/gt/ge` `df2/sf2` helper 并与 0 比较（`!=` 复用 `__eq` 的非零测试以保持 unordered=true），SIToFP/UIToFP/FPToSI/FPToUI/FPExt/FPTrunc 映射 `__float*`/`__fixdfdi`/`__fixunsdfdi`/`__extendsfdf2`/`__truncdfsf2` helper，整数转 f64 用 `__floatdidf`/`__floatunsdfdi` 避免有符号 32 位 helper 的符号扩展问题；`runtime_helpers.go` 扩展 helper 签名表（按参数量/返回位宽/RetWords 为 verifier 补声明）并且仅在引用时追加 runtime；将通过 goc 自身编译 `src/goclib/softfloat.c` 生成的 100KB RV32IM 汇编 `src/core/riscv/runtime/softfloat.s`（`softfloat_embed.go` `go:embed`）内嵌为软浮点 helper 库（模块自身定义 helper 时不重复追加；同时修复之前仅引用 `__goc_uremdi3` 时不发 `__goc_udivdi3/uremdi3` 汇编块的小 bug）。新增 `TestCoreRiscvAsmRunSoftFloat`（f32/f64 参数/返回、全局初始化浮点数组、算术、全部比较、int/uint/long long/unsigned long long 双向转换，结果 28241 与宿主 gcc 一致）与 `tools/rv32qemu/testdata/softfloat.c`（QEMU 结果 `0x671`=1649 与 gcc/rv32run 一致）；QEMU `testmatrix -categories qemu` 现覆盖 17 例。
- P1 合法化第六步（ILP32 i64/f64 双字 ABI 偶数对齐 + va_arg 64 位对齐与浮点 va_arg）：`core/target_lowering.go` 的 `lowerSignature` 对 2-word 标量（i64/f64）强制偶寄存器对起始（跳过奇寄存器；不足两个寄存器时改为 8 字节对齐栈槽），`core/lowering/lowering.go` 外部函数签名在扁平 word 流中插入 padding word，RV32 定义函数参数循环和调用实参展平同样在奇 word 位置插入 padding word（调用侧用 0 临时寄存器），使发射器 flat word → a0..a7/栈槽映射与标准 RV32 ILP32 psABI 一致；variadic `va_start` fixedWords 包含 padding，`coregen` 32 位 `evalVaArg32` 对 64 位整数/双精度先做 8 字节地址对齐并支持 f32/f64 位模式 va_arg（按 int/float bitcast 读取）。新增 `TestLowerRV32AlignedPairParamsAndCalls`：`mix(int,long long,int)` 机器签名 5 word、`main` 调用 5 个实参 word（含 padding）并运行校验结果 `1000012`；更新 `target_lowering_test.go`/`riscv/abi_test.go`/`lowering_test.go` 期望为 a2/a3 对齐与 padding；完整 `goc/core/...` 测试、RV32 varargs/float/i64 用例（rv32run 与 QEMU）均通过，QEMU 验证 `va3=0x4c`、`fl2=0x6e51`、`printf` 输出一致。
- P2 x64 MIR Win64 varargs 发射：移除 Win64 variadic 函数拒绝；`emitCall` 在 Win64 共享槽模式下将 XMM0-3 浮点实参的位模式复制到对应 GP home 槽（保证 `printf("%.2f", double)` 及外部变参 ABI），`emitParams` 在 prologue 将 RCX/RDX/R8/R9 写入 caller shadow home 区（`rsp+frame.size+8+slot*8`），`OpVaStart` 发射 `lea dst, [rsp+frame.size+8+fixed*8]` 指向连续 home/stack 槽；SysV64 variadic 定义仍显式报错（va_list 字段布局未实现）。`TestABIInteropX64MIRFloat` 加入 MIR 侧 `mir_vmix(int,...)` 定义（gcc/clang main 调用，含 int+double va_arg）与 MIR main 调用 `printf("%.2f\n", 3.25)`（clang/gcc 均校验返回值/输出）；`TestEmitX64RejectsSysVVariadic` 覆盖 SysV 诊断。
- P2 x64 MIR 标量浮点/XMM 发射：`amd64` 接入多类 RA（GPR64 + `FPR64/FPR32` 共享 XMM 文件，XMM15 保留为 scratch 并在 Win64 保存/恢复），新增 `emit_xmm.go`：XMM 标量参数/返回与栈参数（Win64 共享槽/SysV 独立序列）、`OpX64FConst`（经 `r11` 位模式搬运）、`FAdd/FSub/FMul/FDiv`、`ucomis{s,d}` + NaN 感知谓词 `Oeq/One/Olt/Ole/Ogt/Oge`、`cvtss2sd`/`cvtsd2ss`、有符号与无符号 `int↔float` 转换（无符号 32/64 位使用零扩展/半值技巧和 2^63 偏移，额外保留 XMM14 scratch 并在 Win64 保存）、`OpLoad/Store/Mv/Select/BitCast` 的 XMM 类支持、调用参数/返回值与间接调用目标保存；frame 布局支持 XMM 16 字节 callee-saved 保存槽和按 ABI 计算的浮点/整数混合 outgoing stack 空间；新增 `TestEmitX64FloatScalar` 与 `TestABIInteropX64MIRFloat`（clang/gcc 双向互调，覆盖 double/float 参数与返回、Win64 混合寄存器/栈参数、XMM callee-saved 压力、FCmp、无符号 64 位浮点转换边界与 12 个 double 求和）。同时修复 goa：`cvtsi2sd/ss` 与 `cvttsd2si/ss` 按 GP 操作数宽度选择 REX.W（32 位不置 W），AT&T `movdqu` 归类为纯存储方向（`TestSSEIntegerConversionWidth`、`TestATTSSEForms` 增加 `movdqu` load/store）。
- 共享 spill 槽清理 64 位扩展：`machine.CleanupSpillSlots` 同时处理 32/64 位 `OpLoad`/`OpStore`（x64 GPR64 与 XMM FPR64 溢出/重载槽可做重复 store 删除与 load 转发），新增 `TestMachineCleanupSpillSlotsWidth64` 校验 64 位 spill 清理后的 SSA 强验证与指令形状。
- P2 x64 MIR SysV64 varargs 发射：移除 SysV variadic 拒绝；`frame.go` 为每个 `OpVaStart` 分配 24 字节标准 `va_list` 槽（`gp_offset`/`fp_offset`/`overflow_arg_area`/`reg_save_area`）并分配 176 字节 16 对齐寄存器保存区（`VerifyPostRA` 检查区域边界/重叠）；`emitPrologue` 先用 `movzx r10d, al` 保护向量寄存器计数（大栈帧探测前），`emitVaSavePrologue` 保存 RDI/RSI/RDX/RCX/R8/R9 并在 AL!=0 时用 `movdqu` 保存 XMM0-7；`emitSysVVaStart` 按固定参数 ABI 位置写入 GP/SSE 初始偏移与首个变参栈槽地址（含命名栈参数）；SysV 调用侧按浮点寄存器实参数量写入 AL，间接调用先保存目标到 R11；coregen `evalVaArgSysV` 用 `gp_offset < 48`、`fp_offset < 176` 与 overflow 区 load/store 更新状态（聚合显式报错），`va_copy` 分配新 24 字节 alloca 并复制三字；共享 RA 对无可用颜色的非 `spillExempt` vreg（如 SysV 跨调用浮点值）直接强制 spill；lowering 预物化 phi incoming 的浮点常量到入口 prelude，修复循环内 `va_arg` 触发 `phi after non-phi`。测试：`TestEmitX64SysVVariadic`、`TestX64VariadicMIRLoweringSysV`、`TestMachineRegAllocForcedSpillNoAllowedColor`、`TestX64MIRSysVVarargsInterop`（clang Linux 对象 + goc ELF 链接，覆盖异构变参定义/循环/`va_copy`/镜像 va_list 传递、MIR 调用外部变参函数与 AL 设置；Windows 通过 Unicorn/`ucrun` 运行，Linux 原生运行，缺运行器时仍校验对象与链接）。
- P2 x64 MIR parity 收口 + `-core-mir-x64` A/B：修复 32 位值在 64 位寄存器中的规范表示（shifts 按 32 位执行并对有符号结果 `movsxd`、`OpTrunc` 按目的宽度/符号扩展、函数参数入口按位宽/符号归一化、32 位整数 ALU 先按 32 位截断再符号扩展、有符号 `FPToInt` 32 位结果 `movsxd`），修复 `f64` phi incoming 常量预物化到入口 prelude，共享 RA 对无可用颜色 vreg 强制 spill；RA 改写为度队列工作表简化 + Briggs 乐观着色（arr_method 编译 81s→2.5s），并对超过 GPR 调色板宽度的高参数调用在 `spillVReg` 中直接把调用实参改写为私有 spill 栈槽 `OpndSlot`（`cfg`/`postra` 允许 call slot 参数，x64 emitter 在并行寄存器搬运后按 owner 位宽/符号加载到 ABI 寄存器或直接拷入 outgoing 栈槽，解决 ctypestr 14 参数 printf）；实现 `OpX64InlineAsm`（x64info/OpTable 私有 op、lower 绑定 alloca 栈槽或全局符号、frame 分配 15×8 GPR 保存区、emitter 在 raw asm 前后保存/恢复全部 GPR 并用 `bindX64AsmLine` 绑定 C 标识符，覆盖 asm1/asm2/c11_threads_basic）；修复 goa `mov [rip+sym], r32/r16` 与 `mov r32/r16, [rip+sym]` 从寄存器宽度推断操作宽度（此前无前缀时按 qword 编码，`mov g,eax` 会覆盖相邻字符串），`TestMovDwordRip` 增加 32/16 位正反编码；CLI 新增 `-core-mir-x64`（Core IR + optimizeCoreForMIR + x64 MIR emitter Intel 文本 + Win64 `_start` stub，支持 executable/object/asm 输出），`tools/coregolden` 增加 `-mir-x64`，`tools/testmatrix` 增加 `golden:core-mir-x64` cell；x64 MIR golden 82/82 通过。
- 共享寄存器类同文件别名：`RegAllocSpec.Classes` 可声明共享同一物理寄存器文件的额外寄存器类（如 x64 `FPR32`/`FPR64` 都使用 XMM），`buildInterference` 对同 spec 成员建立干涉边、`colorGraphMulti` 联合着色，预着色/校验/`VerifyRAForClasses` 同步支持；新增 `TestMachineRegAllocSharedClassFile`（FPR32/FPR64 参数必须得到不同 XMM 颜色，palette 16/17）。
- 共享多寄存器类分配基础：`machine.AllocateRegistersForClasses` 支持一次分配多个寄存器类（GPR/FPR 等物理寄存器文件互不相交，`buildInterference` 只建立同类 vreg 干涉边，`colorGraphMulti` 逐类着色、每类使用自己的 palette/call-clobber/precolor/spill hook；类间 palette 寄存器冲突、重复类名显式报错；`RegAllocResult.Classes` 记录多类列表）；新增 `VerifyRAForClasses` 多类 RA 校验与 `machine/regalloc_test.go` `TestMachineRegAllocMultipleClasses`（GPR64 颜色 0/1、FPR64 颜色 16/17，均通过多类 verifier）。单类 `AllocateRegisters`/`VerifyRA` 行为与错误语义保持兼容。
- x64 MIR DLL 导入库元数据：`amd64.emitModule` 的外部声明现在保留 `machine.Function.ImportLibrary`（同名符号来自不同 DLL 显式报错），Intel/goa 方言输出 `extern Name, dll`，由 goa 生成 IAT 间接调用并把 `.goc_dll` 元数据写入 COFF/ELF 对象；AT&T 文本保持 GAS 兼容（不输出 goa 专用 extern 行，外部链接交给 gcc/clang 的导入库默认规则），经 clang/gcc 链接运行 `GetCurrentProcessId` 验证。新增 `amd64/emit_test.go` `TestEmitX64ImportLibraryExtern`、`src/goc/x64_att_test.go` `TestX64MIRIntelImportLibraryObject`（校验 COFF `.goc_dll` 内含 `GetCurrentProcessId=kernel32`），`TestABIInteropX64MIR` 增加 MIR 侧 DLL 导入调用检查。
- x64 MIR 大栈帧栈探测：`amd64.emitPrologue` 在 `frame.size >= 4096` 时改为逐页探测循环（`mov rax, size` / `sub rsp, 4096` / 读 `[rsp]` / `cmp rax, 4096` / `ja` / 尾页 `sub rsp, rax`），使用 scratch `r11`，小于一页保持单条 `sub rsp`，避免 Windows 上跨越 guard page 触发未提交页访问；Intel/AT&T 两种文本均支持。新增 `amd64/emit_test.go` `TestEmitX64LargeFrameStackProbe`（12000 字节 alloca 校验两种方言探测序列），`TestABIInteropX64MIR` 增加 3000-int 大局部数组函数并在外部 clang/gcc CRT 运行校验结果 82。
- 共享 RA 溢出收敛修复：`machine.AllocateRegisters` 将 `spillVReg` 生成的 reload/definition 临时 vreg 标记为不可再溢出（`spillExempt`），避免高寄存器压力循环中反复选中低代价短生命周期条件临时量导致 64 轮溢出死循环；`colorGraph` 选择 spill 候选时跳过这些临时量，压力改由长生命周期原值释放。新增 `machine/regalloc_test.go` `TestMachineRegAllocSpillConvergesWithShortCondTemp`（2 寄存器 palette + 4 个跨循环活跃参数 + 短条件比较，校验收敛、SSA verify 与 `VerifyRA`）；`bench/toscc/matmul.c` 现在可通过 `-emit-x64-asm`/`-emit-x64-obj` 成功生成 x64 MIR AT&T 文本/对象，经 MinGW gcc 链接运行退出码 `857034624` 与 `-core-x64` oracle 一致。
- 共享 RA 64 位溢出宽度修复：`machine.spillVReg` 不再把溢出 store/load 固定为 32 位，而是按被溢出 vreg 的 `Bits`（>32 用 64 位，≤32 保持 32 位兼容 RV32 GPR32）；新增 `machine/regalloc_test.go` `TestMachineRegAllocSpillWidth64` 校验 GPR64 溢出生成 64 位 load/store 且 verifier 通过；`TestABIInteropX64MIR` 加入 `mir_spill`（12 个同时活跃的 `long long` 触发栈溢出）并由外部 clang/gcc 对象校验结果，修复 64 位值溢出被截断的高位错误。
- goa AT&T `.local` 链接属性：`.local` 指令不再忽略，而是记入 `staticSyms`（支持逗号/空格分隔多个符号），对象写出时按内部符号重命名并标记 `STB_LOCAL`/COFF STATIC；`AssembleATTObject` 复制调用方 `InternalSyms` 避免 `.local` 反向修改调用方 map。新增 `goa/att_object_test.go` `TestAssembleATTELFLocalDirective` 校验 ELF 中 `lochelper` 本地绑定且无全局 `helper`。
- P2 x64 MIR ABI 互操作门禁：新增 `src/goc/abi_interop_test.go` `TestABIInteropX64MIR`（Windows + 外部 clang/gcc 可用时运行），把 x64 MachineIR 生成的 AT&T 对象（`-emit-x64-obj -x64-syntax=att`）与外部编译器对象链接并由外部 CRT 启动执行：覆盖 Win64 第 5/6 参数栈传递、公有全局读/写、寄存器压力下 callee-saved 保持、以及对 5 参数外部函数的 outgoing shadow space + 栈实参调用，退出码 146 与预期一致；`tools/testmatrix` 的 `abi:cross-toolchain` cell 纳入该测试。
- P2 全局重定位布局修复：`amd64.emitGlobals` 改为按 `Global.Size` 与 `Reloc.Offset` 顺序渲染精确字节（`emitGlobalData`），混合初始化的结构体字段/指针数组 NULL 空洞保留原有非重定位字节与偏移，重叠/越界重定位显式报错；goa 原生 `dq` 与 AT&T `.quad` 支持符号 +/- 整数 addend（`splitSymAddend`，修复 `.quad G_v+8`/`G_v-4` 被当成符号名的问题）。测试新增 `goa/att_test.go` `TestDataSymbolAddends`、`amd64/emit_att_test.go` `TestEmitX64GlobalsMixedRelocs`（含 `s` 结构体与 `ptrs` 空洞、非法重定位诊断）及 `src/goc/x64_att_test.go` `TestX64MIRMixedGlobalRelocsObject`（ELF `.data` 字节、`.rela.data` 四个重定位偏移/目标/addend：`pa→arr+8`、`s+8→a`、`ptrs[0]/ptrs[2]→a`）。
- P2 对齐指令落地：goa 原生语法新增 `align N`（可选填充字节；`.text` 默认 0x90 NOP，数据/只读段 0，`.bss` 仅推进虚拟偏移），AT&T 前端 `.p2align N`（2^N 字节，x86 约定）、`.align`/`.balign N`（字节边界）不再忽略而是实际补齐并在 `.bss` 推进 VSize，修复对象内连续全局变量偏移未对齐问题；x64 MIR emitter 的 `emitGlobals` 按 `machine.Global.Align` 在 `.data`/`.bss` 标签前输出 `align N`，AT&T 转换器将其转换为 `.balign N`；测试新增 `goa/att_test.go` `TestATTAlignPadding`（AT&T 与原生语法字节/符号偏移一致、BSS 虚拟偏移、代码 0x90 填充）、`amd64/emit_att_test.go` `TestEmitX64ATTGlobalAlignment`，`src/goc/x64_att_test.go` 对象测试校验 ELF 中 `long long` 全局 8 字节对齐。同时加固短分支松弛回环：`runRelaxLoop` 记录已选短分支并重新校验实际位移，填充/对齐使短分支超出 rel8 时提升回 rel32 并永久列入长分支（避免振荡），新增 `goa/relax_test.go` `TestAutoRelaxPromotesAfterAlignmentPaddingShifts` 回归；修复 `variadic.s` 在真实对齐补齐后短跳越界问题。
- P2 x64 AT&T SSE 转换预备：`src/core/amd64/emit_att.go` 扩展 XMM/SSE2 指令转换（`movsd/movss/movaps/movapd/movdqa/movdqu`、`add/sub/mul/div/sqrt/min/max`、`ucomisd/ucomiss`、`cvtss2sd/cvtsd2ss`、`cvtsi2sd/cvtsi2ss` 32/64 位后缀、`cvttsd2si/cvttss2si` 32/64 位后缀、`xorpd/pxor` 等及 `movq/movd` GP↔XMM），新增 `TestIntelToATTSSEForms`；`src/goa/att_test.go` 增加 `TestATTSSEForms` 用 Intel/AT&T 字节等价校验同一批 SSE 形式，为后续 x64 MIR 浮点发射的 AT&T 路径铺路（当前 GPR emitter 仍显式拒绝浮点/变参函数）。
- P2 x64 MachineIR 汇编/对象 CLI：`src/goc/main.go` 增加 `-emit-x64-asm`（x64 MIR lowering → 可选 `-x64-mir-opt` → 寄存器分配/帧布局 → `amd64.EmitModuleWithOptions`，`-o` 写文件否则 stdout）、`-emit-x64-obj`（同一路径后按 `-x64-syntax` 走 `goa.AssembleATTObject`/`goa.AssembleObject` 直接写 COFF/ELF 可重定位对象，`-target` 决定格式）与 `-x64-syntax=att|intel`（`att`/`gas`/`gnu`/`at&t` → `SyntaxATT`，`intel`/`nasm`/`goa` 默认；仅允许与 `-emit-x64-asm`/`-emit-x64-obj` 搭配，非法值或与 `-target rv32` 组合显式报错）；新增 `amd64.SymbolName`/`amd64.InternalSymbols`（对象内部符号分类，复用 emitter 的 `x64Sym` 拼写）；旧 `-S`/`-emit-asm` 后端保持原语义。`src/goc/x64_att_test.go` 增加 CLI 端到端测试（AT&T 与默认 Intel 双输出、`-o` 写文件、goa `AssembleATTObject` 回读对象、ELF 内部符号改名、COFF 魔数、非法/错配标志诊断）；`tools/testmatrix` smoke 增加 `smoke:x64-mir-att`/`smoke:x64-mir-obj`；`docs/cli.md` 同步约定。
- P2 x64 AT&T/GAS 统一输出路线：`src/goa/api.go` 新增 `AssembleATTObject`（复用对象写出/符号分类），`Asm` 新增 `runRelaxLoop` 供 goa 语法与 `Assembler.AssembleATT` 共用短分支松弛，`AssembleATT` 默认开启 autoRelax，`.globl` 仅在未指定入口或 `_start` 时设置 entry；`src/core/amd64/emit.go` 增加 `OutputSyntax`（`SyntaxIntel` 默认、`SyntaxATT`）与 `EmitOptions.Syntax`，新 `emit_att.go` 将当前 GPR MIR Intel 文本转换为 GAS AT&T（寄存器/立即数 sigil、源目的反转、尺寸后缀、`movslq`/`movzbq`、RIP/栈槽寻址、`.section/.globl/.quad/.byte/.space` 数据），`core/emit` 增加 `DialectATT`；新增 `goa/att_object_test.go`、`amd64/emit_att_test.go`、`src/goc/x64_att_test.go`（同时通过 goa COFF/ELF 对象、clang、MinGW gcc 汇编校验）。旧 x64 Intel 后端与默认输出保持不变。
- P2 x64 varargs MIR lowering：`amd64/lower.go` 允许 variadic 函数定义/调用并设置 `Function.Variadic=true`，`OpVaStart` 生成通用 `OpVaStart`（Size=固定 core 参数个数，含隐藏 sret 指针；对应 Win64 连续 home-space/stack 参数区首 variadic 槽），移除 variadic 调用拒绝；`x64info.go` 增加 `OpVaStart` 约束（结果 GPR）；新增 `src/goc/x64mir_varargs_test.go` 验证 `mix(int,...)` 的 int/double/int* `va_arg` 与 `va_copy` 形态、`printf("%.2f", double)` 变参调用、float 常量/int→double/XMM 实参和强 verifier（MIR 仍待发射器把 Win64 浮点变参复制到 GP 槽）。
- P2 x64 XMM 浮点 ABI 位置（第 1–3 项基础）：共享 `core.TargetABI`/`ABIConfig`/`ABIInfo` 增加 `FloatArgRegs`/`FloatReturnRegs`/`FloatArgRegsIndependent`；`lowerSignature` 支持独立 SSE 序列（SysV64）与共享位置槽（Win64）两套浮点参数位置及 XMM 浮点返回寄存器，RV32 仍走整数寄存器/双字规则；`amd64` 增加 `RegXMM0..RegXMM15`（16..31）物理寄存器号，Win64 float arg XMM0-3/return XMM0、caller-saved XMM0-5/callee-saved XMM6-15，SysV float arg XMM0-7/return XMM0-1、caller-saved XMM0-15；`abi_test.go` 覆盖混合参数位置、溢栈、返回寄存器与 caller/callee 集合。验证：core/amd64/riscv/lowering 通过；后续继续 varargs/聚合/重定位与 x64 MIR emitter。
- P2 x64 MIR f32/f64 SSE2 表达（第 1 项继续）：`amd64/target.go` 增加 `legalizeX64Type`（f32/f64→LegalScalar，f128 明确报错），更新 `abi_test`/`lower_test`（原 float 拒绝改为接收 float/f128 拒绝）；`amd64/x64info.go` 扩展私有 opcode `OpX64FAdd/FSub/FMul/FDiv`、`OpX64FCmp`（私有谓词 `X64CondOeq/One/Olt/Ole/Ogt/Oge`）、`OpX64FExt/FTrunc`、`OpX64IntToFP/FPToInt`、`OpX64FConst`，并补充 XMM 操作数/结果类约束；`amd64/lower.go` 将 float 参数/值映射到 `FPR32`/`FPR64` vreg，支持 float 常量物化、float load/store（含全局 f64 初始化）、FPExt/FPTrunc、int↔float（Unsigned 标记）、FCmp 全部 NaN 感知谓词，bitcast 在同宽但不同寄存器类（FPR↔GPR）时保留 `OpBitCast`；新增 `amd64/float_test.go` 验证全部 float opcode、谓词、f32/f64 参数类、load/store/select、全局初始化；后续继续 XMM ABI 位置、varargs/聚合/重定位与 x64 MIR emitter。
- P2 第 1 项启动（x64 MachineIR 表达）：`src/core/amd64/x64info.go` 定义并注册 x64 目标私有 opcode `OpX64CmpJcc`（融合 cmp+jcc 终结符）、`OpX64Cmp`/`OpX64Jcc`（隐式 EFLAGS def/use）、`OpX64Lea`；`X64ConstraintsFor` 给出二地址、固定寄存器（div/rem→RAX/RDX 隐式 def/use、变量移位 count→RCX）、立即数宽度、`base+index*scale+disp`/RIP 相对/栈槽寻址、GPR/XMM 寄存器类、call 标记等操作数/flag 约束；`X64CallClobberRegs`/`X64StackFrameContract` 复用共享 ABI 报告 Win64/SysV64 call-clobber、16B 栈对齐、Win64 32B shadow space。`src/core/amd64/select.go` 的 `FuseCompareBranches` 将同块紧邻且结果单用的 `OpCmp+OpCondBr` 融合为 `OpX64CmpJcc`（共享条件值语义不变，lowering 默认未启用）；`machine` CFG/verifier/liveness/cfgcleanup/prune 支持目标私有终结符的标准 Target/True+False/Default+Cases 后继约定，`Instr.IsTerminator` 识别目标私有终结符。测试 `amd64/x64info_test.go` 覆盖 OpTable 隔离/约束/ABI shadow+clobber/融合及共享 cmp 不融合；后续继续 XMM/f32/f64、varargs、聚合、重定位与 x64 MIR emitter parity。
- P0/P1 收尾：RV32 `long double` 不再静默按 double 处理——`coregen.convertType` 对 KLongDouble 在 `ti.PointerBits==32` 时返回明确错误 `long double (binary128) is not supported on the 32-bit target (use double instead)`（Windows x64 MSVC 语义仍为 f64，Linux x64 x87 诊断保持；测试 `TestCoreRiscvRejectsLongDouble`）；新增 RV32 结构体按值参数/返回 C 语料回归 `TestCoreRiscvAsmRunStructByValue`（小结构体 P/Q、大结构体 Big 含数组/double/long long、按值与返回/拷贝隔离，结果 11229 与宿主 gcc 一致）；新增 `src/core/lowering/pass_parity_test.go` 对同一 Core IR 的 RV32/x64 MIR 运行 `machine.OptimizeWithReport`，断言 `CopyPropagate/LocalCSE/FoldTrivialPhis/SimplifyBranches/DeadCodeElim` 等各轮 PassDelta（Pass/Changes/Before/After）完全一致且 LocalCSE/DCE 实际生效，完成 P1 第 6 项共享 pass 同口径验证；`docs/machine-ir-plan.md` P1 段记录收尾状态并进入 P2。
- P1.5 第 6–7 项（Machine 层接口预留 + 调试/EH/IPA 边界）：`machine.RegAllocSpec` 增加 `CallClobber`（与旧 `CallerSaved` 并集）、`Precolored` 固定寄存器（校验调色板/class/预溢出/干涉同色/call-live caller-saved，不参与溢出，`VerifyRA` 校验）、`SpillCost` 代价 hook、`SpillSlot` 栈槽 size/align hook，以及预留的 `CoalescingPolicy`/`RematerializationHook`/`ShrinkWrapPolicy`/`LiveInterval` 类型与字段；重写 `colorGraph` 预置固定色并排除固定邻居色；RV32 spec 改用 `CallClobber`，`machine/ra_hooks_test.go` 新增算法 hook 单测。Source location 链路补全 `frontend.FuncDecl.Line`（parser）→ `core.Function.Line`（coregen 定义/原型）→ `machine.Function.Loc`（riscv/amd64 lowering）；`core.Function.NoInline` 抑制 `InlineSimpleCalls`（克隆保留 Line，`PruneUnreachableFunctions` 保持既有可达传播与 inline asm 保守策略）；新增 `machine/unwind.go`（`UnwindInfo`/`UnwindRule`/`UnwindFDE`/`UnwindTable` + `Validate`）与 `Function.Unwind` 并由 verifier 校验，RV32 发射器在 frame layout 后填充 CFA=`sp+frame.size` 及 ra/callee-saved CFA 相对规则（暂不输出 CFI/DWARF/CodeView/unwind 段）。测试见 `machine/ra_hooks_test.go`、`inline_attrs_test.go`、`machine/unwind_test.go`、`riscv/unwind_test.go`、`src/goc/function_line_test.go`，文档见 `docs/debug-unwind.md`；`docs/machine-ir-plan.md` 状态更新为 P1.5 第 1–7 项全部完成。验证：`src/core`/`src/goc`/`src/frontend` 全测、`go vet`、`src/core` `-race`、`testmatrix -categories smoke,snapshot,qemu`（11 cells）、`coregolden` 82/82、x64 `-core-x64` `printf("%.2f")` `.text` 0x41e6 全部通过。
- P1.5 第 5 项（Emitter/object 输出契约）：新增共享包 `src/core/emit`（`OutputAssembly`/`OutputObject` 两边界，`Artifact` 携带 sections/symbols 可见性/relocations/constants/calls/branch fixups 与 `BranchRelaxation` 策略，`Request` 限定 MachineIR 或 Core IR 单一输入，`Capabilities`/`TargetEmitter`/`Run` 先查能力后校验返回 artifact 的 target/output/format 与结构不变量，并预留 `SourceLocations`/`UnwindMetadata`/`Disassembler` 扩展点）。RV32 `riscv.Emitter` 适配现有 GNU asm 发射：报告 `.data`/`.text`、函数入口与 internal/external 符号、global 符号、数据 `riscv_abs32` 与代码 `riscv_call`/`riscv_asm_fixup` 重定位、直接/间接调用点与 runtime helper（`__goc_udivdi3/__goc_uremdi3`、内嵌 softfloat `.globl`）、按最终块布局过滤 fallthrough 的 `OpBr/OpCondBr/OpSwitch` fixup 与 `RelaxAssembler` 策略；对象输出显式报未实现。x64 `src/goc/emit_x64.go` 的 `X64Emitter` 适配既有 Core IR → x64 Intel asm → `goa` 链路（`Request.Core`；MachineIR 输入显式提示 P2）：支持 Intel 汇编与 COFF 对象（`goa.AssembleObject`，固定临时 basename 保确定性），报告 `_start` 入口、`G_` 全局/导出别名、import（含 `extern` 行）、`.rdata` 常量池、`x64_abs64`/`x64_rel32` 重定位、调用点、`jcc/jmp` fixup 与 `RelaxAssembler + ShortBranches`。新增 `src/core/emit/contract_test.go`（artifact 正反例、capability 矩阵、Run 校验）、`src/core/riscv/emit_contract_test.go`（RV32 元数据/限制/runtime helper）、`src/goc/emit_x64_test.go`（x64 汇编+COFF 对象元数据/限制）；文档见 `docs/emitter-contract.md`，`docs/machine-ir-plan.md` 状态更新为 P1.5 第 1–5 项完成。验证：`src/core` 全测、`go vet`、`src/goc` 全测、`tools` 相关单测、`testmatrix smoke,snapshot`、`coregolden` 82/82、x64 `-core-x64` `printf("%.2f")` `.text` 0x41e6。
- P1 合法化第七步（RV32 ILP32 psABI 双字参数规则修正、变参 8 字节对齐、聚合 va_arg 与外部 gcc 对象 ABI 互操作）：核对 `riscv32-unknown-elf-gcc -march=rv32im -mabi=ilp32` 实测后修正第六步中“固定参数偶寄存器对齐”的错误假设——标准 RV32 psABI 的固定 2-word 参数（i64/f64）并不要求偶寄存器：两个寄存器可用时占用连续两个寄存器；仅剩一个寄存器时低字放最后一个寄存器、高字放栈；完全落栈时按 8 字节对齐（前面已有奇数栈 word 时插入一个 padding word）；仅变参 2-word 参数在扁平 a0..a7/栈 word 流中按偶数槽（8 字节）对齐并插入 padding word。`core/target_lowering.go` 为 `LoweredParam` 增加 `PadBefore`（栈对齐 padding word 数，仅 RV32 2-word 栈参数非零），`lowerSignature` 按上述规则计算寄存器/栈位置与 `PadBefore`；`core/lowering.LowerExternalFunction` 与 `riscv.lowerFunction` 在扁平参数流中加入 `PadBefore` 个 padding vreg；RV32 `OpCall` lowering 通过被调函数类型区分固定/变参实参，固定参数只在栈区奇数 word 前插 padding，变参 2-word 参数按偶数槽插 padding。`coregen` 32 位 `evalVaArg32` 支持聚合 `va_arg`：1/2/4/8 字节结构/联合按 `dllRawAggType` 原始整数位读取（8 字节需 8 字节对齐），更大的聚合从槽中读取调用方副本指针并 `emitAggregateCopy` 到新临时对象；64 位整数/双精度仍做 8 字节对齐，f32/f64 位模式 va_arg 保持。测试更新为真实 psABI：`TestLowerRV32PairParamsAndCalls` 校验 `mix(int,long long,int)` 为 4 word（a0,a1/a2,a3）、`stackpair(8×i32,i32,i64)` 为 12 word（8 寄存器 + 栈 word + padding + 2 word pair）并运行得 2000022；`target_lowering_test.go`/`abi_test.go`/`lowering_test.go` 恢复连续寄存器位置并新增 7×i32+i64 跨寄存器/栈与 9×i32+i64 栈对齐 `PadBefore=1` 断言；新增 `TestCoreRiscvAsmRunAggregateVaArg`（S1/S2/S4/S8/S8 union/L 结构聚合变参，1094 与宿主 gcc 一致）与 `TestCoreRiscvAsmRunVariadicFloatAlignment`（7 固定参数后的 double、单固定参数后的 long long、混合 int/long long/double 变参，1432779601 与宿主 gcc 一致）。`tools/rv32qemu` 增加 `-helper-c <C>`（用外部 RISC-V cc 编译伴随对象并与 goc 汇编链接）与 `-expect <value>`（断言返回码），新增 `tools/rv32qemu/testdata/abi/{main,helper}.c` 覆盖 goc 与外部 gcc 对象双向调用：固定 `long long`/`double` 落在奇数寄存器位置、9×i32+`long long` 栈对齐、两边分别实现/调用含 int/double/long long 的变参函数、gcc 侧双精度运算解析到内嵌 softfloat helper；QEMU 返回 `0xaf1`=2801 与宿主 gcc 一致。`tools/testmatrix -categories qemu` 新增 `qemu:rv32-abi-interop` cell（重定向/总 qemu 类别现为 17 个 bench/printf/softfloat 用例 + 1 个互操作用例）；验证：`goc/core/...`、`tools/rv32qemu`/`tools/testmatrix` 单测、`testmatrix -categories qemu` 2 cells 通过、`coregolden` 82/82，x64 `-core-x64` `printf("%.2f")` `.text` 保持 `0x41e6`。

## 9. 当前评估与下一步优先级（95b1ef5 评估；最新快照见上条记录）

- **P0 大函数体积与代码密度（本轮已完成一轮）**：全函数 bitset 图着色（取消 600 热点上限）、全量 liveness peephole（共享 epilogue/分支体/分支集合、setcc/movsxd/自拷贝折叠等）、CFG 逃逸状态与跨块 load CSE、XMM 直接着色/位转换/浮点常量池/帧槽密度排序、goa 自动 rel8 短跳均已落地。`printf("%.2f")` 当前最新为 PE 18,944 B / `.text` 18,687 B（95b1ef5 为 19,968 / 18,850；clang `-Oz` 23,040 / 11,168）；下一批优先候选是 CFG 块布局 chain-cover、常量池/大整数与分支表优化，继续压缩 `vfmt`/`tf128_fmt`/`double_to_hex`，验收保持黄金 82/82、benchmark 不回退并观察大函数编译耗时。
- **P0 正确性测试补强**：增加差分/随机小 C 语料，覆盖指针 `++/--`、复合赋值、数组/结构体、函数指针、volatile/别名；在切换默认后端前作为门槛。
- **P2 对象格式 COMDAT / 按需抽取**：链接期函数级 `.text` GC 与 `.rdata/.data` 顶层数据块回收已由 `gocld` 落地（见上文实现记录）；剩余 `goa` 分节/COMDAT 与库归档抽取工作量较大，仅在明确需要时再做。
- **P1 `fib` / `calls_input` 性能（1.54x）**：这里不是尾递归/累加器模式，而是二叉自递归；优先降低每次调用开销（排查无用 callee-saved 保存/对齐、栈帧与调用区），再评估纯函数递推的定向迭代化。
- **P2 `matmul` 跨步点积 SSE2（2.23x）**：`B[k*8+j]` 需要 gather/pack，SSE2 无原生 gather，收益有限且会增加体积；放在 P0 后做 A/B。
- **暂不优先 `globals` 常量折叠（3.23x）**：差距主要来自 clang 对闭式程序的常量折叠；追平需要“带内存循环求值”，与先前范围决策冲突，除非重新明确调整范围。
- **后置 M3（toscc/RV32/Thumb）**：当前只有共享 IR 与 TargetInfo 骨架。

## 10. 风险与控制

- 最大风险是范围膨胀：每加一种 C 扩展/目标前先评估是否必须进入核心，优先做 goc/TinyOS
  真实程序需要的特性。
- 优化器正确性：所有 pass 必须保留 IR 语义；先小步、可开关、差分测试，不直接复刻
  LLVM 复杂语义（poison/undef/inbounds）。
- 与旧 goc 共存：旧路径保留到 parity 验证完成；不在未验证前切换默认。
- 性能预期：自定义中端短期不如 LLVM；以持续 pass 迭代和真实基准衡量，不承诺立刻追平。
