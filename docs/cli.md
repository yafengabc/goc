# 统一 CLI 与可观测性工具（P1.6 第 4 项）

本文记录 goc 6 层编译器入口的统一下发开关、诊断约定、反汇编/对象转储工具与 golden 流程。旧的 `-emit-core-ir`、`-emit-x64-mir`、`-emit-riscv-mir`、`-emit-riscv-asm`、`-S`、`-c` 全部保留原语义；统一开关只是目标/阶段选择器。

## 统一阶段开关

| 开关 | 语义 | 等价旧开关/说明 |
|---|---|---|
| `-target win64` | Windows x64（默认，别名 `win`/`windows`/`x64`/`pe`） | 原默认目标 |
| `-target linux64` | Linux x64 ELF（别名 `linux`/`elf`/`elf64`） | 原 `-target linux` |
| `-target rv32` | RV32 目标（别名 `riscv`/`riscv32`/`rv32im`） | 用于 `-emit-ir/-emit-mir/-emit-asm/-emit-disasm` |
| `-target rir8` | RIR8/V2 字节码目标（别名 `rir8v2`/`rir8/v2`） | P3 首轮实现；支持 `-emit-ir/-emit-mir/-emit-bytecode/-emit-disasm`，无原生 asm/object |
| `-emit-ir` | 输出 Core SSA IR | `-emit-core-ir`；rv32/rir8 目标分别按 `core.RV32()`/`core.RIR8()` 布局生成 |
| `-emit-mir` | 输出 MachineIR / bytecode IR | x64 → `-emit-x64-mir`；rv32 → `-emit-riscv-mir`；rir8 → RIR8/V2 结构化 bytecode IR |
| `-emit-asm` | 输出目标汇编文本 | x64 → `-S` 语义；rv32 → `-emit-riscv-asm` |
| `-emit-x64-asm` | x64 MachineIR 直接发射汇编文本 | 覆盖标量 GPR/XMM、varargs、内部聚合 ABI 与 inline asm；默认 Intel/goa 方言，可用 `-x64-syntax` 切换 GAS AT&T |
| `-emit-x64-obj` | x64 MachineIR 直接装配可重定位对象 | 复用 `goa.AssembleATTObject`/`AssembleObject`（COFF/ELF，按 `-target`）；内部符号由 `amd64.InternalSymbols` 分类 |
| `-x64-syntax=att\|intel` | 选择 `-emit-x64-asm`/`-emit-x64-obj` 的输出方言 | `att`/`gas`/`gnu` 输出 GAS AT&T；`intel` 默认；仅与 `-emit-x64-asm`/`-emit-x64-obj` 搭配，否则明确报错 |
| `-emit-obj` | 输出可重定位目标文件 | `-c`；rv32 原生对象尚未实现，明确报错 |
| `-emit-disasm` | 输出反汇编文本 | 支持 `-target rv32` 与 `-target rir8`；rir8 输出解码后的字节码/标签清单 |
| `-emit-bytecode` | RIR8/V2 二进制字节码镜像输出 | 需搭配 `-target rir8`；与 `-emit-disasm` 互斥，不静默回退到 x64 |
| `-core-mir-x64` | 使用 Core IR + x64 MachineIR 路径生成 Windows x64 可执行/对象/汇编 | 与 `-core-x64` 对照，82 个 golden 全通过；默认路径仍保持旧 x64 oracle，`tools/coregolden -mir-x64` 可做 A/B |
| `-verify-mir` | MIR 路径使用 `VerifyFull` | 等价 `-mir-verify=full` |
| `-dump[=core|mir|all]` | 向 stderr 输出阶段快照 | 不带值等同 `all`；`ir` 是 `core` 别名；输出带稳定标题 |
| `-stats` / `-stats-json` | 分阶段统计（§5.3） | 沿用既有实现；`-pass-trace` 记录 pass 增量 |

语义约定：

