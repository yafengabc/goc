#ifndef REPEAT
#define REPEAT 40000
#endif

volatile int input_n = 18;

int fib(int n) {
    if (n < 2) return n;
    return fib(n - 1) + fib(n - 2);
}

int bench_main(void) {
    return fib(input_n);
}

#ifdef SCALED
int main(void) {
    int acc;
    int i;
    acc = 0;
    i = 0;
    while (i < REPEAT) {
        acc = acc + bench_main();
        i = i + 1;
    }
    return acc;
}
#else
int main(void) { return bench_main(); }
#endif

