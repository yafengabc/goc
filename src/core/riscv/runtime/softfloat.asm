.text
  .type __goc_static_fn_softfloat_b15c6e00_soft_exp, @function
__goc_static_fn_softfloat_b15c6e00_soft_exp:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t0, a0, 0
  addi t1, a1, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_exp_b0:
  li t0, 2146435072
  and t0, t1, t0
  srli t0, t0, 20
  addi a0, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __goc_static_fn_softfloat_b15c6e00_soft_exp, .-__goc_static_fn_softfloat_b15c6e00_soft_exp
  .type __goc_static_fn_softfloat_b15c6e00_nonzero64, @function
__goc_static_fn_softfloat_b15c6e00_nonzero64:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t2, a0, 0
  addi t1, a1, 0
.L__goc_static_fn_softfloat_b15c6e00_nonzero64_b0:
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_nonzero64_b2
.L__goc_static_fn_softfloat_b15c6e00_nonzero64_b1:
  li t0, 1
  addi a0, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
.L__goc_static_fn_softfloat_b15c6e00_nonzero64_b2:
  li t0, 0
  sub t5, t2, t0
  sltu t0, zero, t5
  slli t0, t0, 31
  srli t0, t0, 31
  addi a0, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __goc_static_fn_softfloat_b15c6e00_nonzero64, .-__goc_static_fn_softfloat_b15c6e00_nonzero64
  .type __goc_static_fn_softfloat_b15c6e00_soft_cmp64, @function
__goc_static_fn_softfloat_b15c6e00_soft_cmp64:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t3, a1, 0
  addi t2, a2, 0
  addi t1, a3, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp64_b0:
  sub t5, t3, t1
  sltu t0, zero, t5
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_cmp64_b2
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp64_b1:
  sltu t0, t3, t1
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_cmp64_sel_else1
  li t0, -1
  j .L__goc_static_fn_softfloat_b15c6e00_soft_cmp64_sel_end2
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp64_sel_else1:
  li t0, 1
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp64_sel_end2:
  addi a0, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp64_b2:
  sub t5, a0, t2
  sltiu t0, t5, 1
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_cmp64_b4
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp64_b3:
  li t0, 0
  addi a0, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp64_b4:
  sltu t0, a0, t2
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_cmp64_sel_else3
  li t0, -1
  j .L__goc_static_fn_softfloat_b15c6e00_soft_cmp64_sel_end4
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp64_sel_else3:
  li t0, 1
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp64_sel_end4:
  addi a0, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __goc_static_fn_softfloat_b15c6e00_soft_cmp64, .-__goc_static_fn_softfloat_b15c6e00_soft_cmp64
  .type __goc_static_fn_softfloat_b15c6e00_soft_is_nan, @function
__goc_static_fn_softfloat_b15c6e00_soft_is_nan:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t2, a1, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_is_nan_b0:
  li t1, 2146435072
  and t3, t2, t1
  li t0, 1048575
  and t0, t2, t0
  or t2, t0, a0
  xor t1, t3, t1
  li t0, 1048576
  sltu t0, t1, t0
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_is_nan_b3
.L__goc_static_fn_softfloat_b15c6e00_soft_is_nan_b1:
  li t0, 0
  sub t5, t2, t0
  sltu t0, zero, t5
.L__goc_static_fn_softfloat_b15c6e00_soft_is_nan_b2:
  slli t0, t0, 31
  srli t0, t0, 31
  addi a0, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_is_nan_b3:
  li t0, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_is_nan_b2
  .size __goc_static_fn_softfloat_b15c6e00_soft_is_nan, .-__goc_static_fn_softfloat_b15c6e00_soft_is_nan
  .type __goc_static_fn_softfloat_b15c6e00_soft_is_inf, @function
__goc_static_fn_softfloat_b15c6e00_soft_is_inf:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t3, a0, 0
  addi t2, a1, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_is_inf_b0:
  li t0, 2146435072
  and t0, t2, t0
  srli t1, t0, 20
  li t0, 2047
  sub t5, t1, t0
  sltiu t0, t5, 1
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_is_inf_b3
.L__goc_static_fn_softfloat_b15c6e00_soft_is_inf_b1:
  li t1, -1
  li t0, 1048575
  and t1, t3, t1
  and t0, t2, t0
  addi a0, t1, 0
  addi a1, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_nonzero64
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltiu t0, t5, 1
.L__goc_static_fn_softfloat_b15c6e00_soft_is_inf_b2:
  slli t0, t0, 31
  srli t0, t0, 31
  addi a0, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_is_inf_b3:
  li t0, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_is_inf_b2
  .size __goc_static_fn_softfloat_b15c6e00_soft_is_inf, .-__goc_static_fn_softfloat_b15c6e00_soft_is_inf
  .type __goc_static_fn_softfloat_b15c6e00_soft_is_zero, @function
__goc_static_fn_softfloat_b15c6e00_soft_is_zero:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t3, a0, 0
  addi t2, a1, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_is_zero_b0:
  li t1, -1
  li t0, 2147483647
  and t1, t3, t1
  and t0, t2, t0
  addi a0, t1, 0
  addi a1, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_nonzero64
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltiu t0, t5, 1
  slli t0, t0, 31
  srli t0, t0, 31
  addi a0, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __goc_static_fn_softfloat_b15c6e00_soft_is_zero, .-__goc_static_fn_softfloat_b15c6e00_soft_is_zero
  .type __goc_static_fn_softfloat_b15c6e00_soft_shr, @function
__goc_static_fn_softfloat_b15c6e00_soft_shr:
  addi sp, sp, -16
  sw ra, 0(sp)
  sw s0, 4(sp)
  sw s1, 8(sp)
  sw s2, 12(sp)
  addi a6, a0, 0
  addi a4, a1, 0
  addi t1, a2, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_shr_b0:
  li t0, 0
  slt t0, t0, t1
  xori t0, t0, 1
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_shr_b2
.L__goc_static_fn_softfloat_b15c6e00_soft_shr_b1:
  addi a0, a6, 0
  addi a1, a4, 0
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_shr_b2:
  li t0, 64
  slt t0, t1, t0
  xori t0, t0, 1
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_shr_b4
.L__goc_static_fn_softfloat_b15c6e00_soft_shr_b3:
  addi a0, a6, 0
  addi a1, a4, 0
  call __goc_static_fn_softfloat_b15c6e00_nonzero64
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_shr_sel_else1
  li t1, 1
  j .L__goc_static_fn_softfloat_b15c6e00_soft_shr_sel_end2
.L__goc_static_fn_softfloat_b15c6e00_soft_shr_sel_else1:
  li t1, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_shr_sel_end2:
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_shr_sel_else3
  li t0, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_shr_sel_end4
.L__goc_static_fn_softfloat_b15c6e00_soft_shr_sel_else3:
  li t0, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_shr_sel_end4:
  addi a0, t1, 0
  addi a1, t0, 0
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_shr_b4:
  li a0, 1
  li s2, 0
  andi a3, t1, 31
  li t0, 32
  sub t0, t0, a3
  andi a5, t0, 31
  sltu t0, zero, a3
  sub t3, s2, t0
  srli t0, t1, 5
  andi t0, t0, 1
  sub a2, s2, t0
  xori a1, a2, -1
  sll t2, a0, a3
  sll t1, s2, a3
  srl t0, a0, a5
  and t0, t0, t3
  or t0, t1, t0
  and t3, t2, a1
  and t1, t0, a1
  and t0, t2, a2
  or t0, t1, t0
  sub t2, t3, a0
  sltu t1, t3, a0
  sub t0, t0, s2
  sub t0, t0, t1
  and a0, a6, t2
  and t3, a4, t0
  sltu t0, zero, a3
  sub t2, s2, t0
  srl t1, a6, a3
  sll t0, a4, a5
  and t0, t0, t2
  or t0, t1, t0
  srl t2, a4, a3
  and t1, t0, a1
  and t0, t2, a2
  or s1, t1, t0
  and s0, t2, a1
  addi a1, t3, 0
  call __goc_static_fn_softfloat_b15c6e00_nonzero64
  addi t0, a0, 0
  sub t5, t0, s2
  sltu t0, zero, t5
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_shr_b7
.L__goc_static_fn_softfloat_b15c6e00_soft_shr_b5:
  li t1, 1
  li t0, 0
  or t1, s1, t1
  or t0, s0, t0
.L__goc_static_fn_softfloat_b15c6e00_soft_shr_b6:
  addi a0, t1, 0
  addi a1, t0, 0
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_shr_b7:
  addi t1, s1, 0
  addi t0, s0, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_shr_b6
  .size __goc_static_fn_softfloat_b15c6e00_soft_shr, .-__goc_static_fn_softfloat_b15c6e00_soft_shr
  .type __goc_static_fn_softfloat_b15c6e00_soft_shl, @function
__goc_static_fn_softfloat_b15c6e00_soft_shl:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi a5, a0, 0
  addi a4, a1, 0
  addi t3, a2, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_shl_b0:
  li t0, 0
  slt t0, t0, t3
  xori t0, t0, 1
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_shl_b2
.L__goc_static_fn_softfloat_b15c6e00_soft_shl_b1:
  addi a0, a5, 0
  addi a1, a4, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_shl_b2:
  li t0, 64
  slt t0, t3, t0
  xori t0, t0, 1
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_shl_b4
.L__goc_static_fn_softfloat_b15c6e00_soft_shl_b3:
  li t0, 0
  addi a0, t0, 0
  addi a1, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_shl_b4:
  andi a3, t3, 31
  li t1, 0
  li t0, 32
  sub t0, t0, a3
  andi a2, t0, 31
  sltu t0, zero, a3
  sub t2, t1, t0
  srli t0, t3, 5
  andi t0, t0, 1
  sub a1, t1, t0
  xori a0, a1, -1
  sll t3, a5, a3
  sll t1, a4, a3
  srl t0, a5, a2
  and t0, t0, t2
  or t0, t1, t0
  and t2, t3, a0
  and t1, t0, a0
  and t0, t3, a1
  or t0, t1, t0
  addi a0, t2, 0
  addi a1, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __goc_static_fn_softfloat_b15c6e00_soft_shl, .-__goc_static_fn_softfloat_b15c6e00_soft_shl
  .type __goc_static_fn_softfloat_b15c6e00_soft_unpack, @function
__goc_static_fn_softfloat_b15c6e00_soft_unpack:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t3, a0, 0
  addi t2, a1, 0
  addi a1, a2, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_unpack_b0:
  li a2, 0
  li t0, 2146435072
  and t0, t2, t0
  srli a0, t0, 20
  li t1, -1
  li t0, 1048575
  and t3, t3, t1
  and t2, t2, t0
  sub t5, a0, a2
  sltiu t0, t5, 1
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_unpack_b6
.L__goc_static_fn_softfloat_b15c6e00_soft_unpack_b1:
  li t0, 0
  sw t0, 0(a1)
  sub t5, t3, t0
  sltiu t1, t5, 1
  sub t5, t2, t0
  sltiu t0, t5, 1
  and t0, t1, t0
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_unpack_b7
.L__goc_static_fn_softfloat_b15c6e00_soft_unpack_b2:
  li t0, 0
  addi a0, t0, 0
  addi a1, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_unpack_b3:
  li t2, 0
  li t0, 8388608
  and t1, a0, t2
  and t0, t3, t0
  sub t5, t1, t2
  sltiu t1, t5, 1
  sub t5, t0, t2
  sltiu t0, t5, 1
  and t0, t1, t0
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_unpack_b5
.L__goc_static_fn_softfloat_b15c6e00_soft_unpack_b4:
  slli t2, a0, 1
  slli t1, t3, 1
  srli t0, a0, 31
  or t0, t1, t0
  addi t1, a2, 1
  addi a2, t1, 0
  addi a0, t2, 0
  addi t3, t0, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_unpack_b3
.L__goc_static_fn_softfloat_b15c6e00_soft_unpack_b5:
  li t0, 1
  sub t0, t0, a2
  sw t0, 0(a1)
  addi a1, t3, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_unpack_b6:
  sw a0, 0(a1)
  li t1, 0
  li t0, 1048576
  or t3, t3, t1
  or t0, t2, t0
  slli t2, t3, 3
  slli t1, t0, 3
  srli t0, t3, 29
  or t0, t1, t0
  addi a0, t2, 0
  addi a1, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_unpack_b7:
  li a2, 0
  addi a0, t3, 0
  addi t3, t2, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_unpack_b3
  .size __goc_static_fn_softfloat_b15c6e00_soft_unpack, .-__goc_static_fn_softfloat_b15c6e00_soft_unpack
  .type __goc_static_fn_softfloat_b15c6e00_soft_finish, @function