- 统一开关与顺序无关：`-emit-mir -target rv32` 与 `-target rv32 -emit-mir` 等价。
- `-emit-ir/-emit-mir/-emit-*` 指定 `-o <file>` 时写入该文件，否则写到 stdout；`-emit-asm` 的 x64 路径沿用 `-S` 的 `outputPaths` 规则（`-S -o app.s` 直接写该文件）。`-emit-x64-asm` 输出 MachineIR 汇编文本（例如 `goc -emit-x64-asm -x64-syntax=att -o app.s app.c`），`-emit-x64-obj` 直接输出 COFF/ELF 可重定位对象（例如 `goc -emit-x64-obj -x64-syntax=att -target linux64 -o app.o app.c`），不改变旧 `-S`/`-emit-asm` 后端。
- `-emit-x64-asm`/`-emit-x64-obj` 覆盖标量 GPR/XMM（含 f32/f64）、Win64/SysV64 varargs、内部指针/sret 聚合 ABI 与 inline asm；SysV `va_list` 真 24 字节前端类型、聚合 `va_arg` 与外部结构体 byval/sret ABI 等未对等能力由发射器明确诊断。AT&T 文本可交给 `goa.AssembleATTObject` 或 gcc/clang 汇编器，`-emit-x64-obj` 走同一 goa AT&T 对象写出链路。
- `-dump` 的快照格式为 `== goc dump <core|mir> @<target> ==\n<文本>`，同一输入两次运行逐字节一致；Core 快照是优化后的 Core IR，MIR 快照是 lowering 后（若启用 `-*-mir-opt` 则再经过优化）的 MIR 文本。
- RIR8/V2 是 Core SSA IR 之后的独立字节码后端（不走 `core/machine` 的 RA/帧布局/原生 ABI 与 COFF/ELF 链路），P3 首轮已支持 `-target rir8 -emit-bytecode/-emit-disasm/-emit-mir/-emit-ir`；浮点、varargs、间接调用/函数指针、inline asm、i128、超过 13 个参数/实参、超过 256 个常量池项以及未启用槽压缩时的超量 SSA 值都会明确诊断，不静默截断。RV32 原生对象/链接仍未实现，遇到时返回明确错误而不是生成错误目标。

## 诊断与源位置

- `machine.Module.Verify`（light + strong）的错误带函数名、块号与块内指令索引，例如 `func @f: b0:3: bad br target 99`；若指令带源位置，追加 `(file.c:7)` 形式的后缀。`VerifyPhysical` 与 `riscv.VerifyPostRA` 的指令级错误带 `bN:i`，`VerifyRA`/frame 级错误带具体的 vreg、参数、栈槽或帧区域描述。
- `machine.Instr.Loc` 预留 `SourceLoc{File, Line, Col}`，是纯元数据字段：优化可复制/丢弃/留空，不影响语义、打印/解析回环或 fuzz。当前 `riscv`/`amd64` lowering 从 `core.Instr.Line` 传播 `Line`，`File/Col` 留给后续前端/调试信息填充；DWARF/CodeView/`unwind` 尚未实现，但不需改动 IR 形状。
- `src/core/cmd/mirtool` 保留 `-verify -print -passes -fixture -stats -stats-json -pass-trace` 并新增 `-dump`：在 pass 前后把模块文本按 `== mirtool dump module N before/after ==` 输出到 stderr；解析/验证错误均带位置或函数/块/指令索引。

## RV32 反汇编文本

`riscv.Disassemble(text)` 复用仓内解释器的汇编解析与校验，把 `EmitModule` 输出的 RV32 汇编规范化为带 4 字节地址和标签的确定性清单：

```text
; rv32 disassembly: 6 instructions
00000000 <main>:
00000000:  addi     sp, sp, -16
00000004:  sw       ra, 12(sp)
...
```

CLI 用法：`goc -target rv32 -emit-disasm -o out.dis t.c`。这是文本层反汇编接口；RIR8/V2 字节码解码/反汇编见下一节。

## RIR8/V2 字节码、反汇编与 VM

RIR8/V2 是独立于原生 MachineIR 的字节码目标，位于 Core SSA IR 之后，由 `src/core/rir8` 实现并自带 `OpTable`/`TargetInfo`、bytecode IR、verifier、目标局部优化（去 nop、跳转线程化、不可达块裁剪）、分支松弛编码/解码、反汇编与 VM。

