# 外部工具链依赖（ABI / 对象互操作测试）

`src/goc/abi_interop_test.go` 中的互操作测试会把 goc 生成的对象与系统 clang/gcc 生成的对象链接并运行。外部编译器不随仓库分发，属于**环境依赖**：

- 测试按 `GOC_CLANG` / `GOC_GCC` 查找可执行文件；未设置时回退到 `PATH` 中的 `clang` / `gcc`。
- 找不到可执行文件或 `--version` 执行失败时，对应子测试 `t.Skipf` 跳过，不会把缺少工具链误报成 ABI 失败。
- 找到工具链时，编译、链接或运行失败都是真实门禁失败；测试日志会打印实际使用的版本和路径，便于复现。

## 已验证版本

| 工具 | 版本 | 路径 / 目标 | 验证环境 |
|---|---|---|---|
| clang | `clang version 23.1.4`（MSYS2 MINGW-packages） | `C:\msys64\ucrt64\bin\clang.exe`，`x86_64-w64-windows-gnu` | Windows x64，P1.6 第 3 项落地时 |
| gcc | `gcc.exe (Rev6, Built by MSYS2 project) 16.2.0` | `C:\msys64\ucrt64\bin\gcc.exe`，`x86_64-w64-windows-gnu` | Windows x64，P1.6 第 3 项落地时 |

基线以这两个版本为准；其他版本通常也可用，但只有上述版本作为当前验收记录。CI 机器上若没有对应工具链，测试会跳过，不会把未固定路径当唯一门禁。

## 运行方式

PowerShell（在仓库根目录）：

```powershell
$env:GOC_CLANG = 'C:\msys64\ucrt64\bin\clang.exe'
$env:GOC_GCC   = 'C:\msys64\ucrt64\bin\gcc.exe'
Set-Location src\goc
go test -run 'TestABIInteropWin64|TestABIInteropCoreX64ScalarSubset|TestCOFFObjectSymbolsRelocationsLinkRun|TestELFCrossObjectLinkAndRun' -v -count=1 .
```

bash（在仓库根目录）：

```bash
export GOC_CLANG=/usr/bin/clang
export GOC_GCC=/usr/bin/gcc
cd src/goc
go test -run 'TestABIInteropWin64|TestABIInteropCoreX64ScalarSubset|TestCOFFObjectSymbolsRelocationsLinkRun|TestELFCrossObjectLinkAndRun' -v -count=1 .
```

## 覆盖范围

- **`TestABIInteropWin64`**（Windows）：goc 旧默认 x64 后端与 clang/gcc 对象互调。
  - 正向：goc 编译 `main`，外部对象提供 `ext_*` helper（8 个整数参数、混合 int/double、float/double 返回、整型与混合 varargs、`Pair`/`Small4`/`Small2`/`One`/`Big` 结构体按值传参与返回、实参修改隔离、公开全局与字符串直接读写、回调 goc 函数、`-O0` frame 的 Win64 shadow space 与 16 字节栈对齐、`__imp_GetCurrentProcessId` DLL 导入）。
  - 反向：goc 编译 `main` 驱动和 goc helper，外部对象编译 `bridge_run`，验证外部代码调用 goc 函数、结构体/浮点/varargs/公开全局/字符串。
- **`TestABIInteropCoreX64ScalarSubset`**（Windows）：`-core-x64` 后端的标量/浮点/varargs/全局直接读写/字符串/回调/shadow space/栈对齐/DLL 导入子集，clang 与 gcc 均覆盖。结构体按值属于 P2 parity 项，不在当前门禁内。
- **`TestCOFFObjectSymbolsRelocationsLinkRun`**（Windows）：clang/gcc 对象含 `static` 函数、函数指针 `.data` 重定位、`.bss` 数组、double 常量、switch 分支和超长 COFF 符号名；经 goc 链接器与 goc 对象链接后运行。
- **`TestELFCrossObjectLinkAndRun`**（跨平台，需要 clang）：clang 以 `--target=x86_64-unknown-linux-gnu -O1` 编译 ELF64 对象，goc 以 Linux 目标编译 ELF64 对象；检查对象魔数、符号表定义/未定义符号及 `SHT_RELA` 重定位段，链接成 `ET_EXEC` 后用仓库内 `tools/elfcheck` 模拟执行并验证读写跨对象全局。

## 约定与已知边界

- 混合对象链接的 PE 入口当前由 **goc 编译单元提供 `main`**（`_start` 启动桩随 goc 对象一起链接）；仅由外部编译器对象定义 `main` 时，goc 链接器不会自动补启动桩，返回后无法正常退出。
- 外部 C 的 `long` 在 Windows 目标（LLP64）为 4 字节，而 goc 当前内部 `long` 为 8 字节；互操作测试统一使用 `int`、`long long`、`short`、`char`、指针和浮点类型，避免把宽度差异混入门禁。
- ELF 测试的 goc `main` 写成无分支直线表达式，因为 `tools/elfcheck` 只解释当前覆盖的指令子集，不支持 `JNE` 等分支和部分扩展 load；真实的 C 分支/循环由仓库其他原生执行测试覆盖。
- 外部 helper 读取字符串时使用 `const volatile unsigned char *` 逐字节访问，避免 clang 把 `strlen` 一类循环识别为 builtin 后引入 goc 链接器未提供的 libc 符号。
- 这些测试验证对象级 ABI/重定位和链接后的实际执行，不替代 `run_tests.sh` / `run_tests_linux.sh` 的端到端套件；本地验收命令见 `docs/machine-ir-plan.md` §8。