__goc_static_fn_softfloat_b15c6e00_soft_finish:
  addi sp, sp, -64
  sw ra, 8(sp)
  sw s0, 12(sp)
  sw s1, 16(sp)
  sw s2, 20(sp)
  sw s3, 24(sp)
  sw s4, 28(sp)
  sw s5, 32(sp)
  sw s6, 36(sp)
  sw s7, 40(sp)
  sw s8, 44(sp)
  sw s9, 48(sp)
  sw s10, 52(sp)
  addi t2, a2, 0
  addi t1, a3, 0
  addi a3, a0, 0
  addi a2, a1, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b0:
  addi a0, sp, 0
  li t0, 0
  sub t5, t1, t0
  sltu t1, zero, t5
  beq t1, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_finish_sel_else1
  li t3, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_finish_sel_end2
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_sel_else1:
  li t3, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_sel_end2:
  beq t1, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_finish_sel_else3
  li a1, -2147483648
  j .L__goc_static_fn_softfloat_b15c6e00_soft_finish_sel_end4
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_sel_else3:
  li a1, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_sel_end4:
  sub t5, a3, t0
  sltiu t1, t5, 1
  sub t5, a2, t0
  sltiu t0, t5, 1
  and t0, t1, t0
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b28
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b1:
  sw t3, 0(a0)
  sw a1, 4(a0)
  lw t1, 0(a0)
  lw t0, 4(a0)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s10, 52(sp)
  lw s9, 48(sp)
  lw s8, 44(sp)
  lw s7, 40(sp)
  lw s6, 36(sp)
  lw s5, 32(sp)
  lw s4, 28(sp)
  lw s3, 24(sp)
  lw s2, 20(sp)
  lw s1, 16(sp)
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 64
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b2:
  li t2, 0
  li t0, -16777216
  and t1, a2, t2
  and t0, a7, t0
  sub t5, t1, t2
  sltu t1, zero, t5
  sub t5, t0, t2
  sltu t0, zero, t5
  or t0, t1, t0
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b30
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b3:
  li t0, 1
  li a5, 0
  and a4, a2, t0
  and a3, a7, a5
  srli t1, a2, 1
  slli t0, a7, 31
  or a2, t1, t0
  srli t2, a7, 1
  addi a6, a6, 1
  sub t5, a4, a5
  sltu t1, zero, t5
  sub t5, a3, a5
  sltu t0, zero, t5
  or t0, t1, t0
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b29
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b4:
  li t1, 1
  li t0, 0
  or t1, a2, t1
  or t0, t2, t0
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b5:
  addi a2, t1, 0
  addi a7, t0, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b2
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b6:
  li t2, 0
  li t0, 8388608
  and t1, a6, t2
  and t0, a5, t0
  sub t5, t1, t2
  sltiu t1, t5, 1
  sub t5, t0, t2
  sltiu t0, t5, 1
  and t0, t1, t0
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b8
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b7:
  slli t2, a6, 1
  slli t1, a5, 1
  srli t0, a6, 31
  or t0, t1, t0
  addi t1, a2, -1
  addi a6, t2, 0
  addi a5, t0, 0
  addi a2, t1, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b6
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b8:
  li t0, 4
  li s0, 0
  and a7, a6, t0
  and a4, a5, s0
  li t0, 2
  and a3, a6, t0
  li t0, 1
  and t2, a6, t0
  srli t1, a6, 3
  slli t0, a5, 29
  or a6, t1, t0
  srli a5, a5, 3
  sub t5, a7, s0
  sltu t1, zero, t5
  sub t5, a4, s0
  sltu t0, zero, t5
  or t0, t1, t0
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b32
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b9:
  li t0, 0
  sub t5, a3, t0
  sltu t1, zero, t5
  sub t5, a4, t0
  sltu t0, zero, t5
  or t0, t1, t0
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b26
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b10:
  li t0, 1
  li a4, 0
  add a3, a6, t0
  sltu t1, a3, a6
  add t0, a5, a4
  add t2, t0, t1
  li t0, 2097152
  sub t5, a3, a4
  sltiu t1, t5, 1
  sub t5, t2, t0
  sltiu t0, t5, 1
  and t0, t1, t0
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b31
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b11:
  srli t1, a3, 1
  slli t0, t2, 31
  or t1, t1, t0
  srli t0, t2, 1
  addi t2, a2, 1
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b12:
  addi s2, t1, 0
  addi a2, t0, 0
  addi t1, t2, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b13:
  li t0, 2047
  slt t0, t1, t0
  xori t0, t0, 1
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b15
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b14:
  li t1, 0
  li t0, 2146435072
  or t1, t3, t1
  or t0, a1, t0
  sw t1, 0(a0)
  sw t0, 4(a0)
  lw t1, 0(a0)
  lw t0, 4(a0)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s10, 52(sp)
  lw s9, 48(sp)
  lw s8, 44(sp)
  lw s7, 40(sp)
  lw s6, 36(sp)
  lw s5, 32(sp)
  lw s4, 28(sp)
  lw s3, 24(sp)
  lw s2, 20(sp)
  lw s1, 16(sp)
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 64
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b15:
  li t0, 0
  slt t0, t1, t0
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b25
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b16:
  li t0, 1
  sub s0, t0, t1
  li t0, 64
  slt t0, s0, t0
  xori t0, t0, 1
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b18
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b17:
  sw t3, 0(a0)
  sw a1, 4(a0)
  lw t1, 0(a0)
  lw t0, 4(a0)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s10, 52(sp)
  lw s9, 48(sp)
  lw s8, 44(sp)
  lw s7, 40(sp)
  lw s6, 36(sp)
  lw s5, 32(sp)
  lw s4, 28(sp)
  lw s3, 24(sp)
  lw s2, 20(sp)
  lw s1, 16(sp)
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 64
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b18:
  li s6, 1
  li a7, 0
  andi s3, s0, 31
  li a6, 32
  sub t0, a6, s3
  andi s4, t0, 31
  sltu t0, zero, s3
  sub a4, a7, t0
  srli t0, s0, 5
  andi t0, t0, 1
  sub a3, a7, t0
  xori s1, a3, -1
  sll t2, s6, s3
  sll t1, a7, s3
  srl t0, s6, s4
  and t0, t0, a4
  or t0, t1, t0
  and a4, t2, s1
  and t1, t0, s1
  and t0, t2, a3
  or t0, t1, t0
  sub t2, a4, s6
  sltu t1, a4, s6
  sub t0, t0, a7
  sub t0, t0, t1
  and a5, s2, t2
  and s5, a2, t0
  addi t1, s0, -1
  andi s10, t1, 31
  sub t0, a6, s10
  andi s9, t0, 31
  sltu t0, zero, s10
  sub t2, a7, t0
  srli t0, t1, 5
  andi t0, t0, 1
  sub s7, a7, t0
  xori s8, s7, -1
  srl t1, a5, s10
  sll t0, s5, s9
  and t0, t0, t2
  or t0, t1, t0
  srl t2, s5, s10
  and t1, t0, s8
  and t0, t2, s7
  or t1, t1, t0
  and t0, t2, s8
  and s0, t1, s6
  and a6, t0, a7
  sltu t0, zero, s10
  sub a4, a7, t0
  sll t2, s6, s10
  sll t1, a7, s10
  srl t0, s6, s9
  and t0, t0, a4
  or t0, t1, t0
  and a4, t2, s8
  and t1, t0, s8
  and t0, t2, s7
  or t0, t1, t0
  sub t2, a4, s6
  sltu t1, a4, s6
  sub t0, t0, a7
  sub t0, t0, t1
  and a5, a5, t2
  and a4, s5, t0
  sltu t0, zero, s3
  sub t2, a7, t0
  srl t1, s2, s3
  sll t0, a2, s4
  and t0, t0, t2
  or t0, t1, t0
  srl t2, a2, s3
  and t1, t0, s1
  and t0, t2, a3
  or a3, t1, t0
  and a2, t2, s1
  sub t5, s0, a7
  sltu t1, zero, t5
  sub t5, a6, a7
  sltu t0, zero, t5
  or t0, t1, t0
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b34
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b19:
  li t0, 0
  sub t5, a5, t0
  sltu t1, zero, t5
  sub t5, a4, t0
  sltu t0, zero, t5
  or t0, t1, t0
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b24
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b20:
  li t1, 1
  li t0, 0
  add t2, a3, t1
  sltu t1, t2, a3
  add t0, a2, t0
  add t0, t0, t1
  addi a4, t2, 0
  addi a3, t0, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b21:
  li a2, -1
  li t0, 2097151
  sltu t2, t0, a3
  sub t5, t0, a3
  sltiu t1, t5, 1
  sltu t0, a2, a4
  and t0, t1, t0
  or t0, t2, t0
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b23
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b22:
  li t1, 0
  li t0, 1048576
  or t1, t3, t1
  or t0, a1, t0
  sw t1, 0(a0)
  sw t0, 4(a0)
  lw t1, 0(a0)
  lw t0, 4(a0)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s10, 52(sp)
  lw s9, 48(sp)
  lw s8, 44(sp)
  lw s7, 40(sp)
  lw s6, 36(sp)
  lw s5, 32(sp)
  lw s4, 28(sp)
  lw s3, 24(sp)
  lw s2, 20(sp)
  lw s1, 16(sp)
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 64
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b23:
  li t1, -1
  li t0, 1048575
  and t1, a4, t1
  and t0, a3, t0
  or t1, t3, t1
  or t0, a1, t0
  sw t1, 0(a0)
  sw t0, 4(a0)
  lw t1, 0(a0)
  lw t0, 4(a0)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s10, 52(sp)
  lw s9, 48(sp)
  lw s8, 44(sp)
  lw s7, 40(sp)
  lw s6, 36(sp)
  lw s5, 32(sp)
  lw s4, 28(sp)
  lw s3, 24(sp)
  lw s2, 20(sp)
  lw s1, 16(sp)
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 64
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b24:
  li t0, 1
  li t2, 0
  and t1, a3, t0
  and t0, a2, t2
  sub t5, t1, t2
  sltu t1, zero, t5
  sub t5, t0, t2
  sltu t0, zero, t5
  or t0, t1, t0
  bne t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b20
  j .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b35
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b25:
  andi t0, t1, 2047
  li t1, 0
  slli t0, t0, 20
  or t3, t3, t1
  or t2, a1, t0
  li t1, -1
  li t0, 1048575
  and t1, s2, t1
  and t0, a2, t0
  or t1, t3, t1
  or t0, t2, t0
  sw t1, 0(a0)
  sw t0, 4(a0)
  lw t1, 0(a0)
  lw t0, 4(a0)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s10, 52(sp)
  lw s9, 48(sp)
  lw s8, 44(sp)
  lw s7, 40(sp)
  lw s6, 36(sp)
  lw s5, 32(sp)
  lw s4, 28(sp)
  lw s3, 24(sp)
  lw s2, 20(sp)
  lw s1, 16(sp)
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 64
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b26:
  li t0, 0
  sub t5, t2, t0
  sltu t1, zero, t5
  sub t5, a4, t0
  sltu t0, zero, t5
  or t0, t1, t0
  bne t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b10
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b27:
  li t0, 1
  li t2, 0
  and t1, a6, t0
  and t0, a5, t2
  sub t5, t1, t2
  sltu t1, zero, t5
  sub t5, t0, t2
  sltu t0, zero, t5
  or t0, t1, t0
  bne t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b10
  j .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b33
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b28:
  addi a7, a2, 0
  addi a6, t2, 0
  addi a2, a3, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b2
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b29:
  addi t1, a2, 0
  addi t0, t2, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b5
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b30:
  addi a5, a7, 0
  addi t5, a6, 0
  addi a6, a2, 0
  addi a2, t5, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b6
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b31:
  addi t1, a3, 0
  addi t0, t2, 0
  addi t2, a2, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b12
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b32:
  addi t1, a2, 0
  addi s2, a6, 0
  addi a2, a5, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b13
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b33:
  addi t1, a2, 0
  addi s2, a6, 0
  addi a2, a5, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b13
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b34:
  addi a4, a3, 0
  addi a3, a2, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b21
.L__goc_static_fn_softfloat_b15c6e00_soft_finish_b35:
  addi a4, a3, 0
  addi a3, a2, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_finish_b21
  .size __goc_static_fn_softfloat_b15c6e00_soft_finish, .-__goc_static_fn_softfloat_b15c6e00_soft_finish
  .type __goc_static_fn_softfloat_b15c6e00_soft_add_sub, @function
