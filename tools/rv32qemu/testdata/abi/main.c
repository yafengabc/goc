/* Cross-object RV32 ILP32 psABI fixture: this file is compiled by goc while
 * helper.c is compiled by the external RISC-V cross compiler. Both directions
 * exercise fixed long long/double parameters at odd register positions, a
 * stack-aligned long long after a 32-bit stack word, and variadic arguments
 * containing int/double/long long values. Expected return value: 2801. */
extern long long cmix(int a, long long b, int c);
extern double cmixd(int a, double x, int c);
extern long long cstack(int a0, int a1, int a2, int a3, int a4, int a5, int a6, int a7, int a8, long long x);
extern int cvar(int n, ...);
extern long long call_gmix(void);
extern double call_gcmixd(void);
extern int call_gvar(void);

#include <stdarg.h>

long long g_mix(int a, long long b, int c) {
    if (a < 0) return g_mix(-a, b, c);
    return a * 10 + b * 2 + c;
}

double g_cmixd(int a, double x, int c) {
    if (a < 0) return g_cmixd(-a, x, c);
    return x * 2.0 + a - c;
}

int g_var(int n, ...) {
    va_list ap;
    int i, r = 0;
    va_start(ap, n);
    for (i = 0; i < n; i++) {
        int k = va_arg(ap, int);
        if (k == 0) r += va_arg(ap, int) * 3;
        else if (k == 1) r += (int)(va_arg(ap, double) * 10.0);
        else if (k == 2) r += (int)(va_arg(ap, long long) & 255);
        else r += (int)(va_arg(ap, double) * 100.0);
    }
    va_end(ap);
    return r;
}

int main(void) {
    int r;
    r = (int)cmix(5, 12345678901LL, 7) % 1000;
    r += (int)(cmixd(3, 2.5, 4) * 100.0);
    r += (int)cstack(1, 2, 3, 4, 5, 6, 7, 8, 9, 1234567890123LL) % 1000;
    r += cvar(4, 0, 11, 1, 2.5, 2, 0x1122334455667788LL, 3, 4.25);
    r += (int)call_gmix() % 1000;
    r += (int)(call_gcmixd() * 100.0);
    r += call_gvar();
    r += (int)g_mix(1, 2LL, 3) % 100;
    r += (int)(g_cmixd(2, 1.5, 1) * 10.0);
    r += g_var(1, 0, 5);
    return r;
}
