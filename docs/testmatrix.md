# 统一测试矩阵与门禁（P1.6 第 5 项）

`tools/testmatrix` 是 P1.6 的 Go 测试/快照入口：组合已有单测、golden、解释器差分、ABI 互操作和体积/耗时快照，不替代也不重写现有测试套件。输出为确定性文本行 + 可选 JSON 报告；任何 `fail`（含快照回归）退出码为 1，参数/环境错误退出码为 2。

## 快速使用（Windows / Linux）

```powershell
# Windows（PowerShell，仓库根目录）
Set-Location C:\Users\SONG\Documents\Projects\goc
Set-Location tools
go build -o ..\bin\testmatrix.exe .\testmatrix
Set-Location ..
.\bin\testmatrix.exe -categories unit,smoke,golden,diff,abi,snapshot
```

```bash
# Linux（仓库根目录）
(cd tools && go build -o ../bin/testmatrix ./testmatrix)
./bin/testmatrix -categories unit,smoke,golden,diff,abi,snapshot
```

- 不带 `-goc` 时，runner 会用 `go build -tags goc` 从当前源码构建临时 goc（并记录 `build:goc` cell），保证测到的是当前工作树而不是旧的 `bin/goc`。
- 已有构建产物可传 `-goc <path>` 跳过临时构建。
- `-json` 把进度改写到 stderr、stdout 只输出一份 JSON 报告；`-report <file>` 同时落盘。
- 中断/失败不会复用工作目录：每次运行在系统临时目录下新建 `goc-testmatrix-*`，结束时清理。

## 测试类别

| 类别 | Cell | 内容 |
|---|---|---|
| `unit` | `unit:frontend/core/common/gocld/goa/tools`、`unit:goc-cli` | 各 Go 模块 `go test ./...`；`src/goc` 默认只跑 `TestParseArgs|TestUnified`，`-full` 时追加完整 `src/goc` 包（`unit:goc-full`，较慢） |
| `smoke` | `smoke:x64-mir/<level>`、`smoke:rv32-asm/<level>`、`smoke:x64-dump`、`smoke:rv32-disasm` | 对 `bench/input/array_sum.c` 按 target × verify level（`off/light/full`）跑 `-emit-mir` / `-emit-asm`，并检查 `-dump=core`、RV32 反汇编文本输出 |
| `golden` | `golden:core-x64` | 构建并运行 `tools/coregolden -goc <goc>`；82 个 core-x64 golden。非 Windows 跳过（golden 依赖执行 Windows PE） |
| `diff` | `diff:core-interp`、`diff:goc-interp` | `src/core/interp` 单测；`src/goc` 的 `TestInterp|TestPassDiff` 三路/逐 pass 差分 |
| `abi` | `abi:cross-toolchain` | `src/goc` 的 clang/gcc ABI 互调与 COFF/ELF 互操作测试；缺少外部工具链时由测试自身 skip |
| `snapshot` | `snapshot:bench` | 编译 `bench/input/*.c` + `bench/toscc/*.c` 共 15 个用例，记录 `.text`/文件/汇编大小与编译耗时；与基线比较大小回退 |
| `qemu`（可选） | `qemu:rv32-bench` | 用外部 RV32 交叉工具链 + `qemu-system-riscv32` 跑 15 个 bench 用例 + `tools/rv32qemu/testdata/{printf,softfloat}.c`（输出/软浮点返回值对拍，共 17 例），与仓内 `rv32run -host-runtime` 对拍；工具缺失时 skip；不在默认类别列表中 |
| `qemu`（可选） | `qemu:rv32-abi-interop` | 同一外部工具链下，用 `rv32qemu -helper-c` 将 `tools/rv32qemu/testdata/abi/helper.c` 编译为 gcc 对象并与 goc 生成的 `main.c` 汇编链接，在 QEMU 中验证双向 RV32 ILP32 psABI/varargs/softfloat 互操作（期望返回 2801）；工具缺失时随 `qemu` 跳过 |

默认矩阵为 `x64,rv32` × `off,light,full` × 全部 6 类。Windows 上完整默认矩阵约 7 分钟，主要耗时是 82 个 golden 的编译/执行（本机约 334s）；只跑门禁可先跑 `-categories smoke,snapshot`（约 25s）。