__goc_static_fn_softfloat_b15c6e00_soft_add_sub:
  addi sp, sp, -80
  sw ra, 32(sp)
  sw s0, 36(sp)
  sw s1, 40(sp)
  sw s2, 44(sp)
  sw s3, 48(sp)
  sw s4, 52(sp)
  sw s5, 56(sp)
  sw s6, 60(sp)
  sw s7, 64(sp)
  sw s8, 68(sp)
  sw s9, 72(sp)
  sw s10, 76(sp)
  addi t3, a2, 0
  addi t2, a3, 0
  addi s9, a4, 0
  addi t5, a1, 0
  addi a1, a0, 0
  addi a0, t5, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b0:
  addi t1, sp, 0
  addi t0, sp, 8
  addi s7, sp, 16
  addi s8, sp, 24
  addi s6, sp, 28
  sw a1, 0(t1)
  sw a0, 4(t1)
  sw t3, 0(t0)
  sw t2, 4(t0)
  lw s5, 0(t1)
  lw s4, 4(t1)
  lw s1, 0(t0)
  lw s0, 4(t0)
  addi a0, s5, 0
  addi a1, s4, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_nan
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b2
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b1:
  li t1, 0
  li t0, 2146959360
  sw t1, 0(s7)
  sw t0, 4(s7)
  lw t1, 0(s7)
  lw t0, 4(s7)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s10, 76(sp)
  lw s9, 72(sp)
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b2:
  addi a0, s1, 0
  addi a1, s0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_nan
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  bne t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b1
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b3:
  li t0, 0
  sub t5, s9, t0
  sltu t0, zero, t5
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b33
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b4:
  li t1, 0
  li t0, -2147483648
  xor t1, s1, t1
  xor t0, s0, t0
  addi s3, t1, 0
  addi s1, t0, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b5:
  srli s0, s4, 31
  li s10, 0
  srli s2, s1, 31
  addi a0, s5, 0
  addi a1, s4, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_inf
  addi t0, a0, 0
  sub t5, t0, s10
  sltu t0, zero, t5
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b12
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b6:
  addi a0, s5, 0
  addi a1, s4, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_inf
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b11
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b7:
  addi a0, s3, 0
  addi a1, s1, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_inf
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b11
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b8:
  sub t5, s0, s2
  sltu t0, zero, t5
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b10
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b9:
  li t1, 0
  li t0, 2146959360
  sw t1, 0(s7)
  sw t0, 4(s7)
  lw t1, 0(s7)
  lw t0, 4(s7)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s10, 76(sp)
  lw s9, 72(sp)
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b10:
  li t1, 0
  slli t2, s0, 31
  li t0, 2146435072
  or t1, t1, t1
  or t0, t2, t0
  sw t1, 0(s7)
  sw t0, 4(s7)
  lw t1, 0(s7)
  lw t0, 4(s7)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s10, 76(sp)
  lw s9, 72(sp)
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b11:
  addi a0, s5, 0
  addi a1, s4, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_inf
  addi t0, a0, 0
  li t1, 0
  sub t5, t0, t1
  sltu t0, zero, t5
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_else1
  addi t0, s0, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_end2
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_else1:
  addi t0, s2, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_end2:
  slli t2, t0, 31
  li t0, 2146435072
  or t1, t1, t1
  or t0, t2, t0
  sw t1, 0(s7)
  sw t0, 4(s7)
  lw t1, 0(s7)
  lw t0, 4(s7)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s10, 76(sp)
  lw s9, 72(sp)
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b12:
  addi a0, s3, 0
  addi a1, s1, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_inf
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  bne t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b6
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b13:
  addi a0, s5, 0
  addi a1, s4, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_zero
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b18
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b14:
  addi a0, s3, 0
  addi a1, s1, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_zero
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b18
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b15:
  li t0, 0
  sub t5, s9, t0
  sltu t0, zero, t5
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b34
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b16:
  sub t5, s0, s2
  sltiu t0, t5, 1
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b17:
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_else3
  li t1, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_end4
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_else3:
  li t1, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_end4:
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_else5
  li t0, -2147483648
  j .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_end6
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_else5:
  li t0, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_end6:
  sw t1, 0(s7)
  sw t0, 4(s7)
  lw t1, 0(s7)
  lw t0, 4(s7)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s10, 76(sp)
  lw s9, 72(sp)
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b18:
  addi a0, s5, 0
  addi a1, s4, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_zero
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b20
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b19:
  sw s3, 0(s7)
  sw s1, 4(s7)
  lw t1, 0(s7)
  lw t0, 4(s7)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s10, 76(sp)
  lw s9, 72(sp)
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b20:
  addi a0, s3, 0
  addi a1, s1, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_zero
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b22
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b21:
  sw s5, 0(s7)
  sw s4, 4(s7)
  lw t1, 0(s7)
  lw t0, 4(s7)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s10, 76(sp)
  lw s9, 72(sp)
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b22:
  addi a0, s5, 0
  addi a1, s4, 0
  addi a2, s8, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_unpack
  addi s5, a0, 0
  addi s4, a1, 0
  addi a0, s3, 0
  addi a1, s1, 0
  addi a2, s6, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_unpack
  addi s3, a0, 0
  addi s1, a1, 0
  lw s8, 0(s8)
  lw s6, 0(s6)
  slt t0, s6, s8
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b30
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b23:
  sub t0, s8, s6
  addi a0, s3, 0
  addi a1, s1, 0
  addi a2, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_shr
  addi t1, a0, 0
  addi t0, a1, 0
  addi s6, t1, 0
  addi s3, t0, 0
  addi s1, s8, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b24:
  sub t5, s0, s2
  sltu t0, zero, t5
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b29
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b25:
  addi a0, s5, 0
  addi a1, s4, 0
  addi a2, s6, 0
  addi a3, s3, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_cmp64
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltiu t0, t5, 1
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b27
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b26:
  li t0, 0
  sw t0, 0(s7)
  sw t0, 4(s7)
  lw t1, 0(s7)
  lw t0, 4(s7)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s10, 76(sp)
  lw s9, 72(sp)
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b27:
  li t0, 0
  slt a1, t0, t1
  sub a0, s5, s6
  sltu t1, s5, s6
  sub t0, s4, s3
  sub t3, t0, t1
  sub t2, s6, s5
  sltu t1, s6, s5
  sub t0, s3, s4
  sub t0, t0, t1
  beq a1, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_else7
  addi t2, a0, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_end8
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_else7:
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_end8:
  beq a1, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_else9
  addi t1, t3, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_end10
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_else9:
  addi t1, t0, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_end10:
  beq a1, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_else11
  addi t0, s0, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_end12
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_else11:
  addi t0, s2, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_sel_end12:
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b28:
  addi a0, t2, 0
  addi a1, t1, 0
  addi a2, s1, 0
  addi a3, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_finish
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  lw s10, 76(sp)
  lw s9, 72(sp)
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b29:
  add t2, s5, s6
  sltu t1, t2, s5
  add t0, s4, s3
  add t0, t0, t1
  addi t1, t0, 0
  addi t0, s0, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b28
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b30:
  slt t0, s8, s6
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b35
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b31:
  sub t0, s6, s8
  addi a0, s5, 0
  addi a1, s4, 0
  addi a2, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_shr
  addi t1, a0, 0
  addi t0, a1, 0
  addi t2, t1, 0
  addi t1, t0, 0
  addi t0, s6, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b32:
  addi s5, t2, 0
  addi s4, t1, 0
  addi s6, s3, 0
  addi s3, s1, 0
  addi s1, t0, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b24
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b33:
  addi s3, s1, 0
  addi s1, s0, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b5
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b34:
  li t0, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b17
.L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b35:
  addi t2, s5, 0
  addi t1, s4, 0
  addi t0, s8, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_add_sub_b32
  .size __goc_static_fn_softfloat_b15c6e00_soft_add_sub, .-__goc_static_fn_softfloat_b15c6e00_soft_add_sub
  .globl __adddf3
  .type __adddf3, @function
__adddf3:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t3, a1, 0
  addi t2, a2, 0
  addi t1, a3, 0
.L__adddf3_b0:
  li t0, 0
  addi a1, t3, 0
  addi a2, t2, 0
  addi a3, t1, 0
  addi a4, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_add_sub
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __adddf3, .-__adddf3
  .globl __subdf3
  .type __subdf3, @function
__subdf3:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t3, a1, 0
  addi t2, a2, 0
  addi t1, a3, 0
.L__subdf3_b0:
  li t0, 1
  addi a1, t3, 0
  addi a2, t2, 0
  addi a3, t1, 0
  addi a4, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_add_sub
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __subdf3, .-__subdf3
  .globl __muldf3
  .type __muldf3, @function
__muldf3:
  addi sp, sp, -80
  sw ra, 32(sp)
  sw s0, 36(sp)
  sw s1, 40(sp)
  sw s2, 44(sp)
  sw s3, 48(sp)
  sw s4, 52(sp)
  sw s5, 56(sp)
  sw s6, 60(sp)
  sw s7, 64(sp)
  sw s8, 68(sp)
  addi t3, a2, 0
  addi t2, a3, 0
  addi t5, a1, 0
  addi a1, a0, 0
  addi a0, t5, 0
.L__muldf3_b0:
  addi t1, sp, 0
  addi t0, sp, 8
  addi s1, sp, 16
  addi s6, sp, 24
  addi s5, sp, 28
  sw a1, 0(t1)
  sw a0, 4(t1)
  sw t3, 0(t0)
  sw t2, 4(t0)
  lw s7, 0(t1)
  lw s4, 4(t1)
  lw s3, 0(t0)
  lw s2, 4(t0)
  addi a0, s7, 0
  addi a1, s4, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_nan
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__muldf3_b2
.L__muldf3_b1:
  li t1, 0
  li t0, 2146959360
  sw t1, 0(s1)
  sw t0, 4(s1)
  lw t1, 0(s1)
  lw t0, 4(s1)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__muldf3_b2:
  addi a0, s3, 0
  addi a1, s2, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_nan
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  bne t0, zero, .L__muldf3_b1
.L__muldf3_b3:
  srli t1, s4, 31
  li s8, 0
  srli t0, s2, 31
  xor s0, t1, t0
  addi a0, s7, 0
  addi a1, s4, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_inf
  addi t0, a0, 0
  sub t5, t0, s8
  sltu t0, zero, t5
  beq t0, zero, .L__muldf3_b10
.L__muldf3_b4:
  addi a0, s7, 0
  addi a1, s4, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_inf
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__muldf3_b7
.L__muldf3_b5:
  addi a0, s3, 0
  addi a1, s2, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_zero
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__muldf3_b7
.L__muldf3_b6:
  li t1, 0
  li t0, 2146959360
  sw t1, 0(s1)
  sw t0, 4(s1)
  lw t1, 0(s1)
  lw t0, 4(s1)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__muldf3_b7:
  addi a0, s3, 0
  addi a1, s2, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_inf
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__muldf3_b9
.L__muldf3_b8:
  addi a0, s7, 0
  addi a1, s4, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_zero
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  bne t0, zero, .L__muldf3_b6
.L__muldf3_b9:
  li t1, 0
  slli t2, s0, 31
  li t0, 2146435072
  or t1, t1, t1
  or t0, t2, t0
  sw t1, 0(s1)
  sw t0, 4(s1)
  lw t1, 0(s1)
  lw t0, 4(s1)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__muldf3_b10:
  addi a0, s3, 0
  addi a1, s2, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_inf
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  bne t0, zero, .L__muldf3_b4
.L__muldf3_b11:
  addi a0, s7, 0
  addi a1, s4, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_zero
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__muldf3_b13
.L__muldf3_b12:
  li t1, 0
  slli t0, s0, 31
  sw t1, 0(s1)
  sw t0, 4(s1)
  lw t1, 0(s1)
  lw t0, 4(s1)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__muldf3_b13:
  addi a0, s3, 0
  addi a1, s2, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_zero
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  bne t0, zero, .L__muldf3_b12
.L__muldf3_b14:
  addi a0, s7, 0
  addi a1, s4, 0
  addi a2, s6, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_unpack
  addi s1, a0, 0
  addi s4, a1, 0
  addi a0, s3, 0
  addi a1, s2, 0
  addi a2, s5, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_unpack
  addi t2, a0, 0
  lw t1, 0(s6)
  lw t0, 0(s5)
  add t0, t1, t0
  addi a0, t0, -1023
  li a4, -1
  li a3, 0
  and a5, s1, a4
  and a2, s4, a3
  and a7, t2, a4
  and a6, a1, a3
  mul s3, a5, a7
  mulhu t2, a5, a7
  mul t1, a5, a6
  mul t0, a2, a7
  add t0, t1, t0
  add s2, t2, t0
  mul t3, a5, a1
  mulhu t2, a5, a1
  mul t1, a5, a3
  mul t0, a2, a1
  add t0, t1, t0
  add a5, t2, t0
  mul a2, s4, a7
  mulhu t2, s4, a7
  mul t1, s4, a6
  mul t0, a3, a7
  add t0, t1, t0
  add a6, t2, t0
  mul s1, s4, a1
  mulhu t2, s4, a1
  mul t1, s4, a3
  mul t0, a3, a1
  add t0, t1, t0
  add a7, t2, t0
  and a1, t3, a4
  and t3, a5, a3
  and t1, a2, a4
  and t0, a6, a3
  add t2, a1, t1
  sltu t1, t2, a1
  add t0, t3, t0
  add a2, t0, t1
  and a1, t2, a4
  and t3, a2, a3
  add t2, a5, a6
  sltu t1, t2, a5
  add t0, a3, a3
  add t0, t0, t1
  add a6, t2, a2
  sltu t1, a6, t2
  add t0, t0, a3
  add a5, t0, t1
  add t2, s2, a1
  sltu t1, t2, s2
  add t0, a3, t3
  add t3, t0, t1
  and t1, s3, a4
  and t0, s2, a3
  or a2, t1, a3
  or a1, t0, t2
  add t2, s1, a6
  sltu t1, t2, s1
  add t0, a7, a5
  add t0, t0, t1
  add t3, t2, t3
  sltu t1, t3, t2
  add t0, t0, a3
  add t0, t0, t1
  slli t2, t3, 9
  slli t1, t0, 9
  srli t0, t3, 23
  or t1, t1, t0
  srli t0, a1, 23
  or t3, t2, t0
  or t2, t1, a3
  li t0, 8388607
  and t1, a2, a4
  and t0, a1, t0
  sub t5, t1, a3
  sltu t1, zero, t5
  sub t5, t0, a3
  sltu t0, zero, t5
  or t0, t1, t0
  beq t0, zero, .L__muldf3_b23
.L__muldf3_b15:
  li t1, 1
  li t0, 0
  or t1, t3, t1
  or t0, t2, t0
.L__muldf3_b16:
  addi a2, t1, 0
  addi a1, t0, 0
  li t3, 0
.L__muldf3_b17:
  li t2, 0
  li t0, 8388608
  and t1, a2, t2
  and t0, a1, t0
  sub t5, t1, t2
  sltiu t1, t5, 1
  sub t5, t0, t2
  sltiu t0, t5, 1
  and t0, t1, t0
  beq t0, zero, .L__muldf3_b22
.L__muldf3_b18:
  li t0, 64
  slt t0, t3, t0
  beq t0, zero, .L__muldf3_b20
.L__muldf3_b19:
  slli t2, a2, 1
  slli t1, a1, 1
  srli t0, a2, 31
  or t0, t1, t0
  addi a0, a0, -1
  addi t1, t3, 1
  addi a2, t2, 0
  addi a1, t0, 0
  addi t3, t1, 0
  j .L__muldf3_b17
.L__muldf3_b20:
  li t1, 1
  li t0, 0
  or t1, a2, t1
  or t0, a1, t0
.L__muldf3_b21:
  addi a1, t0, 0
  addi a2, a0, 0
  addi a3, s0, 0
  addi a0, t1, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_finish
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__muldf3_b22:
  li t0, 0
  slt t0, t0, t3
  bne t0, zero, .L__muldf3_b20
  j .L__muldf3_b24
.L__muldf3_b23:
  addi t1, t3, 0
  addi t0, t2, 0
  j .L__muldf3_b16
.L__muldf3_b24:
  addi t1, a2, 0
  addi t0, a1, 0
  j .L__muldf3_b21
  .size __muldf3, .-__muldf3
  .globl __divdf3
  .type __divdf3, @function
__divdf3:
  addi sp, sp, -80
  sw ra, 32(sp)
  sw s0, 36(sp)
  sw s1, 40(sp)
  sw s2, 44(sp)
  sw s3, 48(sp)
  sw s4, 52(sp)
  sw s5, 56(sp)
  sw s6, 60(sp)
  sw s7, 64(sp)
  sw s8, 68(sp)
  addi t3, a2, 0
  addi t2, a3, 0
  addi t5, a1, 0
  addi a1, a0, 0
  addi a0, t5, 0
.L__divdf3_b0:
  addi t1, sp, 0
  addi t0, sp, 8
  addi s1, sp, 16
  addi s6, sp, 24
  addi s5, sp, 28
  sw a1, 0(t1)
  sw a0, 4(t1)
  sw t3, 0(t0)
  sw t2, 4(t0)
  lw s7, 0(t1)
  lw s4, 4(t1)
  lw s3, 0(t0)
  lw s2, 4(t0)
  addi a0, s7, 0
  addi a1, s4, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_nan
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__divdf3_b2
.L__divdf3_b1:
  li t1, 0
  li t0, 2146959360
  sw t1, 0(s1)
  sw t0, 4(s1)
  lw t1, 0(s1)
  lw t0, 4(s1)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__divdf3_b2:
  addi a0, s3, 0
  addi a1, s2, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_nan
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  bne t0, zero, .L__divdf3_b1
.L__divdf3_b3:
  srli t1, s4, 31
  li s8, 0
  srli t0, s2, 31
  xor s0, t1, t0
  addi a0, s7, 0
  addi a1, s4, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_inf
  addi t0, a0, 0
  sub t5, t0, s8
  sltu t0, zero, t5
  beq t0, zero, .L__divdf3_b7
