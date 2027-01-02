package main

// runtimeAsm is linked with the goc-emitted RV32 assembly and the startup
// stub. It provides weak console helpers (printf/puts/putchar) that write to
// the QEMU virt UART0 at 0x10000000. Being weak, a user-defined symbol of the
// same name wins at link time. printf supports the common subset %d %u %x %s
// %c %% (no width/precision/float) sufficient for output/return-value
// differential tests; unsupported specifiers are emitted literally.
const runtimeAsm = `  .text
  .weak printf
  .weak puts
  .weak putchar

printf:
  addi sp, sp, -32
  sw ra, 28(sp)
  sw s0, 0(sp)
  sw s1, 4(sp)
  sw s2, 8(sp)
  sw s3, 12(sp)
  sw s4, 16(sp)
  sw s5, 20(sp)
  mv s0, a0
  li s1, 1
  li s5, 0x10000000
.Lgoc_printf_loop:
  lbu s2, 0(s0)
  beq s2, zero, .Lgoc_printf_done
  addi s0, s0, 1
  li t0, 37
  beq s2, t0, .Lgoc_printf_spec
  sb s2, 0(s5)
  j .Lgoc_printf_loop
.Lgoc_printf_spec:
  lbu s2, 0(s0)
  beq s2, zero, .Lgoc_printf_done
  addi s0, s0, 1
  li t0, 37
  beq s2, t0, .Lgoc_printf_lit
  li t0, 100
  beq s2, t0, .Lgoc_printf_d
  li t0, 117
  beq s2, t0, .Lgoc_printf_u
  li t0, 120
  beq s2, t0, .Lgoc_printf_x
  li t0, 115
  beq s2, t0, .Lgoc_printf_s
  li t0, 99
  beq s2, t0, .Lgoc_printf_c
  sb s2, 0(s5)
  j .Lgoc_printf_loop
.Lgoc_printf_lit:
  sb s2, 0(s5)
  j .Lgoc_printf_loop
.Lgoc_printf_c:
  jal ra, .Lgoc_printf_arg
  sb a0, 0(s5)
  j .Lgoc_printf_loop
.Lgoc_printf_s:
  jal ra, .Lgoc_printf_arg
  mv t2, a0
.Lgoc_printf_s_loop:
  lbu t0, 0(t2)
  beq t0, zero, .Lgoc_printf_loop
  sb t0, 0(s5)
  addi t2, t2, 1
  j .Lgoc_printf_s_loop
.Lgoc_printf_d:
  jal ra, .Lgoc_printf_arg
  bge a0, zero, .Lgoc_printf_d_pos
  li t0, 45
  sb t0, 0(s5)
  sub a0, zero, a0
.Lgoc_printf_d_pos:
  li a1, 10
  jal ra, .Lgoc_printf_uint
  j .Lgoc_printf_loop
.Lgoc_printf_u:
  jal ra, .Lgoc_printf_arg
  li a1, 10
  jal ra, .Lgoc_printf_uint
  j .Lgoc_printf_loop
.Lgoc_printf_x:
  jal ra, .Lgoc_printf_arg
  li a1, 16
  jal ra, .Lgoc_printf_uint
  j .Lgoc_printf_loop
.Lgoc_printf_done:
  lw s5, 20(sp)
  lw s4, 16(sp)
  lw s3, 12(sp)
  lw s2, 8(sp)
  lw s1, 4(sp)
  lw s0, 0(sp)
  lw ra, 28(sp)
  addi sp, sp, 32
  li a0, 0
  ret

.Lgoc_printf_arg:
  li t0, 1
  beq s1, t0, .Lgoc_arg1
  li t0, 2
  beq s1, t0, .Lgoc_arg2
  li t0, 3
  beq s1, t0, .Lgoc_arg3
  li t0, 4
  beq s1, t0, .Lgoc_arg4
  li t0, 5
  beq s1, t0, .Lgoc_arg5
  li t0, 6
  beq s1, t0, .Lgoc_arg6
  li t0, 7
  beq s1, t0, .Lgoc_arg7
  addi t1, s1, -8
  slli t1, t1, 2
  addi t1, t1, 32
  add t1, sp, t1
  lw a0, 0(t1)
  addi s1, s1, 1
  ret
.Lgoc_arg1:
  mv a0, a1
  addi s1, s1, 1
  ret
.Lgoc_arg2:
  mv a0, a2
  addi s1, s1, 1
  ret
.Lgoc_arg3:
  mv a0, a3
  addi s1, s1, 1
  ret
.Lgoc_arg4:
  mv a0, a4
  addi s1, s1, 1
  ret
.Lgoc_arg5:
  mv a0, a5
  addi s1, s1, 1
  ret
.Lgoc_arg6:
  mv a0, a6
  addi s1, s1, 1
  ret
.Lgoc_arg7:
  mv a0, a7
  addi s1, s1, 1
  ret

.Lgoc_printf_uint:
  addi sp, sp, -32
  addi t0, sp, 32
  li t1, 0
  beq a0, zero, .Lgoc_uint_zero
.Lgoc_uint_loop:
  divu t2, a0, a1
  remu t3, a0, a1
  li t4, 10
  blt t3, t4, .Lgoc_uint_num
  addi t3, t3, 87
  j .Lgoc_uint_store
.Lgoc_uint_num:
  addi t3, t3, 48
.Lgoc_uint_store:
  addi t0, t0, -1
  sb t3, 0(t0)
  addi t1, t1, 1
  mv a0, t2
  bne a0, zero, .Lgoc_uint_loop
  j .Lgoc_uint_print
.Lgoc_uint_zero:
  addi t0, t0, -1
  li t3, 48
  sb t3, 0(t0)
  li t1, 1
.Lgoc_uint_print:
  li t5, 0x10000000
.Lgoc_uint_print_loop:
  beq t1, zero, .Lgoc_uint_done
  lbu t3, 0(t0)
  sb t3, 0(t5)
  addi t0, t0, 1
  addi t1, t1, -1
  j .Lgoc_uint_print_loop
.Lgoc_uint_done:
  addi sp, sp, 32
  ret

puts:
  mv t2, a0
  li t5, 0x10000000
.Lgoc_puts_loop:
  lbu t0, 0(t2)
  beq t0, zero, .Lgoc_puts_end
  sb t0, 0(t5)
  addi t2, t2, 1
  j .Lgoc_puts_loop
.Lgoc_puts_end:
  li t0, 10
  sb t0, 0(t5)
  li a0, 0
  ret

putchar:
  andi t0, a0, 255
  li t1, 0x10000000
  sb t0, 0(t1)
  mv a0, t0
  ret
`
