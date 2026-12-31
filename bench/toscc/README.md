# toscc scalar benchmark corpus

The 12 `.c` files in this directory are copied from
`TinyOS/toscc/tests/cases/` for cross-compiler size/speed comparison between
clang 23.1.4 `-O2` and goc's new core x64 backend. Expected program results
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

Both clang `-O2` and goc `-core-x64` produce these results on Windows x64.

Compilers used:
- clang 23.1.4: `clang --target=x86_64-w64-windows-gnu -O2 -nostdlib -Wl,-e,_start`
  with a tiny freestanding `_start` that calls `main` then `ExitProcess`.
- goc core: `goc.exe -core-x64`.

## Code size

Measured as PE `.text` section `VirtualSize` of the original unscaled `.c`
files (not total file size; PE file size is quantized by section/raw alignment).
Values are bytes. Both binaries are linked freestanding with the same minimal
startup convention; clang's `sieve` also links a minimal `memset` because clang
expands its zeroing loop to a `memset` call.

| case | clang `-O2` | core |
|---|---:|---:|
| arith | 96 | **51** |
| calls | **224** | 416 |
| crc32 | 384 | **308** |
| fib | **160** | 228 |
| globals | **176** | 395 |
| ifexpr | **112** | 303 |
| loops | **96** | 235 |
| matmul | 2384 | **543** |
| sieve | 624 | **338** |
| sort | 800 | **440** |
| spill | **112** | 1284 |
| unsigned | **144** | 245 |
| **total** | **5312** | **4786** |

Core's total `.text` is 4786 B vs clang's 5312 B (9.9% smaller overall), but
clang is smaller on 7 of 12 cases. Core's advantage is concentrated in matmul
(clang unrolls/vectorizes: 2384 B vs 543 B); clang is still much smaller on
ifexpr/loops/spill/globals.

## Speed

Each benchmark `main` is renamed to `bench_main` and wrapped in a repeat loop so
each run lasts long enough to avoid process-startup noise. To keep clang from
eliminating or hoisting the whole benchmark loop, the wrapper calls through
`int (*volatile f)(void) = bench_main;`; both clang `-O2` and core use the same
volatile-call wrapper. Timings are the median of three warm runs in
milliseconds (smaller is faster). Clang can still optimize/constant-fold the
body of `bench_main` itself (for example `fib(24)` and `spill`), which is part
of the measured gap.

| case | repeat count | clang `-O2` | core | core / clang |
|---|---:|---:|---:|---:|
| arith | 48,000,000 | **55** | 71 | 1.29x |
| calls | 40,000,000 | **156** | 192 | 1.23x |
| crc32 | 600,000 | **60** | 266 | 4.43x |
| fib | 1,300 | **109** | 348 | 3.19x |
| globals | 10,000,000 | **17** | 195 | 11.5x |
| ifexpr | 60,000,000 | **68** | 153 | 2.25x |
| loops | 14,000,000 | **19** | 370 | 19.5x |
| matmul | 300,000 | **25** | 249 | 9.96x |
| sieve | 660,000 | **143** | 356 | 2.49x |
| sort | 550,000 | **79** | 312 | 3.95x |
| spill | 2,500,000 | **7** | 210 | 30.0x |
| unsigned | 72,000,000 | **80** | 266 | 3.33x |

Both configurations produced identical scaled exit codes for every case. For
the scaled wrapper, `main` accumulates `int` return values; on
`ifexpr`/`loops`/`unsigned` this intentionally wraps on overflow in the same
way across both compilers.