.L__divdf3_b4:
  addi a0, s3, 0
  addi a1, s2, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_inf
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__divdf3_b6
.L__divdf3_b5:
  li t1, 0
  li t0, 2146959360
  sw t1, 0(s1)
  sw t0, 4(s1)
  lw t1, 0(s1)
  lw t0, 4(s1)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__divdf3_b6:
  li t1, 0
  slli t2, s0, 31
  li t0, 2146435072
  or t1, t1, t1
  or t0, t2, t0
  sw t1, 0(s1)
  sw t0, 4(s1)
  lw t1, 0(s1)
  lw t0, 4(s1)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__divdf3_b7:
  addi a0, s3, 0
  addi a1, s2, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_inf
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__divdf3_b9
.L__divdf3_b8:
  li t1, 0
  slli t0, s0, 31
  sw t1, 0(s1)
  sw t0, 4(s1)
  lw t1, 0(s1)
  lw t0, 4(s1)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__divdf3_b9:
  addi a0, s3, 0
  addi a1, s2, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_zero
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__divdf3_b13
.L__divdf3_b10:
  addi a0, s7, 0
  addi a1, s4, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_zero
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__divdf3_b12
.L__divdf3_b11:
  li t1, 0
  li t0, 2146959360
  sw t1, 0(s1)
  sw t0, 4(s1)
  lw t1, 0(s1)
  lw t0, 4(s1)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__divdf3_b12:
  li t1, 0
  slli t2, s0, 31
  li t0, 2146435072
  or t1, t1, t1
  or t0, t2, t0
  sw t1, 0(s1)
  sw t0, 4(s1)
  lw t1, 0(s1)
  lw t0, 4(s1)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__divdf3_b13:
  addi a0, s7, 0
  addi a1, s4, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_zero
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__divdf3_b15
.L__divdf3_b14:
  li t1, 0
  slli t0, s0, 31
  sw t1, 0(s1)
  sw t0, 4(s1)
  lw t1, 0(s1)
  lw t0, 4(s1)
  addi a0, t1, 0
  addi a1, t0, 0
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__divdf3_b15:
  addi a0, s7, 0
  addi a1, s4, 0
  addi a2, s6, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_unpack
  addi s7, a0, 0
  addi s1, a1, 0
  addi a0, s3, 0
  addi a1, s2, 0
  addi a2, s5, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_unpack
  addi t3, a0, 0
  addi t2, a1, 0
  slli s4, s7, 3
  slli t1, s1, 3
  srli t0, s7, 29
  or s3, t1, t0
  slli s2, t3, 3
  slli t1, t2, 3
  srli t0, t3, 29
  or s1, t1, t0
  lw t1, 0(s6)
  lw t0, 0(s5)
  sub t0, t1, t0
  addi s5, t0, 1023
  addi a0, s4, 0
  addi a1, s3, 0
  addi a2, s2, 0
  addi a3, s1, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_cmp64
  addi t1, a0, 0
  li t0, 0
  slt t0, t1, t0
  beq t0, zero, .L__divdf3_b33
.L__divdf3_b16:
  slli t2, s4, 1
  slli t1, s3, 1
  srli t0, s4, 31
  or t0, t1, t0
  addi t1, s5, -1
  addi t3, t1, 0
  addi t1, t2, 0
.L__divdf3_b17:
  li t2, 0
  addi a6, t1, 0
  addi a5, t0, 0
  li a1, 0
  li a0, 0
  li t1, 0
.L__divdf3_b18:
  li t0, 62
  slt t0, a1, t0
  beq t0, zero, .L__divdf3_b36
.L__divdf3_b19:
  slli a4, t2, 1
  slli t1, t1, 1
  srli t0, t2, 31
  or a3, t1, t0
  sltu t2, s1, a5
  sub t5, s1, a5
  sltiu t1, t5, 1
  sltu t0, a6, s2
  xori t0, t0, 1
  and t0, t1, t0
  or t0, t2, t0
  beq t0, zero, .L__divdf3_b34
.L__divdf3_b20:
  sub a2, a6, s2
  sltu t1, a6, s2
  sub t0, a5, s1
  sub t2, t0, t1
  li t1, 1
  li t0, 0
  or t1, a4, t1
  or t0, a3, t0
  addi a5, t1, 0
  addi a4, t0, 0
  addi a3, a2, 0
  addi a2, t2, 0
.L__divdf3_b21:
  li t0, 50
  slt t0, a1, t0
  xori t0, t0, 1
  beq t0, zero, .L__divdf3_b35
.L__divdf3_b22:
  li t2, 0
  li t0, -2147483648
  and t1, a3, t2
  and t0, a2, t0
  sub t5, t1, t2
  sltu t1, zero, t5
  sub t5, t0, t2
  sltu t0, zero, t5
  or t0, t1, t0
.L__divdf3_b23:
  beq t0, zero, .L__divdf3_sel_else1
  li a0, 1
  j .L__divdf3_sel_end2
.L__divdf3_sel_else1:
.L__divdf3_sel_end2:
  slli t2, a3, 1
  slli t1, a2, 1
  srli t0, a3, 31
  or t0, t1, t0
  addi t1, a1, 1
  addi a6, t2, 0
  addi a1, t1, 0
  addi t2, a5, 0
  addi t1, a4, 0
  addi a5, t0, 0
  j .L__divdf3_b18
.L__divdf3_b24:
  li t2, 0
  li t0, -16777216
  and t1, a3, t2
  and t0, a2, t0
  sub t5, t1, t2
  sltu t1, zero, t5
  sub t5, t0, t2
  sltu t0, zero, t5
  or t0, t1, t0
  beq t0, zero, .L__divdf3_b27
.L__divdf3_b25:
  li t0, 64
  slt t0, a1, t0
  beq t0, zero, .L__divdf3_b27
.L__divdf3_b26:
  srli t1, a3, 1
  slli t0, a2, 31
  or t1, t1, t0
  srli t0, a2, 1
  addi t2, a1, 1
  addi a3, t1, 0
  addi a2, t0, 0
  addi a1, t2, 0
  j .L__divdf3_b24
.L__divdf3_b27:
  li t2, 0
  li t0, 8388608
  and t1, a3, t2
  and t0, a2, t0
  sub t5, t1, t2
  sltiu t1, t5, 1
  sub t5, t0, t2
  sltiu t0, t5, 1
  and t0, t1, t0
  beq t0, zero, .L__divdf3_b30
.L__divdf3_b28:
  li t0, 64
  slt t0, a1, t0
  beq t0, zero, .L__divdf3_b30
.L__divdf3_b29:
  slli t2, a3, 1
  slli t1, a2, 1
  srli t0, a3, 31
  or t0, t1, t0
  addi t1, a1, 1
  addi a3, t2, 0
  addi a2, t0, 0
  addi a1, t1, 0
  j .L__divdf3_b27
.L__divdf3_b30:
  li t0, 0
  sub t5, a0, t0
  sltu t0, zero, t5
  beq t0, zero, .L__divdf3_b37
.L__divdf3_b31:
  li t1, 1
  li t0, 0
  or t1, a3, t1
  or t0, a2, t0
.L__divdf3_b32:
  addi a0, t1, 0
  addi a1, t0, 0
  addi a2, t3, 0
  addi a3, s0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_finish
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  lw s8, 68(sp)
  lw s7, 64(sp)
  lw s6, 60(sp)
  lw s5, 56(sp)
  lw s4, 52(sp)
  lw s3, 48(sp)
  lw s2, 44(sp)
  lw s1, 40(sp)
  lw s0, 36(sp)
  lw ra, 32(sp)
  addi sp, sp, 80
  ret
.L__divdf3_b33:
  addi t1, s4, 0
  addi t0, s3, 0
  addi t3, s5, 0
  j .L__divdf3_b17
.L__divdf3_b34:
  addi a2, a5, 0
  addi a5, a4, 0
  addi a4, a3, 0
  addi a3, a6, 0
  j .L__divdf3_b21
.L__divdf3_b35:
  li t0, 0
  j .L__divdf3_b23
.L__divdf3_b36:
  addi a3, t2, 0
  addi a2, t1, 0
  li a1, 0
  j .L__divdf3_b24
.L__divdf3_b37:
  addi t1, a3, 0
  addi t0, a2, 0
  j .L__divdf3_b32
  .size __divdf3, .-__divdf3
  .type __goc_static_fn_softfloat_b15c6e00_soft_cmp3, @function
__goc_static_fn_softfloat_b15c6e00_soft_cmp3:
  addi sp, sp, -32
  sw ra, 16(sp)
  sw s0, 20(sp)
  sw s1, 24(sp)
  addi t3, a0, 0
  addi t2, a1, 0
  addi t1, a2, 0
  addi t0, a3, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_b0:
  addi s1, sp, 0
  addi s0, sp, 8
  sw t3, 0(s1)
  sw t2, 4(s1)
  sw t1, 0(s0)
  sw t0, 4(s0)
  lw t1, 0(s1)
  lw t0, 4(s1)
  addi a0, t1, 0
  addi a1, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_nan
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_b2
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_b1:
  li t0, 0
  addi a0, t0, 0
  lw s1, 24(sp)
  lw s0, 20(sp)
  lw ra, 16(sp)
  addi sp, sp, 32
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_b2:
  lw t1, 0(s0)
  lw t0, 4(s0)
  addi a0, t1, 0
  addi a1, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_nan
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  bne t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_b1
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_b3:
  lw a3, 0(s1)
  lw a2, 4(s1)
  srli t3, a2, 31
  lw a1, 0(s0)
  lw a0, 4(s0)
  srli t0, a0, 31
  sub t5, t3, t0
  sltu t0, zero, t5
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_b5
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_b4:
  li t0, 0
  sub t5, t3, t0
  sltu t0, zero, t5
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_sel_else1
  li t0, -1
  j .L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_sel_end2
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_sel_else1:
  li t0, 1
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_sel_end2:
  addi a0, t0, 0
  lw s1, 24(sp)
  lw s0, 20(sp)
  lw ra, 16(sp)
  addi sp, sp, 32
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_b5:
  li t2, 2146435072
  and t0, a2, t2
  srli t1, t0, 20
  and t0, a0, t2
  srli t0, t0, 20
  sub t5, t1, t0
  sltu t2, zero, t5
  beq t2, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_b7
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_b6:
  sltu t0, t0, t1
  slli t0, t0, 31
  srli t1, t0, 31
  li t0, 0
  sub t5, t3, t0
  sltiu t0, t5, 1
  slli t0, t0, 31
  srli t0, t0, 31
  sub t5, t1, t0
  sltiu t0, t5, 1
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_sel_else3
  li t0, 1
  j .L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_sel_end4
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_sel_else3:
  li t0, -1
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_sel_end4:
  addi a0, t0, 0
  lw s1, 24(sp)
  lw s0, 20(sp)
  lw ra, 16(sp)
  addi sp, sp, 32
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_b7:
  li t0, 1048575
  and t1, a2, t0
  and t0, a0, t0
  sub t5, t1, t0
  sltu t2, zero, t5
  beq t2, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_b9
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_b8:
  sltu t0, t0, t1
  slli t0, t0, 31
  srli t1, t0, 31
  li t0, 0
  sub t5, t3, t0
  sltiu t0, t5, 1
  slli t0, t0, 31
  srli t0, t0, 31
  sub t5, t1, t0
  sltiu t0, t5, 1
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_sel_else5
  li t0, 1
  j .L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_sel_end6
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_sel_else5:
  li t0, -1
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_sel_end6:
  addi a0, t0, 0
  lw s1, 24(sp)
  lw s0, 20(sp)
  lw ra, 16(sp)
  addi sp, sp, 32
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_b9:
  sub t5, a3, a1
  sltu t0, zero, t5
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_b11
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_b10:
  sltu t0, a1, a3
  slli t0, t0, 31
  srli t1, t0, 31
  li t0, 0
  sub t5, t3, t0
  sltiu t0, t5, 1
  slli t0, t0, 31
  srli t0, t0, 31
  sub t5, t1, t0
  sltiu t0, t5, 1
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_sel_else7
  li t0, 1
  j .L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_sel_end8
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_sel_else7:
  li t0, -1
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_sel_end8:
  addi a0, t0, 0
  lw s1, 24(sp)
  lw s0, 20(sp)
  lw ra, 16(sp)
  addi sp, sp, 32
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_cmp3_b11:
  li t0, 0
  addi a0, t0, 0
  lw s1, 24(sp)
  lw s0, 20(sp)
  lw ra, 16(sp)
  addi sp, sp, 32
  ret
  .size __goc_static_fn_softfloat_b15c6e00_soft_cmp3, .-__goc_static_fn_softfloat_b15c6e00_soft_cmp3
  .type __goc_static_fn_softfloat_b15c6e00_soft_either_nan, @function
__goc_static_fn_softfloat_b15c6e00_soft_either_nan:
  addi sp, sp, -32
  sw ra, 16(sp)
  sw s0, 20(sp)
  addi t3, a1, 0
  addi t2, a2, 0
  addi t1, a3, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_either_nan_b0:
  addi t0, sp, 0
  addi s0, sp, 8
  sw a0, 0(t0)
  sw t3, 4(t0)
  sw t2, 0(s0)
  sw t1, 4(s0)
  lw t1, 0(t0)
  lw t0, 4(t0)
  addi a0, t1, 0
  addi a1, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_nan
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  bne t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_either_nan_b3
  j .L__goc_static_fn_softfloat_b15c6e00_soft_either_nan_b2
.L__goc_static_fn_softfloat_b15c6e00_soft_either_nan_b1:
  slli t0, t0, 31
  srli t0, t0, 31
  addi a0, t0, 0
  lw s0, 20(sp)
  lw ra, 16(sp)
  addi sp, sp, 32
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_either_nan_b2:
  lw t1, 0(s0)
  lw t0, 4(s0)
  addi a0, t1, 0
  addi a1, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_nan
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  j .L__goc_static_fn_softfloat_b15c6e00_soft_either_nan_b1
.L__goc_static_fn_softfloat_b15c6e00_soft_either_nan_b3:
  li t0, 1
  j .L__goc_static_fn_softfloat_b15c6e00_soft_either_nan_b1
  .size __goc_static_fn_softfloat_b15c6e00_soft_either_nan, .-__goc_static_fn_softfloat_b15c6e00_soft_either_nan
  .globl __eqdf2
  .type __eqdf2, @function
