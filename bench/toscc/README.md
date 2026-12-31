# toscc scalar benchmark corpus

The 12 `.c` files in this directory are copied from
`TinyOS/toscc/tests/cases/` for cross-compiler size/speed comparison between
clang 23.1.4 `-Os` and goc's new core x64 backend. Expected program results
(full `int` return value):

| case | result |
|---|---:|
| arith | 259 |
| calls | 405 |
| crc32 | 1271955429 |
| fib | 46368 |
| globals | 651 |
| ifexpr | 894 |
| loops | 1484 |
| matmul | 857034624 |
| sieve | 46 |
| sort | 53002 |
| spill | 20559 |
| unsigned | -16203920 |

Both clang `-Os` and goc `-core-x64` produce these results on Windows x64.

Compilers used:
- clang 23.1.4: `clang --target=x86_64-w64-windows-gnu -Os -nostdlib -Wl,-e,_start`
  with a tiny freestanding `_start` that calls `main` then `ExitProcess`.
- goc core: `goc.exe -core-x64`.

## Code size

Measured as PE `.text` section `VirtualSize` of the original unscaled `.c`
files (not total file size; PE file size is quantized by section/raw alignment).
Values are bytes. Both binaries are linked freestanding with the same minimal
startup convention; clang's `sieve` and `matmul` also link a minimal `memset`
because clang expands zeroing loops to `memset` calls at `-Os`.

| case | clang `-Os` | core |
|---|---:|---:|
| arith | 64 | **51** |
| calls | **160** | 227 |
| crc32 | **240** | 294 |
| fib | **128** | 219 |
| globals | **192** | 347 |
| ifexpr | **80** | 224 |
| loops | **96** | 232 |
| matmul | 752 | **540** |
| sieve | 432 | **335** |
| sort | **400** | 437 |
| spill | **80** | 122 |
| unsigned | **96** | 234 |
| **total** | **2720** | **3262** |

Core's total `.text` is 3262 B vs clang `-Os` 2720 B (core 20% larger), and
clang `-Os` is smaller on 9 of 12 cases. Core is smaller on arith (51 vs 64 B),
matmul (540 vs 752 B), and sieve (335 vs 432 B); the gap is largest on
globals, ifexpr, loops, and unsigned.

## Speed

Each benchmark `main` is renamed to `bench_main` and wrapped in a repeat loop so
each run lasts long enough to avoid process-startup noise. To keep clang from
eliminating or hoisting the whole benchmark loop, the wrapper calls through
`int (*volatile f)(void) = bench_main;`; both clang `-Os` and core use the same
volatile-call wrapper. Timings are the median of three warm runs in
milliseconds (smaller is faster). Clang can still optimize/constant-fold the
body of `bench_main` itself (for example `fib(24)` and `spill`), which is part
of the measured gap.

| case | repeat count | clang `-Os` | core | core / clang |
|---|---:|---:|---:|---:|
| arith | 48,000,000 | **56** | 71 | 1.27x |
| calls | 40,000,000 | **155** | 184 | 1.19x |
| crc32 | 600,000 | **209** | 290 | 1.39x |
| fib | 1,300 | **141** | 341 | 2.42x |
| globals | 10,000,000 | **47** | 194 | 4.13x |
| ifexpr | 60,000,000 | **68** | 220 | 3.24x |
| loops | 14,000,000 | **118** | 369 | 3.13x |
| matmul | 300,000 | **48** | 248 | 5.17x |
| sieve | 660,000 | **191** | 364 | 1.91x |
| sort | 550,000 | **123** | 315 | 2.56x |
| spill | 2,500,000 | **7** | 29 | 4.14x |
| unsigned | 72,000,000 | **80** | 262 | 3.28x |

Both configurations produced identical scaled exit codes for every case. For
the scaled wrapper, `main` accumulates `int` return values; on
`ifexpr`/`loops`/`unsigned` this intentionally wraps on overflow in the same
way across both compilers.