可选的 `qemu` 类别需要在 PATH 中找到 RV32 交叉编译器（`riscv32-unknown-elf-gcc` 或 `riscv64-unknown-elf-gcc`，后者配 `-march=rv32im -mabi=ilp32`）与 `qemu-system-riscv32`（或用 `GOC_RISCV32_CC` / `GOC_QEMU_RISCV32` 覆盖，缺失时该 cell 明确 skip）。独立工具用法与启动模板见 `docs/rv32qemu.md`；它把 goc 生成的 RV32 汇编用裸机 `start.S`/`link.ld` + 弱符号输出 runtime（`printf/puts/putchar`）链接成 ELF，在 `qemu-system-riscv32 -machine virt` 上运行，并把 `main` 返回值与 UART 输出和仓内 `rv32run -host-runtime` 比对。当前实现不进入默认类别，以免无外部工具的环境变慢或失败。文档中的 `docs/toolchain.md` 记录了交叉工具链版本/路径约定；Ubuntu 24.04 对应包为 `gcc-riscv64-unknown-elf`（universe）与 `qemu-system-misc`（提供 `qemu-system-riscv32`）。

## 参数

| 参数 | 默认 | 说明 |
|---|---|---|
| `-root` | 从 cwd 向上找 `src/examples` | 仓库根目录 |
| `-goc` | 空（临时 `go build -tags goc`） | 指定现有 goc 可执行文件 |
| `-categories` | `unit,smoke,golden,diff,abi,snapshot` | 逗号分隔；输出按 `unit→smoke→golden→diff→abi→snapshot` 规范顺序 |
| `-targets` | `x64,rv32` | `x64`、`rv32` |
| `-verify-levels` | `off,light,full` | MIR `-mir-verify` 级别 |
| `-snapshot` | `tools/testmatrix/snapshots/<goos>-<goarch>.json` | 基线路径；相对路径按仓库根解析 |
| `-update` | false | 写入/合并基线而不是检查 |
| `-time-slack` | 0 | 0 只记录耗时不做门禁；>0 时阈值 `baseline*slack + 100ms` |
| `-json` | false | stdout 仅输出 JSON 报告 |
| `-report` | 空 | 额外写 JSON 报告文件 |
| `-full` | false | 追加完整的 `src/goc` 单测包 |
| `-x64-target` | Windows=`win64`，其他=`linux64` | 快照的 x64 目标 |
| `-cell-timeout` | 15m | 单个 cell 超时 |

非法类别/target/verify level/`-x64-target`、空列表、仓库根或 goc 缺失都会在退出码 2 给出明确诊断。

## 快照基线

基线文件：

- `tools/testmatrix/snapshots/windows-amd64.json`（`x64_target=win64`，15 例）
- `tools/testmatrix/snapshots/linux-amd64.json`（`x64_target=linux64`，15 例；当前由 Windows 交叉编译生成，大小与目标 PE/ELF 格式无关，耗时字段仅作记录、默认不门禁）

当前基线总量：

| 指标 | Windows（win64 PE） | Linux（linux64 ELF） |
|---|---:|---:|
| x64 `.text` 合计 | 1909 B | 7912 B |
| x64 文件大小合计 | 23040 B | 29167 B |
| rv32 汇编文本合计 | 13581 B | 13581 B |
| 用例数 | 15 | 15 |

口径说明：

- x64 快照在 `win64` 上走 `-core-x64 -O1 -target win64`，解析 PE 节 VirtualSize；在 `linux64` 上走当前 `-O1 -target linux64`（legacy x64 后端）解析 ELF 节 Size，因为 core x64 后端目前只支持 Win64（SysV/Linux64 对象路径随 P2 MachineIR/x64 工作补齐，届时切换口径并更新基线）。
- ELF/PE 的 `.text` 统计包含 `.text`、`.text.*`、`.text$*`（COFF 节名会按 8 字节空格/NUL 填充，比较前会裁剪）。
- rv32 当前没有原生对象/链接链路，记录的是 `-target rv32 -emit-asm -O1` 的汇编文本字节数，不是最终机器码 `.text`。
- `bytecode_bytes` 在 RIR8/V2（P3）落地前固定为 JSON `null`，不参与比较；P3 接入 bytecode verifier/disassembler/VM 对拍后再填值。

`-update` 行为：先读取旧基线，按用例名合并——当前 run 只选 rv32 时保留旧基线的 x64 字段，只选 x64 时保留旧 rv32 字段；未在当前 run 出现的新/旧用例按旧基线保留。基线 `x64_target` 与当前 `-x64-target` 不一致时直接报错，避免把 Win64 PE 与 Linux64 ELF 混比；交叉生成 Linux 基线时使用独立文件，例如：