__eqdf2:
  addi sp, sp, -32
  sw ra, 0(sp)
  sw s0, 4(sp)
  sw s1, 8(sp)
  sw s2, 12(sp)
  sw s3, 16(sp)
  addi s3, a0, 0
  addi s2, a1, 0
  addi s1, a2, 0
  addi s0, a3, 0
.L__eqdf2_b0:
  addi a0, s3, 0
  addi a1, s2, 0
  addi a2, s1, 0
  addi a3, s0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_either_nan
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__eqdf2_b2
.L__eqdf2_b1:
  li t0, 1
  addi a0, t0, 0
  lw s3, 16(sp)
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 32
  ret
.L__eqdf2_b2:
  addi a0, s3, 0
  addi a1, s2, 0
  addi a2, s1, 0
  addi a3, s0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_cmp3
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltiu t0, t5, 1
  beq t0, zero, .L__eqdf2_sel_else1
  li t0, 0
  j .L__eqdf2_sel_end2
.L__eqdf2_sel_else1:
  li t0, 1
.L__eqdf2_sel_end2:
  addi a0, t0, 0
  lw s3, 16(sp)
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 32
  ret
  .size __eqdf2, .-__eqdf2
  .globl __nedf2
  .type __nedf2, @function
__nedf2:
  addi sp, sp, -32
  sw ra, 0(sp)
  sw s0, 4(sp)
  sw s1, 8(sp)
  sw s2, 12(sp)
  sw s3, 16(sp)
  addi s3, a0, 0
  addi s2, a1, 0
  addi s1, a2, 0
  addi s0, a3, 0
.L__nedf2_b0:
  addi a0, s3, 0
  addi a1, s2, 0
  addi a2, s1, 0
  addi a3, s0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_either_nan
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__nedf2_b2
.L__nedf2_b1:
  li t0, 0
  addi a0, t0, 0
  lw s3, 16(sp)
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 32
  ret
.L__nedf2_b2:
  addi a0, s3, 0
  addi a1, s2, 0
  addi a2, s1, 0
  addi a3, s0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_cmp3
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltiu t0, t5, 1
  beq t0, zero, .L__nedf2_sel_else1
  li t0, 0
  j .L__nedf2_sel_end2
.L__nedf2_sel_else1:
  li t0, 1
.L__nedf2_sel_end2:
  addi a0, t0, 0
  lw s3, 16(sp)
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 32
  ret
  .size __nedf2, .-__nedf2
  .globl __ltdf2
  .type __ltdf2, @function
__ltdf2:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t3, a0, 0
  addi t2, a1, 0
  addi t1, a2, 0
  addi t0, a3, 0
.L__ltdf2_b0:
  addi a0, t3, 0
  addi a1, t2, 0
  addi a2, t1, 0
  addi a3, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_cmp3
  addi t0, a0, 0
  addi a0, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __ltdf2, .-__ltdf2
  .globl __ledf2
  .type __ledf2, @function
__ledf2:
  addi sp, sp, -32
  sw ra, 0(sp)
  sw s0, 4(sp)
  sw s1, 8(sp)
  sw s2, 12(sp)
  sw s3, 16(sp)
  addi s3, a0, 0
  addi s2, a1, 0
  addi s1, a2, 0
  addi s0, a3, 0
.L__ledf2_b0:
  addi a0, s3, 0
  addi a1, s2, 0
  addi a2, s1, 0
  addi a3, s0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_either_nan
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__ledf2_b2
.L__ledf2_b1:
  li t0, 1
  addi a0, t0, 0
  lw s3, 16(sp)
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 32
  ret
.L__ledf2_b2:
  addi a0, s3, 0
  addi a1, s2, 0
  addi a2, s1, 0
  addi a3, s0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_cmp3
  addi t1, a0, 0
  li t0, 0
  slt t0, t0, t1
  xori t0, t0, 1
  beq t0, zero, .L__ledf2_sel_else1
  li t0, -1
  j .L__ledf2_sel_end2
.L__ledf2_sel_else1:
  li t0, 1
.L__ledf2_sel_end2:
  addi a0, t0, 0
  lw s3, 16(sp)
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 32
  ret
  .size __ledf2, .-__ledf2
  .globl __gedf2
  .type __gedf2, @function
__gedf2:
  addi sp, sp, -32
  sw ra, 0(sp)
  sw s0, 4(sp)
  sw s1, 8(sp)
  sw s2, 12(sp)
  sw s3, 16(sp)
  addi s3, a0, 0
  addi s2, a1, 0
  addi s1, a2, 0
  addi s0, a3, 0
.L__gedf2_b0:
  addi a0, s3, 0
  addi a1, s2, 0
  addi a2, s1, 0
  addi a3, s0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_either_nan
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__gedf2_b2
.L__gedf2_b1:
  li t0, -1
  addi a0, t0, 0
  lw s3, 16(sp)
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 32
  ret
.L__gedf2_b2:
  addi a0, s3, 0
  addi a1, s2, 0
  addi a2, s1, 0
  addi a3, s0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_cmp3
  addi t1, a0, 0
  li t0, 0
  slt t0, t1, t0
  xori t0, t0, 1
  beq t0, zero, .L__gedf2_sel_else1
  li t0, 1
  j .L__gedf2_sel_end2
.L__gedf2_sel_else1:
  li t0, -1
.L__gedf2_sel_end2:
  addi a0, t0, 0
  lw s3, 16(sp)
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 32
  ret
  .size __gedf2, .-__gedf2
  .globl __gtdf2
  .type __gtdf2, @function
__gtdf2:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t3, a0, 0
  addi t2, a1, 0
  addi t1, a2, 0
  addi t0, a3, 0
.L__gtdf2_b0:
  addi a0, t3, 0
  addi a1, t2, 0
  addi a2, t1, 0
  addi a3, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_cmp3
  addi t0, a0, 0
  addi a0, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __gtdf2, .-__gtdf2
  .globl __unordereddf2
  .type __unordereddf2, @function
__unordereddf2:
  addi sp, sp, -32
  sw ra, 16(sp)
  sw s0, 20(sp)
  addi t3, a1, 0
  addi t2, a2, 0
  addi t1, a3, 0
.L__unordereddf2_b0:
  addi t0, sp, 0
  addi s0, sp, 8
  sw a0, 0(t0)
  sw t3, 4(t0)
  sw t2, 0(s0)
  sw t1, 4(s0)
  lw t1, 0(t0)
  lw t0, 4(t0)
  addi a0, t1, 0
  addi a1, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_nan
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  bne t0, zero, .L__unordereddf2_b3
  j .L__unordereddf2_b2
.L__unordereddf2_b1:
  slli t0, t0, 31
  srli t0, t0, 31
  addi a0, t0, 0
  lw s0, 20(sp)
  lw ra, 16(sp)
  addi sp, sp, 32
  ret
.L__unordereddf2_b2:
  lw t1, 0(s0)
  lw t0, 4(s0)
  addi a0, t1, 0
  addi a1, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_nan
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  j .L__unordereddf2_b1
.L__unordereddf2_b3:
  li t0, 1
  j .L__unordereddf2_b1
  .size __unordereddf2, .-__unordereddf2
  .globl __unorddf2
  .type __unorddf2, @function
__unorddf2:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t3, a0, 0
  addi t2, a1, 0
  addi t1, a2, 0
  addi t0, a3, 0
.L__unorddf2_b0:
  addi a0, t3, 0
  addi a1, t2, 0
  addi a2, t1, 0
  addi a3, t0, 0
  call __unordereddf2
  addi t0, a0, 0
  addi a0, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __unorddf2, .-__unorddf2
  .globl __fixdfdi
  .type __fixdfdi, @function
__fixdfdi:
  addi sp, sp, -16
  sw ra, 8(sp)
  sw s0, 12(sp)
  addi t1, a0, 0
  addi t0, a1, 0
.L__fixdfdi_b0:
  addi s0, sp, 0
  sw t1, 0(s0)
  sw t0, 4(s0)
  lw t1, 0(s0)
  lw t0, 4(s0)
  addi a0, t1, 0
  addi a1, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_nan
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__fixdfdi_b2
.L__fixdfdi_b1:
  li t0, 0
  addi a0, t0, 0
  addi a1, t0, 0
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 16
  ret
.L__fixdfdi_b2:
  lw t1, 0(s0)
  lw t0, 4(s0)
  addi a0, t1, 0
  addi a1, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_inf
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__fixdfdi_b6
.L__fixdfdi_b3:
  lw t0, 0(s0)
  lw t0, 4(s0)
  srli t1, t0, 31
  li t0, 0
  sub t5, t1, t0
  sltu t1, zero, t5
  sub t5, t0, t0
  sltu t0, zero, t5
  or t0, t1, t0
  beq t0, zero, .L__fixdfdi_b5
.L__fixdfdi_b4:
  li t1, 0
  li t0, -2147483648
  addi a0, t1, 0
  addi a1, t0, 0
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 16
  ret
.L__fixdfdi_b5:
  li t1, -1
  li t0, 2147483647
  addi a0, t1, 0
  addi a1, t0, 0
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 16
  ret
.L__fixdfdi_b6:
  lw t3, 0(s0)
  lw t2, 4(s0)
  srli t1, t2, 31
  li t0, 0
  sub t5, t1, t0
  sltu t1, zero, t5
  sub t5, t0, t0
  sltu t0, zero, t5
  or t0, t1, t0
  beq t0, zero, .L__fixdfdi_b33
.L__fixdfdi_b7:
  li t1, 0
  li t0, -2147483648
  xor t1, t3, t1
  xor t0, t2, t0
  sw t1, 0(s0)
  sw t0, 4(s0)
  li a4, 1
.L__fixdfdi_b8:
  lw t2, 0(s0)
  lw a1, 4(s0)
  li a0, 0
  li t0, 2146435072
  and t0, a1, t0
  srli t3, t0, 20
  li t1, -1
  li t0, 1048575
  and t2, t2, t1
  and t1, a1, t0
  li t0, 1048576
  or a6, t2, a0
  or a5, t1, t0
  sub t5, a6, a0
  sltiu t1, t5, 1
  sub t5, a5, t0
  sltiu t0, t5, 1
  and t0, t1, t0
  beq t0, zero, .L__fixdfdi_b31
.L__fixdfdi_b9:
  li t0, 0
  sub t5, t3, t0
  sltiu t0, t5, 1
  beq t0, zero, .L__fixdfdi_b11
.L__fixdfdi_b10:
  li t0, 0
  addi a0, t0, 0
  addi a1, t0, 0
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 16
  ret
.L__fixdfdi_b11:
  addi t1, t3, -1023
  li t0, 63
  slt t0, t0, t1
  beq t0, zero, .L__fixdfdi_b15
.L__fixdfdi_b12:
  li t0, 0
  sub t5, a4, t0
  sltu t0, zero, t5
  beq t0, zero, .L__fixdfdi_b14
.L__fixdfdi_b13:
  li t1, 0
  li t0, -2147483648
  addi a0, t1, 0
  addi a1, t0, 0
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 16
  ret
.L__fixdfdi_b14:
  li t1, -1
  li t0, 2147483647
  addi a0, t1, 0
  addi a1, t0, 0
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 16
  ret
.L__fixdfdi_b15:
  li t0, 0
  slt t0, t1, t0
  beq t0, zero, .L__fixdfdi_b17
.L__fixdfdi_b16:
  li t0, 0
  addi a0, t0, 0
  addi a1, t0, 0
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 16
  ret
.L__fixdfdi_b17:
  li t0, 52
  slt t0, t1, t0
  beq t0, zero, .L__fixdfdi_b22
.L__fixdfdi_b18:
  li t0, 52
  sub t3, t0, t1
  andi a2, t3, 31
  li t1, 0
  li t0, 32
  sub t0, t0, a2
  andi a1, t0, 31
  sltu t0, zero, a2
  sub t2, t1, t0
  srli t0, t3, 5
  andi t0, t0, 1
  sub a0, t1, t0
  xori t3, a0, -1
  srl t1, a6, a2
  sll t0, a5, a1
  and t0, t0, t2
  or t0, t1, t0
  srl t2, a5, a2
  and t1, t0, t3
  and t0, t2, a0
  or t1, t1, t0
  and t0, t2, t3
  addi t3, t0, 0
.L__fixdfdi_b19:
  li t0, 0
  sub t5, a4, t0
  sltu t0, zero, t5
  beq t0, zero, .L__fixdfdi_b21
.L__fixdfdi_b20:
  li t0, 0
  sub t2, t0, t1
  sltu t1, t0, t1
  sub t0, t0, t3
  sub t0, t0, t1
  addi a0, t2, 0
  addi a1, t0, 0
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 16
  ret
.L__fixdfdi_b21:
  addi a0, t1, 0
  addi a1, t3, 0
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 16
  ret
.L__fixdfdi_b22:
  li t0, 52
  slt t0, t0, t1
  beq t0, zero, .L__fixdfdi_b35
.L__fixdfdi_b23:
  li t0, 63
  sub t5, t1, t0
  sltiu t0, t5, 1
  beq t0, zero, .L__fixdfdi_b30
.L__fixdfdi_b24:
  slli a1, a6, 11
  slli t1, a5, 11
  srli t0, a6, 21
  or a0, t1, t0
  li t3, 0
  li t0, -2147483648
  sltu t2, t0, a0
  sub t5, t0, a0
  sltiu t1, t5, 1
  sltu t0, t3, a1
  and t0, t1, t0
  or t0, t2, t0
  beq t0, zero, .L__fixdfdi_b34
.L__fixdfdi_b25:
  li t0, 0
  sub t5, a4, t0
  sltu t0, zero, t5
  beq t0, zero, .L__fixdfdi_b27
.L__fixdfdi_b26:
  li t1, 0
  li t0, -2147483648
  addi a0, t1, 0
  addi a1, t0, 0
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 16
  ret
.L__fixdfdi_b27:
  li t1, -1
  li t0, 2147483647
  addi a0, t1, 0
  addi a1, t0, 0
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 16
  ret
.L__fixdfdi_b28:
.L__fixdfdi_b29:
  addi t3, t0, 0
  j .L__fixdfdi_b19
.L__fixdfdi_b30:
  addi t3, t1, -52
  andi a3, t3, 31
  li t1, 0
  li t0, 32
  sub t0, t0, a3
  andi a2, t0, 31
  sltu t0, zero, a3
  sub t2, t1, t0
  srli t0, t3, 5
  andi t0, t0, 1
  sub a1, t1, t0
  xori a0, a1, -1
  sll t3, a6, a3
  sll t1, a5, a3
  srl t0, a6, a2
  and t0, t0, t2
  or t0, t1, t0
  and t2, t3, a0
  and t1, t0, a0
  and t0, t3, a1
  or t0, t1, t0
  addi t1, t2, 0
  j .L__fixdfdi_b28
