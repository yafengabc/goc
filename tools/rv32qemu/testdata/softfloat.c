double f(double a, double b) { return a * b + a / b - b; }
float g(float a, float b) { return a * b + a / b - b; }
int main(void) {
    double x;
    float y;
    int r;
    x = f(3.5, 1.25);
    y = g(2.5f, 0.5f);
    r = (int)(x * 100.0);
    r = r + (int)(y * 10.0f);
    if (x > 3.8) r += 1000;
    if (y < 4.0f) r += 2000;
    return r;
}
