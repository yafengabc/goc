/* External RISC-V GCC companion object for tools/rv32qemu/testdata/abi/main.c. */
long long cmix(int a, long long b, int c) {
    return a * 100 + b + c;
}

double cmixd(int a, double x, int c) {
    return x * a + c;
}

long long cstack(int a0, int a1, int a2, int a3, int a4, int a5, int a6, int a7, int a8, long long x) {
    return a0 + a1 * 2 + a2 * 3 + a3 * 4 + a4 * 5 + a5 * 6 + a6 * 7 + a7 * 8 + a8 + x;
}

#include <stdarg.h>

int cvar(int n, ...) {
    va_list ap;
    int i, r = 0;
    va_start(ap, n);
    for (i = 0; i < n; i++) {
        int k = va_arg(ap, int);
        if (k == 0) r += va_arg(ap, int) * 2;
        else if (k == 1) r += (int)(va_arg(ap, double) * 20.0);
        else if (k == 2) r += (int)(va_arg(ap, long long) & 255);
        else r += (int)(va_arg(ap, double) * 50.0);
    }
    va_end(ap);
    return r;
}

extern long long g_mix(int a, long long b, int c);
extern double g_cmixd(int a, double x, int c);
extern int g_var(int n, ...);

long long call_gmix(void) {
    return g_mix(4, 9876543210LL, 6);
}

double call_gcmixd(void) {
    return g_cmixd(7, 1.25, 3);
}

int call_gvar(void) {
    return g_var(4, 0, 11, 1, 2.5, 2, 0x1122334455667788LL, 3, 4.25);
}
