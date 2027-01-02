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
- `-cc`：RISC-V 交叉编译器（默认 `riscv32-unknown-elf-gcc`）
- `-qemu`：QEMU system 可执行文件（默认 `qemu-system-riscv32`）
- `-oracle`：可选，`rv32run` 路径；指定时逐例比较 QEMU 与解释器返回值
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
- 将 `a0`（main 返回值）按 8 位十六进制写入 UART0（`0x10000000`），再输出换行
- 写 SiFive test finisher（`0x100000`）的 `FINISHER_PASS`（`0x5555`）让 QEMU 退出 0
- 链接脚本把入口 `_start` 放在 `0x80000000`（QEMU virt 内核加载地址）

> 仅适用于返回 `int` 的 freestanding `main` 用例；不依赖 libc/syscall。需要输出/varargs/浮点的程序需另加 runtime/semihosting shim。

## 与 testmatrix 集成

`tools/testmatrix -categories qemu` 会构建 `rv32qemu` 和 `rv32run`，对 `bench/toscc/*.c` + `bench/input/*.c` 共 15 个用例执行上述流程；工具链不在 PATH 时该 cell 标记 `skip`，不影响默认矩阵。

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

Linux 环境下等价命令见 `docs/testmatrix.md`；CI 如需启用，安装交叉 binutils/gcc 与 `qemu-system-misc`（提供 `qemu-system-riscv32`）后将 `qemu` 加到 `-categories` 即可。