.L__fixdfdi_b31:
  li t0, 0
  sub t5, t3, t0
  sltiu t0, t5, 1
  beq t0, zero, .L__fixdfdi_b11
.L__fixdfdi_b32:
  li t0, 0
  addi a0, t0, 0
  addi a1, t0, 0
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 16
  ret
.L__fixdfdi_b33:
  li a4, 0
  j .L__fixdfdi_b8
.L__fixdfdi_b34:
  addi t1, a1, 0
  addi t0, a0, 0
  j .L__fixdfdi_b28
.L__fixdfdi_b35:
  addi t1, a6, 0
  addi t0, a5, 0
  j .L__fixdfdi_b29
  .size __fixdfdi, .-__fixdfdi
  .globl __fixdfsi
  .type __fixdfsi, @function
__fixdfsi:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t1, a0, 0
  addi t0, a1, 0
.L__fixdfsi_b0:
  addi a0, t1, 0
  addi a1, t0, 0
  call __fixdfdi
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __fixdfsi, .-__fixdfsi
  .globl __fixunsdfdi
  .type __fixunsdfdi, @function
__fixunsdfdi:
  addi sp, sp, -16
  sw ra, 8(sp)
  sw s0, 12(sp)
  addi t1, a0, 0
  addi t0, a1, 0
.L__fixunsdfdi_b0:
  addi s0, sp, 0
  sw t1, 0(s0)
  sw t0, 4(s0)
  lw t1, 0(s0)
  lw t0, 4(s0)
  addi a0, t1, 0
  addi a1, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_nan
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__fixunsdfdi_b2
.L__fixunsdfdi_b1:
  li t0, 0
  addi a0, t0, 0
  addi a1, t0, 0
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 16
  ret
.L__fixunsdfdi_b2:
  lw t1, 0(s0)
  lw t0, 4(s0)
  addi a0, t1, 0
  addi a1, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_is_inf
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltu t0, zero, t5
  beq t0, zero, .L__fixunsdfdi_b6
.L__fixunsdfdi_b3:
  lw t0, 0(s0)
  lw t0, 4(s0)
  srli t1, t0, 31
  li t0, 0
  sub t5, t1, t0
  sltu t1, zero, t5
  sub t5, t0, t0
  sltu t0, zero, t5
  or t0, t1, t0
  beq t0, zero, .L__fixunsdfdi_b5
.L__fixunsdfdi_b4:
  li t0, 0
  addi a0, t0, 0
  addi a1, t0, 0
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 16
  ret
.L__fixunsdfdi_b5:
  li t0, -1
  addi a0, t0, 0
  addi a1, t0, 0
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 16
  ret
.L__fixunsdfdi_b6:
  lw t2, 0(s0)
  lw a1, 4(s0)
  srli t1, a1, 31
  li t0, 0
  sub t5, t1, t0
  sltu t1, zero, t5
  sub t5, t0, t0
  sltu t0, zero, t5
  or t0, t1, t0
  beq t0, zero, .L__fixunsdfdi_b8
.L__fixunsdfdi_b7:
  li t0, 0
  addi a0, t0, 0
  addi a1, t0, 0
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 16
  ret
.L__fixunsdfdi_b8:
  li a0, 0
  li t0, 2146435072
  and t0, a1, t0
  srli t3, t0, 20
  li t1, -1
  li t0, 1048575
  and t2, t2, t1
  and t1, a1, t0
  li t0, 1048576
  or a5, t2, a0
  or a4, t1, t0
  sub t5, t3, a0
  sltiu t0, t5, 1
  beq t0, zero, .L__fixunsdfdi_b10
.L__fixunsdfdi_b9:
  li t0, 0
  addi a0, t0, 0
  addi a1, t0, 0
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 16
  ret
.L__fixunsdfdi_b10:
  addi t1, t3, -1023
  li t0, 0
  slt t0, t1, t0
  beq t0, zero, .L__fixunsdfdi_b12
.L__fixunsdfdi_b11:
  li t0, 0
  addi a0, t0, 0
  addi a1, t0, 0
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 16
  ret
.L__fixunsdfdi_b12:
  li t0, 63
  slt t0, t0, t1
  beq t0, zero, .L__fixunsdfdi_b14
.L__fixunsdfdi_b13:
  li t0, -1
  addi a0, t0, 0
  addi a1, t0, 0
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 16
  ret
.L__fixunsdfdi_b14:
  li t0, 52
  slt t0, t1, t0
  beq t0, zero, .L__fixunsdfdi_b17
.L__fixunsdfdi_b15:
  li t0, 52
  sub t3, t0, t1
  andi a2, t3, 31
  li t1, 0
  li t0, 32
  sub t0, t0, a2
  andi a1, t0, 31
  sltu t0, zero, a2
  sub t2, t1, t0
  srli t0, t3, 5
  andi t0, t0, 1
  sub a0, t1, t0
  xori t3, a0, -1
  srl t1, a5, a2
  sll t0, a4, a1
  and t0, t0, t2
  or t0, t1, t0
  srl t2, a4, a2
  and t1, t0, t3
  and t0, t2, a0
  or t1, t1, t0
  and t0, t2, t3
.L__fixunsdfdi_b16:
  addi a0, t1, 0
  addi a1, t0, 0
  lw s0, 12(sp)
  lw ra, 8(sp)
  addi sp, sp, 16
  ret
.L__fixunsdfdi_b17:
  li t0, 52
  slt t0, t0, t1
  beq t0, zero, .L__fixunsdfdi_b20
.L__fixunsdfdi_b18:
  addi t3, t1, -52
  andi a3, t3, 31
  li t1, 0
  li t0, 32
  sub t0, t0, a3
  andi a2, t0, 31
  sltu t0, zero, a3
  sub t2, t1, t0
  srli t0, t3, 5
  andi t0, t0, 1
  sub a1, t1, t0
  xori a0, a1, -1
  sll t3, a5, a3
  sll t1, a4, a3
  srl t0, a5, a2
  and t0, t0, t2
  or t0, t1, t0
  and t2, t3, a0
  and t1, t0, a0
  and t0, t3, a1
  or t0, t1, t0
  addi t1, t2, 0
.L__fixunsdfdi_b19:
  j .L__fixunsdfdi_b16
.L__fixunsdfdi_b20:
  addi t1, a5, 0
  addi t0, a4, 0
  j .L__fixunsdfdi_b19
  .size __fixunsdfdi, .-__fixunsdfdi
  .type __goc_static_fn_softfloat_b15c6e00_soft_from_uint, @function
__goc_static_fn_softfloat_b15c6e00_soft_from_uint:
  addi sp, sp, -16
  sw ra, 0(sp)
  sw s0, 4(sp)
  sw s1, 8(sp)
  sw s2, 12(sp)
  addi s2, a0, 0
  addi s1, a1, 0
  addi s0, a2, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b0:
  addi a0, s2, 0
  addi a1, s1, 0
  call __goc_static_fn_softfloat_b15c6e00_nonzero64
  addi t1, a0, 0
  li t0, 0
  sub t5, t1, t0
  sltiu t0, t5, 1
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b14
.L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b1:
  li t0, 0
  addi a0, t0, 0
  addi a1, t0, 0
  addi a2, t0, 0
  addi a3, s0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_finish
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b2:
  li t0, 0
  slt t0, t0, a3
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b12
.L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b3:
  andi a4, a3, 31
  li a1, 0
  li t0, 32
  sub t0, t0, a4
  andi a2, t0, 31
  sltu t0, zero, a4
  sub t2, a1, t0
  srli t0, a3, 5
  andi t0, t0, 1
  sub a0, a1, t0
  xori t3, a0, -1
  srl t1, s2, a4
  sll t0, s1, a2
  and t0, t0, t2
  or t0, t1, t0
  srl t2, s1, a4
  and t1, t0, t3
  and t0, t2, a0
  or t1, t1, t0
  and t2, t2, t3
  li t0, 1
  and t1, t1, t0
  and t0, t2, a1
  sub t5, t1, a1
  sltiu t1, t5, 1
  sub t5, t0, a1
  sltiu t0, t5, 1
  and t0, t1, t0
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b5
.L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b4:
  addi t0, a3, -1
  addi a3, t0, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b2
.L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b5:
  li t0, 55
  slt t0, t0, a3
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b11
.L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b6:
  addi a2, a3, -55
  andi a4, a2, 31
  li t1, 0
  li t0, 32
  sub t0, t0, a4
  andi a1, t0, 31
  sltu t0, zero, a4
  sub t2, t1, t0
  srli t0, a2, 5
  andi t0, t0, 1
  sub a0, t1, t0
  xori t3, a0, -1
  srl t1, s2, a4
  sll t0, s1, a1
  and t0, t0, t2
  or t0, t1, t0
  srl t2, s1, a4
  and t1, t0, t3
  and t0, t2, a0
  or t1, t1, t0
  and t0, t2, t3
  addi t2, a2, 0
  addi a1, t1, 0
  addi a0, t0, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b7:
  li t0, 0
  slt t0, t0, t2
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b15
.L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b8:
  li a6, 1
  li a4, 0
  andi t1, t2, 31
  li t0, 32
  sub t0, t0, t1
  andi a7, t0, 31
  sltu t0, zero, t1
  sub t3, a4, t0
  srli t0, t2, 5
  andi t0, t0, 1
  sub a5, a4, t0
  xori a2, a5, -1
  sll t2, a6, t1
  sll t1, a4, t1
  srl t0, a6, a7
  and t0, t0, t3
  or t0, t1, t0
  and t3, t2, a2
  and t1, t0, a2
  and t0, t2, a5
  or t0, t1, t0
  sub t2, t3, a6
  sltu t1, t3, a6
  sub t0, t0, a4
  sub t0, t0, t1
  and t1, s2, t2
  and t0, s1, t0
  sub t5, t1, a4
  sltu t1, zero, t5
  sub t5, t0, a4
  sltu t0, zero, t5
  or t0, t1, t0
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b16
.L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b9:
  li t1, 1
  li t0, 0
  or t1, a1, t1
  or t0, a0, t0
.L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b10:
  addi t2, a3, 1023
  addi a0, t1, 0
  addi a1, t0, 0
  addi a2, t2, 0
  addi a3, s0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_finish
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
.L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b11:
  li t0, 55
  slt t0, a3, t0
  beq t0, zero, .L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b17
.L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b12:
  li t0, 55
  sub a4, t0, a3
  andi a5, a4, 31
  li t1, 0
  li t0, 32
  sub t0, t0, a5
  andi a2, t0, 31
  sltu t0, zero, a5
  sub t2, t1, t0
  srli t0, a4, 5
  andi t0, t0, 1
  sub a1, t1, t0
  xori a0, a1, -1
  sll t3, s2, a5
  sll t1, s1, a5
  srl t0, s2, a2
  and t0, t0, t2
  or t0, t1, t0
  and t2, t3, a0
  and t1, t0, a0
  and t0, t3, a1
  or t0, t1, t0
  addi t1, t2, 0
  addi t2, a4, 0
.L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b13:
  addi a1, t1, 0
  addi a0, t0, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b7
.L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b14:
  li a3, 63
  j .L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b2
.L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b15:
  addi t1, a1, 0
  addi t0, a0, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b10
.L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b16:
  addi t1, a1, 0
  addi t0, a0, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b10
.L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b17:
  li t2, 0
  addi t1, s2, 0
  addi t0, s1, 0
  j .L__goc_static_fn_softfloat_b15c6e00_soft_from_uint_b13
  .size __goc_static_fn_softfloat_b15c6e00_soft_from_uint, .-__goc_static_fn_softfloat_b15c6e00_soft_from_uint
  .globl __floatsidf
  .type __floatsidf, @function
__floatsidf:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t2, a0, 0
.L__floatsidf_b0:
  li t1, 0
  li t0, 0
  addi a0, t2, 0
  addi a1, t1, 0
  addi a2, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_from_uint
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __floatsidf, .-__floatsidf
  .globl __floatdidf
  .type __floatdidf, @function
__floatdidf:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t3, a1, 0
.L__floatdidf_b0:
  li t0, 0
  slt t2, t3, t0
  sub t5, t3, t0
  sltiu t1, t5, 1
  sltu t0, a0, t0
  and t0, t1, t0
  or t0, t2, t0
  beq t0, zero, .L__floatdidf_b2
.L__floatdidf_b1:
  li t0, 0
  sub t2, t0, a0
  sltu t1, t0, a0
  sub t0, t0, t3
  sub t1, t0, t1
  li t0, 1
  addi a0, t2, 0
  addi a1, t1, 0
  addi a2, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_from_uint
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
.L__floatdidf_b2:
  li t0, 0
  addi a1, t3, 0
  addi a2, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_from_uint
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __floatdidf, .-__floatdidf
  .globl __floatunsidf
  .type __floatunsidf, @function
__floatunsidf:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t2, a0, 0
.L__floatunsidf_b0:
  li t1, 0
  li t0, 0
  addi a0, t2, 0
  addi a1, t1, 0
  addi a2, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_from_uint
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __floatunsidf, .-__floatunsidf
  .globl __floatunsdfdi
  .type __floatunsdfdi, @function
__floatunsdfdi:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t2, a0, 0
  addi t1, a1, 0
.L__floatunsdfdi_b0:
  li t0, 0
  addi a0, t2, 0
  addi a1, t1, 0
  addi a2, t0, 0
  call __goc_static_fn_softfloat_b15c6e00_soft_from_uint
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __floatunsdfdi, .-__floatunsdfdi
  .globl __extendsfdf2
  .type __extendsfdf2, @function
__extendsfdf2:
  addi sp, sp, -32
  sw ra, 16(sp)
  addi t1, a0, 0
.L__extendsfdf2_b0:
  addi t0, sp, 0
  addi a1, sp, 8
  sw t1, 0(t0)
  lw t1, 0(t0)
  srli a4, t1, 31
  srli t0, t1, 23
  andi t3, t0, 255
  li t0, 8388607
  and a3, t1, t0
  li t0, 255
  sub t5, t3, t0
  sltiu t0, t5, 1
  beq t0, zero, .L__extendsfdf2_b4
