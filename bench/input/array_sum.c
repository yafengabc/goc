#ifndef REPEAT
#define REPEAT 800000
#endif

volatile int input_n = 257;
int data[512];

int bench_main(void) {
    int n;
    int i;
    int s;
    n = input_n;
    if (n > 512) n = 512;
    i = 0;
    while (i < n) {
        data[i] = (i * 37 + 11) & 255;
        i = i + 1;
    }
    s = 0;
    i = 0;
    while (i < n) {
        s = s + data[i] * (i & 7);
        i = i + 1;
    }
    return s;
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

