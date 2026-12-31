# Input-driven scalar benchmarks

The 12 `bench/toscc/` cases are closed, input-free programs. Both clang `-Os`
and goc's `pureloop` can constant-fold large parts of them, which distorts
backend comparisons. This directory adds three small input-driven programs with
runtime values read through `volatile` inputs so neither compiler can fold the
whole benchmark:

- `array_sum.c`: runtime-sized global array initialization + weighted sum
- `sort_input.c`: runtime-seeded array initialization + insertion sort + sum
- `calls_input.c`: recursive `fib` with runtime `n`

## Method

- Code size: original unscaled `.c` PE `.text` `VirtualSize` in bytes.
  goc uses `goc -core-x64`; clang uses 23.1.4 `--target=x86_64-w64-windows-gnu
  -Os -nostdlib -Wl,-e,_start` with a tiny `_start` calling `main` and
  `ExitProcess`.
- Speed: compile with `-DSCALED`; each file includes a wrapper looping
  `bench_main` the default `REPEAT` count (800000 / 300000 / 40000). Results
  are median warm-run wall time in ms (4 runs, smaller is faster).
- Both compilers produced identical scaled exit codes for all three cases.

## Baseline (clang 23.1.4 `-Os` vs current core x64)

| case | .text clang | .text core | speed clang | speed core | core/clang speed |
|---|---:|---:|---:|---:|---:|
| array_sum | 160 | 480 | 186 ms | 88 ms | 0.47x |
| sort_input | 608 | 343 | 162 ms | 186 ms | 1.15x |
| calls_input | 128 | 147 | 240 ms | 370 ms | 1.54x |

`array_sum` now vectorizes both runtime-bound loops with SSE2 (4-wide i32
stores and a reduction), making core faster than clang `-Os` at the cost of
`.text` size (480 B vs 207 B scalar, plus 80 B of 16-byte constants in
`.rdata`). `sort_input`'s final 64-iteration sum loop is a small constant-bound
loop and stays scalar; clang still optimizes/vectorizes initialization and sum.
These cases are a better target for backend work such as i32 canonicalization,
call/return overhead, and selective SSE2 vectorization than further
closed-program constant folding.
