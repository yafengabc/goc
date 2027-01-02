int printf(const char *fmt, ...);
int puts(const char *s);
int putchar(int c);

int main(void) {
    printf("hello %d %s %c %x %u %%\n", -42, "world", 65, 0xdead, 4000000000u);
    puts("line2");
    putchar('Z');
    putchar('\n');
    return 7;
}