.L__extendsfdf2_b1:
  li t1, 0
  sub t5, a3, t1
  sltu t0, zero, t5
  beq t0, zero, .L__extendsfdf2_sel_else1
  li t3, 0
  j .L__extendsfdf2_sel_end2
.L__extendsfdf2_sel_else1:
  li t3, 0
.L__extendsfdf2_sel_end2:
  beq t0, zero, .L__extendsfdf2_sel_else3
  li t2, 2146959360
  j .L__extendsfdf2_sel_end4
.L__extendsfdf2_sel_else3:
  li t2, 0
.L__extendsfdf2_sel_end4:
  li t0, 2146435072
  or t3, t1, t3
  or t2, t0, t2
  sw t3, 0(a1)
  sw t2, 4(a1)
  sub t5, a4, t1
  sltu t0, zero, t5
  beq t0, zero, .L__extendsfdf2_b3
.L__extendsfdf2_b2:
  li t1, 0
  li t0, -2147483648
  or t1, t3, t1
  or t0, t2, t0
  sw t1, 0(a1)
  sw t0, 4(a1)
.L__extendsfdf2_b3:
  lw t1, 0(a1)
  lw t0, 4(a1)
  addi a0, t1, 0
  addi a1, t0, 0
  lw ra, 16(sp)
  addi sp, sp, 32
  ret
.L__extendsfdf2_b4:
  li t0, 0
  sub t5, t3, t0
  sltiu t0, t5, 1
  beq t0, zero, .L__extendsfdf2_b8
.L__extendsfdf2_b5:
  li t0, 0
  sub t5, a3, t0
  sltiu t0, t5, 1
  beq t0, zero, .L__extendsfdf2_b7
.L__extendsfdf2_b6:
  li t1, 0
  slli t0, a4, 31
  sw t1, 0(a1)
  sw t0, 4(a1)
  lw t1, 0(a1)
  lw t0, 4(a1)
  addi a0, t1, 0
  addi a1, t0, 0
  lw ra, 16(sp)
  addi sp, sp, 32
  ret
.L__extendsfdf2_b7:
  li t0, 0
  li a0, 0
  slli t3, a4, 31
  slli t2, a3, 29
  slli t1, t0, 29
  srli t0, a3, 3
  or t0, t1, t0
  or t1, a0, t2
  or t0, t3, t0
  sw t1, 0(a1)
  sw t0, 4(a1)
  lw t1, 0(a1)
  lw t0, 4(a1)
  addi a0, t1, 0
  addi a1, t0, 0
  lw ra, 16(sp)
  addi sp, sp, 32
  ret
.L__extendsfdf2_b8:
  li a2, 0
  li t2, 0
  slli t1, a4, 31
  addi t0, t3, 896
  slli t0, t0, 20
  or a0, t2, t2
  or t3, t1, t0
  slli t2, a3, 29
  slli t1, a2, 29
  srli t0, a3, 3
  or t0, t1, t0
  or t1, a0, t2
  or t0, t3, t0
  sw t1, 0(a1)
  sw t0, 4(a1)
  lw t1, 0(a1)
  lw t0, 4(a1)
  addi a0, t1, 0
  addi a1, t0, 0
  lw ra, 16(sp)
  addi sp, sp, 32
  ret
  .size __extendsfdf2, .-__extendsfdf2
  .globl __truncdfsf2
  .type __truncdfsf2, @function
__truncdfsf2:
  addi sp, sp, -64
  sw ra, 12(sp)
  sw s0, 16(sp)
  sw s1, 20(sp)
  sw s2, 24(sp)
  sw s3, 28(sp)
  sw s4, 32(sp)
  sw s5, 36(sp)
  sw s6, 40(sp)
  sw s7, 44(sp)
  sw s8, 48(sp)
  sw s9, 52(sp)
  addi t2, a0, 0
  addi t1, a1, 0
.L__truncdfsf2_b0:
  addi t0, sp, 0
  addi t3, sp, 8
  sw t2, 0(t0)
  sw t1, 4(t0)
  lw a2, 0(t0)
  lw a3, 4(t0)
  srli a0, a3, 31
  srli t0, a3, 20
  li a1, 2047
  and t2, t0, a1
  li t1, -1
  li t0, 1048575
  and a2, a2, t1
  and a3, a3, t0
  sub t5, t2, a1
  sltiu t0, t5, 1
  beq t0, zero, .L__truncdfsf2_b4
.L__truncdfsf2_b1:
  li t2, 0
  sub t5, a2, t2
  sltu t1, zero, t5
  sub t5, a3, t2
  sltu t0, zero, t5
  or t0, t1, t0
  beq t0, zero, .L__truncdfsf2_sel_else1
  li t1, 4194304
  j .L__truncdfsf2_sel_end2
.L__truncdfsf2_sel_else1:
  li t1, 0
.L__truncdfsf2_sel_end2:
  li t0, 2139095040
  or t1, t1, t0
  sw t1, 0(t3)
  sub t5, a0, t2
  sltu t0, zero, t5
  beq t0, zero, .L__truncdfsf2_b3
.L__truncdfsf2_b2:
  li t0, -2147483648
  or t0, t1, t0
  sw t0, 0(t3)
.L__truncdfsf2_b3:
  lw t0, 0(t3)
  addi a0, t0, 0
  lw s9, 52(sp)
  lw s8, 48(sp)
  lw s7, 44(sp)
  lw s6, 40(sp)
  lw s5, 36(sp)
  lw s4, 32(sp)
  lw s3, 28(sp)
  lw s2, 24(sp)
  lw s1, 20(sp)
  lw s0, 16(sp)
  lw ra, 12(sp)
  addi sp, sp, 64
  ret
.L__truncdfsf2_b4:
  li t0, 0
  sub t5, t2, t0
  sltiu t0, t5, 1
  beq t0, zero, .L__truncdfsf2_b6
.L__truncdfsf2_b5:
  li t0, 0
  sub t5, a0, t0
  sltu t0, zero, t5
  beq t0, zero, .L__truncdfsf2_sel_else3
  li t0, -2147483648
  j .L__truncdfsf2_sel_end4
.L__truncdfsf2_sel_else3:
  li t0, 0
.L__truncdfsf2_sel_end4:
  sw t0, 0(t3)
  lw t0, 0(t3)
  addi a0, t0, 0
  lw s9, 52(sp)
  lw s8, 48(sp)
  lw s7, 44(sp)
  lw s6, 40(sp)
  lw s5, 36(sp)
  lw s4, 32(sp)
  lw s3, 28(sp)
  lw s2, 24(sp)
  lw s1, 20(sp)
  lw s0, 16(sp)
  lw ra, 12(sp)
  addi sp, sp, 64
  ret
.L__truncdfsf2_b6:
  addi a1, t2, -1023
  li t1, 0
  li t0, 1048576
  or a2, a2, t1
  or a7, a3, t0
  li t0, 127
  slt t0, t0, a1
  beq t0, zero, .L__truncdfsf2_b10
.L__truncdfsf2_b7:
  li t0, 2139095040
  sw t0, 0(t3)
  li t0, 0
  sub t5, a0, t0
  sltu t0, zero, t5
  beq t0, zero, .L__truncdfsf2_b9
.L__truncdfsf2_b8:
  li t0, -8388608
  sw t0, 0(t3)
.L__truncdfsf2_b9:
  lw t0, 0(t3)
  addi a0, t0, 0
  lw s9, 52(sp)
  lw s8, 48(sp)
  lw s7, 44(sp)
  lw s6, 40(sp)
  lw s5, 36(sp)
  lw s4, 32(sp)
  lw s3, 28(sp)
  lw s2, 24(sp)
  lw s1, 20(sp)
  lw s0, 16(sp)
  lw ra, 12(sp)
  addi sp, sp, 64
  ret
.L__truncdfsf2_b10:
  li t0, -126
  slt t0, a1, t0
  beq t0, zero, .L__truncdfsf2_b21
.L__truncdfsf2_b11:
  addi t1, a1, 97
  li t0, 0
  sub s0, t0, t1
  li t0, 64
  slt t0, s0, t0
  xori t0, t0, 1
  beq t0, zero, .L__truncdfsf2_b13
.L__truncdfsf2_b12:
  li t0, 0
  sub t5, a0, t0
  sltu t0, zero, t5
  beq t0, zero, .L__truncdfsf2_sel_else5
  li t0, -2147483648
  j .L__truncdfsf2_sel_end6
.L__truncdfsf2_sel_else5:
  li t0, 0
.L__truncdfsf2_sel_end6:
  sw t0, 0(t3)
  lw t0, 0(t3)
  addi a0, t0, 0
  lw s9, 52(sp)
  lw s8, 48(sp)
  lw s7, 44(sp)
  lw s6, 40(sp)
  lw s5, 36(sp)
  lw s4, 32(sp)
  lw s3, 28(sp)
  lw s2, 24(sp)
  lw s1, 20(sp)
  lw s0, 16(sp)
  lw ra, 12(sp)
  addi sp, sp, 64
  ret
.L__truncdfsf2_b13:
  li s5, 1
  li a6, 0
  andi s2, s0, 31
  li a5, 32
  sub t0, a5, s2
  andi s3, t0, 31
  sltu t0, zero, s2
  sub a3, a6, t0
  srli t0, s0, 5
  andi t0, t0, 1
  sub s1, a6, t0
  xori a1, s1, -1
  sll t2, s5, s2
  sll t1, a6, s2
  srl t0, s5, s3
  and t0, t0, a3
  or t0, t1, t0
  and a3, t2, a1
  and t1, t0, a1
  and t0, t2, s1
  or t0, t1, t0
  sub t2, a3, s5
  sltu t1, a3, s5
  sub t0, t0, a6
  sub t0, t0, t1
  and a4, a2, t2
  and s4, a7, t0
  addi t1, s0, -1
  andi s9, t1, 31
  sub t0, a5, s9
  andi s8, t0, 31
  sltu t0, zero, s9
  sub t2, a6, t0
  srli t0, t1, 5
  andi t0, t0, 1
  sub s6, a6, t0
  xori s7, s6, -1
  srl t1, a4, s9
  sll t0, s4, s8
  and t0, t0, t2
  or t0, t1, t0
  srl t2, s4, s9
  and t1, t0, s7
  and t0, t2, s6
  or t1, t1, t0
  and t0, t2, s7
  and s0, t1, s5
  and a5, t0, a6
  sltu t0, zero, s9
  sub a3, a6, t0
  sll t2, s5, s9
  sll t1, a6, s9
  srl t0, s5, s8
  and t0, t0, a3
  or t0, t1, t0
  and a3, t2, s7
  and t1, t0, s7
  and t0, t2, s6
  or t0, t1, t0
  sub t2, a3, s5
  sltu t1, a3, s5
  sub t0, t0, a6
  sub t0, t0, t1
  and a4, a4, t2
  and a3, s4, t0
  sltu t0, zero, s2
  sub t2, a6, t0
  srl t1, a2, s2
  sll t0, a7, s3
  and t0, t0, t2
  or t0, t1, t0
  srl t2, a7, s2
  and t1, t0, a1
  and t0, t2, s1
  or a2, t1, t0
  and a1, t2, a1
  sub t5, s0, a6
  sltu t1, zero, t5
  sub t5, a5, a6
  sltu t0, zero, t5
  or t0, t1, t0
  beq t0, zero, .L__truncdfsf2_b16
.L__truncdfsf2_b14:
  li t0, 0
  sub t5, a4, t0
  sltu t1, zero, t5
  sub t5, a3, t0
  sltu t0, zero, t5
  or t0, t1, t0
  beq t0, zero, .L__truncdfsf2_b20
.L__truncdfsf2_b15:
  li t1, 1
  li t0, 0
  add t2, a2, t1
  sltu t1, t2, a2
  add t0, a1, t0
  add t0, t0, t1
  addi a2, t2, 0
  addi a1, t0, 0
.L__truncdfsf2_b16:
  li t0, 8388608
  li t2, 0
  and t1, a2, t0
  and t0, a1, t2
  sub t5, t1, t2
  sltu t1, zero, t5
  sub t5, t0, t2
  sltu t0, zero, t5
  or t0, t1, t0
  beq t0, zero, .L__truncdfsf2_b19
.L__truncdfsf2_b17:
  slli t1, a0, 31
  li t0, 8388608
  or t1, t1, t0
  li t0, 8388607
  and t0, a2, t0
  or t0, t1, t0
  sw t0, 0(t3)
.L__truncdfsf2_b18:
  lw t0, 0(t3)
  addi a0, t0, 0
  lw s9, 52(sp)
  lw s8, 48(sp)
  lw s7, 44(sp)
  lw s6, 40(sp)
  lw s5, 36(sp)
  lw s4, 32(sp)
  lw s3, 28(sp)
  lw s2, 24(sp)
  lw s1, 20(sp)
  lw s0, 16(sp)
  lw ra, 12(sp)
  addi sp, sp, 64
  ret
.L__truncdfsf2_b19:
  slli t1, a0, 31
  li t0, 8388607
  and t0, a2, t0
  or t0, t1, t0
  sw t0, 0(t3)
  j .L__truncdfsf2_b18
.L__truncdfsf2_b20:
  li t0, 1
  li t2, 0
  and t1, a2, t0
  and t0, a1, t2
  sub t5, t1, t2
  sltu t1, zero, t5
  sub t5, t0, t2
  sltu t0, zero, t5
  or t0, t1, t0
  bne t0, zero, .L__truncdfsf2_b15
  j .L__truncdfsf2_b16
.L__truncdfsf2_b21:
  srli t1, a2, 29
  slli t0, a7, 3
  or a4, t1, t0
  srli a3, a7, 29
  srli t1, a2, 28
  slli t0, a7, 4
  or t1, t1, t0
  srli t2, a7, 28
  li t0, 1
  li a6, 0
  and t1, t1, t0
  and a5, t2, a6
  li t0, 268435455
  and a2, a2, t0
  and t2, a7, a6
  sub t5, t1, a6
  sltu t1, zero, t5
  sub t5, a5, a6
  sltu t0, zero, t5
  or t0, t1, t0
  beq t0, zero, .L__truncdfsf2_b32
.L__truncdfsf2_b22:
  li t0, 0
  sub t5, a2, t0
  sltu t1, zero, t5
  sub t5, t2, t0
  sltu t0, zero, t5
  or t0, t1, t0
  beq t0, zero, .L__truncdfsf2_b31
