# RV32 QEMU 外部执行验证（`tools/rv32qemu`）

`tools/rv32qemu` 是独立于仓内解释器 `rv32run` 的第二套 RV32 执行验证：

```text
C 源码
  → goc -target rv32 -emit-asm -O1（Core IR → RV32 MIR → RA/phi/frame → GNU 风格汇编）
  → riscv32-unknown-elf-gcc 汇编 + 裸机 start.S/link.ld 链接（RV32IM/ILP32）
  → qemu-system-riscv32 -machine virt
  → main 返回值经 virt UART0 输出 8 位十六进制 → 与 rv32run 对拍
```

## 用法

```powershell
# 在仓库根目录；先把 goc/rv32run 构建到 PATH 可找到的位置（或显式传路径）
cd tools
go build -o ..\bin\rv32qemu.exe .\rv32qemu
cd ..
Push-Location src\core; go build -o ..\..\bin\rv32run.exe .\cmd\rv32run; Pop-Location
Push-Location src; go build -tags goc -o ..\bin\goc.exe .; Pop-Location

.\bin\rv32qemu.exe -goc .\bin\goc.exe -oracle .\bin\rv32run.exe `
  .\bench\toscc\matmul.c .\bench\toscc\crc32.c .\bench\toscc\calls.c
```

参数：

- `-goc`：goc 可执行文件（默认 PATH 中的 `goc`）
- `-cc`：RISC-V 交叉编译器（默认依次找 `riscv32-unknown-elf-gcc`、`riscv64-unknown-elf-gcc`；Windows MSYS2 用前者，Ubuntu `gcc-riscv64-unknown-elf` 用后者）
- `-qemu`：QEMU system 可执行文件（默认 `qemu-system-riscv32`）
- `-oracle`：可选，`rv32run` 路径；指定时逐例比较 QEMU 与解释器返回值以及控制台输出
- `-helper-c`：可选，伴随 C 源文件；用外部 `-cc` 以 `-march=rv32im -mabi=ilp32 -O1 -ffreestanding -c` 编译为对象并与 goc 汇编一起链接（仅允许单个输入，用于跨对象 ABI 互操作测试）
- `-expect`：可选，期望的 32 位返回值（十进制或 `0x` 十六进制）；不匹配时该用例失败
- `-work` / `-keep`：保留中间 `.s`/`.elf` 便于排查
- `-timeout`：单用例超时（默认 30s）

输出行（确定性）：

```text
qemu: case=matmul value=0x33154f80 status=ok asm=1886 elf=6128 ms=806.0 oracle=0x33154f80 match=true
```

非零退出码：任一用例编译/QEMU/比对失败；缺工具或参数错误返回 2。

## 启动模板

工具内置最小裸机启动：

- 在 `.bss` 预留 256 KiB 栈并把 `sp` 指向栈顶
- `call main`
- 在返回值前输出记录分隔符 `0x1e`，随后是按 8 位十六进制写入 UART0（`0x10000000`）的 `a0`（main 返回值）与换行；分隔符之前的字节即 guest 控制台输出
- 写 SiFive test finisher（`0x100000`）的 `FINISHER_PASS`（`0x5555`）让 QEMU 退出 0
- 链接脚本把入口 `_start` 放在 `0x80000000`（QEMU virt 内核加载地址）

同时链接一个弱符号输出 runtime（`runtime.go` 内嵌汇编，用户强符号可覆盖）：

- `putchar` / `puts`：直接写 UART0
- `printf`：支持 `%d %u %x %s %c %%` 子集（无宽度/精度/浮点；超过 a7 的变参从调用方栈读取），用 `divu/remu` 做十进制/十六进制转换
- 普通变参调用由 goc RV32 lowering 按标量/指针 word 展平（2-word 变参按偶数槽/8 字节对齐；变参函数定义支持 `va_start`/`va_arg` 的标量、浮点、64 位整数及聚合类型）；RV32 目标跳过 x64 的 printf_lite 特化，直接调用外部 `printf` 符号
- oracle 侧 `rv32run -host-runtime` 用 Go 实现同一 `printf/puts/putchar` 子集并捕获输出；`-result-file` 把返回值单独写入文件，stdout 保持纯 guest 输出

## 与 testmatrix 集成

`tools/testmatrix -categories qemu` 会构建 `rv32qemu` 和 `rv32run`，对 `bench/toscc/*.c` + `bench/input/*.c` 共 15 个用例以及 `tools/rv32qemu/testdata/printf.c`（输出/返回值对拍）、`testdata/softfloat.c`（f32/f64 软浮点返回值）执行上述流程；工具链不在 PATH 时该 cell 标记 `skip`，不影响默认矩阵。`qemu:rv32-abi-interop` cell 另外用 `-helper-c tools/rv32qemu/testdata/abi/helper.c -expect 2801 tools/rv32qemu/testdata/abi/main.c` 验证 goc 与外部 gcc 对象的 RV32 ILP32 psABI 双向互操作（奇数寄存器位置的 long long/double、栈对齐参数、双向 varargs 与 softfloat helper 解析）。

## 已验证结果（本机 Windows，MSYS2 UCRT64）

工具链：`riscv32-unknown-elf-gcc`（MSYS2）与 `qemu-system-riscv32`。15/15 bench 用例在 QEMU 与 `rv32run` 下返回值逐位一致，并与宿主 gcc 对拍一致：

| 用例 | 结果 | 用例 | 结果 |
|---|---:|---|---:|
| arith | 0x00000103 | calls | 0x00000195 |
| crc32 | 0x4bd07fe5 | fib | 0x0000b520 |
| globals | 0x0000028b | ifexpr | 0x0000037e |
| loops | 0x000005cc | matmul | 0x33154f80 |
| sieve | 0x0000002e | sort | 0x0000cf0a |
| spill | 0x0000504f | unsigned | 0xff08bf70 |
| array_sum | 0x0001c000 | calls_input | 0x00000a18 |
| sort_input | 0x00021ecd | | |

另经 `tools/rv32qemu/testdata/printf.c` 验证带输出用例：

```text
hello -42 world A dead 4000000000 %
line2
Z
return 7
```

QEMU 与 `rv32run -host-runtime` 的控制台输出与返回值均一致。

Linux 环境下等价命令见 `docs/testmatrix.md`；Ubuntu 24.04 已确认包 `gcc-riscv64-unknown-elf`（universe，提供 `riscv64-unknown-elf-gcc`，`-march=rv32im -mabi=ilp32` 可生成 RV32）与 `qemu-system-misc`（提供 `qemu-system-riscv32`），CI Linux job 以 best-effort 安装后运行 `testmatrix -categories qemu`。
