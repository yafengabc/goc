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

For native speed measurements the small `main` functions are too short to time
directly, so the benchmark harness wraps each `main` as `bench_main` and calls
it a fixed number of times inside a loop.