.L__truncdfsf2_b23:
  li t1, 1
  li t0, 0
  add t2, a4, t1
  sltu t1, t2, a4
  add t0, a3, t0
  add t0, t0, t1
  addi a3, t2, 0
  addi a2, t0, 0
.L__truncdfsf2_b24:
  li t0, 16777216
  li t2, 0
  and t1, a3, t0
  and t0, a2, t2
  sub t5, t1, t2
  sltu t1, zero, t5
  sub t5, t0, t2
  sltu t0, zero, t5
  or t0, t1, t0
  beq t0, zero, .L__truncdfsf2_b34
.L__truncdfsf2_b25:
  srli t1, a3, 1
  slli t0, a2, 31
  or t0, t1, t0
  addi t1, a1, 1
  addi t2, t1, 0
  addi t1, t0, 0
.L__truncdfsf2_b26:
  li t0, 127
  slt t0, t0, t2
  beq t0, zero, .L__truncdfsf2_b30
.L__truncdfsf2_b27:
  li t0, 2139095040
  sw t0, 0(t3)
  li t0, 0
  sub t5, a0, t0
  sltu t0, zero, t5
  beq t0, zero, .L__truncdfsf2_b29
.L__truncdfsf2_b28:
  li t0, -8388608
  sw t0, 0(t3)
.L__truncdfsf2_b29:
  lw t0, 0(t3)
  addi a0, t0, 0
  lw s9, 52(sp)
  lw s8, 48(sp)
  lw s7, 44(sp)
  lw s6, 40(sp)
  lw s5, 36(sp)
  lw s4, 32(sp)
  lw s3, 28(sp)
  lw s2, 24(sp)
  lw s1, 20(sp)
  lw s0, 16(sp)
  lw ra, 12(sp)
  addi sp, sp, 64
  ret
.L__truncdfsf2_b30:
  slli a0, a0, 31
  addi t0, t2, 127
  slli t0, t0, 23
  or t2, a0, t0
  li t0, 8388607
  and t0, t1, t0
  or t0, t2, t0
  sw t0, 0(t3)
  lw t0, 0(t3)
  addi a0, t0, 0
  lw s9, 52(sp)
  lw s8, 48(sp)
  lw s7, 44(sp)
  lw s6, 40(sp)
  lw s5, 36(sp)
  lw s4, 32(sp)
  lw s3, 28(sp)
  lw s2, 24(sp)
  lw s1, 20(sp)
  lw s0, 16(sp)
  lw ra, 12(sp)
  addi sp, sp, 64
  ret
.L__truncdfsf2_b31:
  li t0, 1
  li t2, 0
  and t1, a4, t0
  and t0, a3, t2
  sub t5, t1, t2
  sltu t1, zero, t5
  sub t5, t0, t2
  sltu t0, zero, t5
  or t0, t1, t0
  bne t0, zero, .L__truncdfsf2_b23
  j .L__truncdfsf2_b33
.L__truncdfsf2_b32:
  addi a2, a3, 0
  addi a3, a4, 0
  j .L__truncdfsf2_b24
.L__truncdfsf2_b33:
  addi a2, a3, 0
  addi a3, a4, 0
  j .L__truncdfsf2_b24
.L__truncdfsf2_b34:
  addi t2, a1, 0
  addi t1, a3, 0
  j .L__truncdfsf2_b26
  .size __truncdfsf2, .-__truncdfsf2
  .globl __addsf3
  .type __addsf3, @function
__addsf3:
  addi sp, sp, -16
  sw ra, 0(sp)
  sw s0, 4(sp)
  sw s1, 8(sp)
  sw s2, 12(sp)
  addi t0, a0, 0
  addi s2, a1, 0
.L__addsf3_b0:
  addi a0, t0, 0
  call __extendsfdf2
  addi s1, a0, 0
  addi s0, a1, 0
  addi a0, s2, 0
  call __extendsfdf2
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, s1, 0
  addi a1, s0, 0
  addi a2, t1, 0
  addi a3, t0, 0
  call __adddf3
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  call __truncdfsf2
  addi t0, a0, 0
  addi a0, t0, 0
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __addsf3, .-__addsf3
  .globl __subsf3
  .type __subsf3, @function
__subsf3:
  addi sp, sp, -16
  sw ra, 0(sp)
  sw s0, 4(sp)
  sw s1, 8(sp)
  sw s2, 12(sp)
  addi t0, a0, 0
  addi s2, a1, 0
.L__subsf3_b0:
  addi a0, t0, 0
  call __extendsfdf2
  addi s1, a0, 0
  addi s0, a1, 0
  addi a0, s2, 0
  call __extendsfdf2
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, s1, 0
  addi a1, s0, 0
  addi a2, t1, 0
  addi a3, t0, 0
  call __subdf3
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  call __truncdfsf2
  addi t0, a0, 0
  addi a0, t0, 0
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __subsf3, .-__subsf3
  .globl __mulsf3
  .type __mulsf3, @function
__mulsf3:
  addi sp, sp, -16
  sw ra, 0(sp)
  sw s0, 4(sp)
  sw s1, 8(sp)
  sw s2, 12(sp)
  addi t0, a0, 0
  addi s2, a1, 0
.L__mulsf3_b0:
  addi a0, t0, 0
  call __extendsfdf2
  addi s1, a0, 0
  addi s0, a1, 0
  addi a0, s2, 0
  call __extendsfdf2
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, s1, 0
  addi a1, s0, 0
  addi a2, t1, 0
  addi a3, t0, 0
  call __muldf3
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  call __truncdfsf2
  addi t0, a0, 0
  addi a0, t0, 0
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __mulsf3, .-__mulsf3
  .globl __divsf3
  .type __divsf3, @function
__divsf3:
  addi sp, sp, -16
  sw ra, 0(sp)
  sw s0, 4(sp)
  sw s1, 8(sp)
  sw s2, 12(sp)
  addi t0, a0, 0
  addi s2, a1, 0
.L__divsf3_b0:
  addi a0, t0, 0
  call __extendsfdf2
  addi s1, a0, 0
  addi s0, a1, 0
  addi a0, s2, 0
  call __extendsfdf2
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, s1, 0
  addi a1, s0, 0
  addi a2, t1, 0
  addi a3, t0, 0
  call __divdf3
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  call __truncdfsf2
  addi t0, a0, 0
  addi a0, t0, 0
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __divsf3, .-__divsf3
  .globl __eqsf2
  .type __eqsf2, @function
__eqsf2:
  addi sp, sp, -16
  sw ra, 0(sp)
  sw s0, 4(sp)
  sw s1, 8(sp)
  sw s2, 12(sp)
  addi t0, a0, 0
  addi s2, a1, 0
.L__eqsf2_b0:
  addi a0, t0, 0
  call __extendsfdf2
  addi s1, a0, 0
  addi s0, a1, 0
  addi a0, s2, 0
  call __extendsfdf2
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, s1, 0
  addi a1, s0, 0
  addi a2, t1, 0
  addi a3, t0, 0
  call __eqdf2
  addi t0, a0, 0
  addi a0, t0, 0
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __eqsf2, .-__eqsf2
  .globl __nesf2
  .type __nesf2, @function
__nesf2:
  addi sp, sp, -16
  sw ra, 0(sp)
  sw s0, 4(sp)
  sw s1, 8(sp)
  sw s2, 12(sp)
  addi t0, a0, 0
  addi s2, a1, 0
.L__nesf2_b0:
  addi a0, t0, 0
  call __extendsfdf2
  addi s1, a0, 0
  addi s0, a1, 0
  addi a0, s2, 0
  call __extendsfdf2
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, s1, 0
  addi a1, s0, 0
  addi a2, t1, 0
  addi a3, t0, 0
  call __nedf2
  addi t0, a0, 0
  addi a0, t0, 0
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __nesf2, .-__nesf2
  .globl __ltsf2
  .type __ltsf2, @function
__ltsf2:
  addi sp, sp, -16
  sw ra, 0(sp)
  sw s0, 4(sp)
  sw s1, 8(sp)
  sw s2, 12(sp)
  addi t0, a0, 0
  addi s2, a1, 0
.L__ltsf2_b0:
  addi a0, t0, 0
  call __extendsfdf2
  addi s1, a0, 0
  addi s0, a1, 0
  addi a0, s2, 0
  call __extendsfdf2
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, s1, 0
  addi a1, s0, 0
  addi a2, t1, 0
  addi a3, t0, 0
  call __ltdf2
  addi t0, a0, 0
  addi a0, t0, 0
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __ltsf2, .-__ltsf2
  .globl __lesf2
  .type __lesf2, @function
__lesf2:
  addi sp, sp, -16
  sw ra, 0(sp)
  sw s0, 4(sp)
  sw s1, 8(sp)
  sw s2, 12(sp)
  addi t0, a0, 0
  addi s2, a1, 0
.L__lesf2_b0:
  addi a0, t0, 0
  call __extendsfdf2
  addi s1, a0, 0
  addi s0, a1, 0
  addi a0, s2, 0
  call __extendsfdf2
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, s1, 0
  addi a1, s0, 0
  addi a2, t1, 0
  addi a3, t0, 0
  call __ledf2
  addi t0, a0, 0
  addi a0, t0, 0
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __lesf2, .-__lesf2
  .globl __gtsf2
  .type __gtsf2, @function
__gtsf2:
  addi sp, sp, -16
  sw ra, 0(sp)
  sw s0, 4(sp)
  sw s1, 8(sp)
  sw s2, 12(sp)
  addi t0, a0, 0
  addi s2, a1, 0
.L__gtsf2_b0:
  addi a0, t0, 0
  call __extendsfdf2
  addi s1, a0, 0
  addi s0, a1, 0
  addi a0, s2, 0
  call __extendsfdf2
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, s1, 0
  addi a1, s0, 0
  addi a2, t1, 0
  addi a3, t0, 0
  call __gtdf2
  addi t0, a0, 0
  addi a0, t0, 0
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __gtsf2, .-__gtsf2
  .globl __gesf2
  .type __gesf2, @function
__gesf2:
  addi sp, sp, -16
  sw ra, 0(sp)
  sw s0, 4(sp)
  sw s1, 8(sp)
  sw s2, 12(sp)
  addi t0, a0, 0
  addi s2, a1, 0
.L__gesf2_b0:
  addi a0, t0, 0
  call __extendsfdf2
  addi s1, a0, 0
  addi s0, a1, 0
  addi a0, s2, 0
  call __extendsfdf2
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, s1, 0
  addi a1, s0, 0
  addi a2, t1, 0
  addi a3, t0, 0
  call __gedf2
  addi t0, a0, 0
  addi a0, t0, 0
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __gesf2, .-__gesf2
  .globl __unordsf2
  .type __unordsf2, @function
__unordsf2:
  addi sp, sp, -16
  sw ra, 0(sp)
  sw s0, 4(sp)
  sw s1, 8(sp)
  sw s2, 12(sp)
  addi t0, a0, 0
  addi s2, a1, 0
.L__unordsf2_b0:
  addi a0, t0, 0
  call __extendsfdf2
  addi s1, a0, 0
  addi s0, a1, 0
  addi a0, s2, 0
  call __extendsfdf2
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, s1, 0
  addi a1, s0, 0
  addi a2, t1, 0
  addi a3, t0, 0
  call __unorddf2
  addi t0, a0, 0
  addi a0, t0, 0
  lw s2, 12(sp)
  lw s1, 8(sp)
  lw s0, 4(sp)
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __unordsf2, .-__unordsf2
  .globl __fixsfsi
  .type __fixsfsi, @function
__fixsfsi:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t0, a0, 0
.L__fixsfsi_b0:
  addi a0, t0, 0
  call __extendsfdf2
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  call __fixdfdi
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __fixsfsi, .-__fixsfsi
  .globl __fixsfdi
  .type __fixsfdi, @function
__fixsfdi:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t0, a0, 0
.L__fixsfdi_b0:
  addi a0, t0, 0
  call __extendsfdf2
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  call __fixdfdi
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __fixsfdi, .-__fixsfdi
  .globl __fixunssfsi
  .type __fixunssfsi, @function
__fixunssfsi:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t0, a0, 0
.L__fixunssfsi_b0:
  addi a0, t0, 0
  call __extendsfdf2
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  call __fixunsdfdi
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __fixunssfsi, .-__fixunssfsi
  .globl __fixunssfdi
  .type __fixunssfdi, @function
__fixunssfdi:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t0, a0, 0
.L__fixunssfdi_b0:
  addi a0, t0, 0
  call __extendsfdf2
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  call __fixunsdfdi
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __fixunssfdi, .-__fixunssfdi
  .globl __floatsisf
  .type __floatsisf, @function
__floatsisf:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t1, a0, 0
.L__floatsisf_b0:
  srai t0, t1, 31
  addi a0, t1, 0
  addi a1, t0, 0
  call __floatdidf
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  call __truncdfsf2
  addi t0, a0, 0
  addi a0, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __floatsisf, .-__floatsisf
  .globl __floatdisf
  .type __floatdisf, @function
__floatdisf:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t1, a0, 0
  addi t0, a1, 0
.L__floatdisf_b0:
  addi a0, t1, 0
  addi a1, t0, 0
  call __floatdidf
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  call __truncdfsf2
  addi t0, a0, 0
  addi a0, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __floatdisf, .-__floatdisf
  .globl __floatunsisf
  .type __floatunsisf, @function
__floatunsisf:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t0, a0, 0
.L__floatunsisf_b0:
  addi a0, t0, 0
  call __floatunsidf
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  call __truncdfsf2
  addi t0, a0, 0
  addi a0, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __floatunsisf, .-__floatunsisf
  .globl __floatundisf
  .type __floatundisf, @function
__floatundisf:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t1, a0, 0
  addi t0, a1, 0
.L__floatundisf_b0:
  addi a0, t1, 0
  addi a1, t0, 0
  call __floatunsdfdi
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  call __truncdfsf2
  addi t0, a0, 0
  addi a0, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __floatundisf, .-__floatundisf
  .globl __floatundidf
  .type __floatundidf, @function
__floatundidf:
  addi sp, sp, -16
  sw ra, 0(sp)
  addi t1, a0, 0
  addi t0, a1, 0
.L__floatundidf_b0:
  addi a0, t1, 0
  addi a1, t0, 0
  call __floatunsdfdi
  addi t1, a0, 0
  addi t0, a1, 0
  addi a0, t1, 0
  addi a1, t0, 0
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
  .size __floatundidf, .-__floatundidf
