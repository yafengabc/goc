# toscc scalar benchmark corpus

The 12 `.c` files in this directory are copied from
`TinyOS/toscc/tests/cases/` for cross-compiler size/speed comparison with goc's
legacy backend and the new core x64 backend. Expected program results (full
`int` return value):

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

All three goc configurations (legacy default, legacy `-O2`, and `-core-x64`)
produce these results on Windows x64.

## Code size

Measured as PE `.text` section `VirtualSize` (not total file size; PE file size
is quantized by section/raw alignment). Values are bytes:

| case | old default | old `-O2` | core |
|---|---:|---:|---:|
| arith | 638 | 477 | 51 |
| calls | 745 | 701 | 416 |
| crc32 | 604 | 404 | 308 |
| fib | 294 | 184 | 228 |
| globals | 1019 | 765 | 395 |
| ifexpr | 1006 | 934 | 481 |
| loops | 595 | 291 | 235 |
| matmul | 997 | 673 | 546 |
| sieve | 731 | 443 | 338 |
| sort | 944 | 558 | 440 |
| spill | 1882 | 1369 | 1284 |
| unsigned | 606 | 434 | 260 |
| **total** | **10061** | **7233** | **4982** |

Core is smaller than the old default backend on every case. Its total is 4982 B,
31.1% below old `-O2`; only `fib` (228 vs 184) is larger than old `-O2`.

## Speed

Each benchmark `main` is renamed to `bench_main` and called in a repeat loop so
each configuration runs for several hundred milliseconds to ~1 second, avoiding
Windows process-startup noise. Timings below are the median of three warm runs
in milliseconds (smaller is faster). Repeat counts were selected per case from
rough work estimates so every configuration stays in the 300-650 ms range.

| case | repeat count | old default | old `-O2` | core |
|---|---:|---:|---:|---:|
| arith | 48,000,000 | 337 | 312 | **24** |
| calls | 40,000,000 | 519 | 313 | **190** |
| crc32 | 600,000 | 454 | 312 | **269** |
| fib | 1,300 | 377 | 345 | 349 |
| globals | 10,000,000 | 392 | 324 | **191** |
| ifexpr | 60,000,000 | 434 | 300 | **235** |
| loops | 14,000,000 | 645 | 322 | 369 |
| matmul | 300,000 | 439 | 364 | **249** |
| sieve | 660,000 | 609 | 317 | 362 |
| sort | 550,000 | 513 | 304 | 312 |
| spill | 2,500,000 | 508 | 317 | **209** |
| unsigned | 72,000,000 | 431 | 301 | **268** |

All three configurations also produced identical scaled exit codes for every
case. For the scaled wrapper, `main` accumulates `int` return values; on
`ifexpr`/`loops`/`unsigned` this intentionally wraps on overflow in the same
way across all three compilers.