```powershell
.\bin\testmatrix.exe -categories snapshot -x64-target linux64 `
  -snapshot tools\testmatrix\snapshots\linux-amd64.json -update
```

检查行为（不带 `-update`）：

- 基线缺失/不可读：`snapshot.status=missing`，记 pass 并提示运行 `-update`（首次 bootstrap 不阻塞）。
- 每个共同用例比较 `x64_file_bytes`、`x64_text_bytes`、`rv32_asm_bytes`、非空 `bytecode_bytes`；当前值或基线值为 0 表示该指标未选中/未采集，跳过。
- 任一指标增长即失败，输出结构化 `Regression{case,metric,baseline,current,growth}` 以及文本 `REGRESSION ...` 行，`snapshot.status=regressions`，退出码 1。
- 耗时只在 `-time-slack > 0` 时门禁：`current > baseline*slack + 100ms` 记为 `x64_compile_ms` / `rv32_compile_ms` 回归。

## JSON 输出

`-json` 的顶层报告结构（稳定字段）：

```json
{
  "tool": "testmatrix",
  "schema": 1,
  "root": "...",
  "goos": "windows",
  "goarch": "amd64",
  "categories": ["smoke", "snapshot"],
  "targets": ["x64", "rv32"],
  "verify_levels": ["off", "light", "full"],
  "cells": [
    {"name": "smoke:x64-mir/full", "target": "x64", "category": "smoke", "verify": "full", "status": "pass", "duration_ms": 637.5, "detail": "bytes=1493"}
  ],
  "snapshot": {
    "path": ".../windows-amd64.json",
    "status": "ok",
    "x64_target": "win64",
    "cases": 15,
    "x64_text_baseline": 1909,
    "x64_text_current": 1909,
    "rv32_asm_baseline": 13581,
    "rv32_asm_current": 13581
  },
  "pass": 10,
  "fail": 0,
  "skip": 0
}
```

Cells 顺序固定为执行顺序（`build:goc` 在最前，若需要）；文本汇总行格式为 `testmatrix: pass=N fail=N skip=N (goos=... goarch=...)`。`snapshot.regressions` 仅在非空时出现。

## 单元测试与 CI

`tools/testmatrix/main_test.go` 覆盖列表解析/类别与 verify 规范化、COFF 节名填充裁剪、大小回归排序与零值跳过、耗时门禁阈值、跨目标合并保留未选中字段、摘要汇总与 delta、快照 JSON 往返/schema 拒绝/空 `bytecode_bytes`、坏对象解析拒绝。

CI（`.github/workflows/ci.yml`）：

- Linux job：`gofmt -l` 检查含 `tools/testmatrix`、`tools/rv32qemu`；`go vet ./...`（`tools` 模块覆盖）；构建 `bin/testmatrix`；运行 `testmatrix -categories smoke,snapshot`（Linux 上跳过 Windows-only golden）；随后以 best-effort 安装 `gcc-riscv64-unknown-elf` 与 `qemu-system-misc` 并运行 `testmatrix -categories qemu`（工具缺失时该 cell 自动 skip，不使 CI 变红）。
- Windows job：`tools` 的 `go test ./...` 自动运行 testmatrix 单测；额外构建并运行 `bin/testmatrix.exe -categories smoke,snapshot`，对 PE 与 RV32 汇编基线做门禁。

本地已执行的结果（Windows）：`unit` 8 pass/1 skip（`unit:goc-full` 默认跳过）、`smoke`（含 build cell）9 pass、`golden`（含 build）2 pass 且 `core-x64 golden: pass=82 fail=0 skip=0`（约 334s）、`diff+abi` 联合运行 4 pass（build、`diff:core-interp` 1.3s、`diff:goc-interp` 约 35s、`abi:cross-toolchain` 约 34s）、`snapshot` Windows/Linux 基线均 `ok`；回归注入用例（人为调低 `arith.x64_text_bytes`）得到 `1 regression(s)`、`fail=1`、退出码 1。Linux 侧需在 Linux 环境确认 `smoke,snapshot`（工作树跨平台逻辑已按 Linux 路径设计，本机 Windows 交叉验证了 `-x64-target linux64` 的 ELF 快照）。