- 编码格式：8 位 opcode + 8 位 slot/const/func 索引；每个 VM 帧有 256 个 64 位 slot（参数位于 `0..ParamCount-1`，调用 staging 为 `240..252`，scratch 为 `253..255`）；每个函数常量池最多 256 项（`ConstInt`/`ConstAddr`）；模块函数表最多 256 项。值按目标类型宽度规范化（有符号扩展/无符号零扩展）。
- 分支：结构化 IR 用块号目标；编码器先尝试 8 位相对短分支，越界时松弛为 16 位相对偏移的 `jmp16/jnz16/jz16`；反汇编按指令边界输出目标标签。
- 镜像：`RIR8` magic、版本 2、入口/函数/全局计数、函数名/参数数/帧大小/常量池/代码、全局数据与 64 位符号重定位；VM 将全局按 LP64 对齐从 `0x10000` 起布局，栈帧向下分配，外部函数由 `rir8.Options.Host` 提供，外部数据由 `Options.ExternGlobals` 绑定。
- CLI 用法：
  - `goc -target rir8 -emit-bytecode -o t.rir8 t.c`
  - `goc -target rir8 -emit-disasm -o t.dis t.c`
  - `goc -target rir8 -emit-mir -o t.mir t.c`（结构化 RIR8 bytecode IR）
  - `goc -target rir8 -emit-ir -o t.ll t.c`（`core.RIR8()` Core SSA IR）
  - `cd src/core && go run ./cmd/rir8run ../../t.rir8`（默认运行 `main`；支持 `-entry`、`-args`、`-max-steps`）
- 当前支持整数/指针标量（8/16/32/64 位宽度、GEP/load/store、全局数据/字符串/重定位、直接调用、switch/select、phi 边并行拷贝、内部聚合 sret 传递）；VM 对除零、空/越界内存访问、trap、步数与调用深度上限返回明确错误。
- 暂不支持（明确报错）：浮点运算/类型、varargs/va_start、间接调用/函数指针、inline asm、i128、超过 13 个参数/实参、常量池超过 256 项；当前未做跨函数/块槽压缩，单函数 SSA 值超过 240 个也会报错。RIR8 不提供 libc 宿主实现，CLI `rir8run` 适合无 stdio 的整数/指针语料（例如 `bench/input` 与 `bench/toscc`）；需要外部调用时在 Go 侧通过 `rir8.Options.Host` 注入。

## PE/ELF 最小转储工具

`src/cmd/objdump` 封装 `gocld.DumpObject`，只依赖 Go 标准库 `debug/pe`、`debug/elf`，输出段（sections）、符号（symbols）和重定位（relocations）三张表；不指定选择开关时三张表全打，指定后只打所选表：

```powershell
Set-Location src
go build -o ..\bin\objdump.exe .\cmd\objdump
..\bin\objdump.exe -sections -symbols -relocs ..\bin\t.o
```

- PE/COFF：打印 COFF header 的 machine/characteristics、节 virtual address/offset/size/characteristics/reloc 表位置与数量、COFF 符号表（含 aux 计数与原始索引）、节的 COFF relocation（offset/type/symbol）；PE 镜像同样可读（无 COFF 符号/重定位时打印 `(none)`）。
- ELF32/ELF64：打印 class/type/machine/entry、节表全部字段、`.symtab`/`.dynsym` 符号、`SHT_REL`/`SHT_RELA` 重定位（含 addend）；32/64 位与大小端均由文件头决定。
- 输出顺序严格按文件/节/表原始顺序，无 map 遍历，因此同一文件重复转储逐字节一致；测试覆盖 COFF 对象、ELF64 对象、过滤选项与重复输出一致性。

## golden 生成/检查/diff 流程

`tools/goldenguard` 用于 Core IR、MIR、汇编、反汇编、stats 等文本文档的快照，不局限于目标文件：

```powershell
# 在仓库根目录先把 goldenguard 构建到 bin/
Set-Location tools
go build -o ..\bin\goldenguard.exe ./goldenguard
Set-Location ..\goc

# 生成/更新
..\bin\goldenguard.exe -golden testdata\foo.mir -update -- `
  ..\bin\goc.exe -target rv32 -emit-mir testdata\foo.c
# 检查（默认打印统一 diff，退出码 1 表示不一致，2 表示执行/文件错误）
..\bin\goldenguard.exe -golden testdata\foo.mir -- `
  ..\bin\goc.exe -target rv32 -emit-mir testdata\foo.c
```

- 比较前统一把 CRLF 归一化为 LF，避免 Windows/Linux 行尾差异误报。
- 不一致时输出 `--- a/<path>` / `+++ b/<path>` 单 hunk unified diff（3 行上下文）。
- `-diff=false` 只报告不一致不打印 diff；`-update` 自动创建父目录并覆盖 golden。
- 该工具已纳入 CI 的 `go vet ./...`、`go test ./...` 与独立构建步骤。
