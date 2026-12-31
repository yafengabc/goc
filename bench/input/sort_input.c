#ifndef REPEAT
#define REPEAT 300000
#endif

volatile int input_seed = 37;
int arr[64];

int bench_main(void) {
    int n;
    int seed;
    int i;
    int j;
    int key;
    int sum;
    n = 64;
    seed = input_seed;
    i = 0;
    while (i < n) {
        arr[i] = ((i + 1) * seed + 11) % 101;
        i = i + 1;
    }
    i = 1;
    while (i < n) {
        key = arr[i];
        j = i - 1;
        while (j >= 0 && arr[j] > key) {
            arr[j + 1] = arr[j];
            j = j - 1;
        }
        arr[j + 1] = key;
        i = i + 1;
    }
    sum = 0;
    i = 0;
    while (i < n) {
        sum = sum + (i + 1) * arr[i];
        i = i + 1;
    }
    return sum;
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

