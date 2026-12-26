/* Tests for sfeq.so, run in CI on the build machine (not the phone):
 *   - run(), called in PulseAudio's realtime audio thread, does no file
 *     I/O at all: the file functions are wrapped here and every call made
 *     from inside run() counts as an error;
 *   - settings written to the bands file still apply within a moment, a
 *     removed file means bypass, and the call duck still turns the music
 *     down smoothly;
 *   - another output's sound comes in without a click or a burst, and a
 *     Bluetooth equalizer reads its own file from the first sample on;
 *   - cleanup() returns (a helper thread is stopped).
 * Build: gcc -O2 -U_FORTIFY_SOURCE -fPIC -shared -o sfeq_host.so plugin/sfeq.c -lm -lpthread
 *        gcc -O2 -U_FORTIFY_SOURCE -rdynamic -o plugin_test plugin/plugin_test.c -ldl -lm -lpthread
 * Run:   ./plugin_test ./sfeq_host.so */
#define _GNU_SOURCE
#include <dlfcn.h>
#include <fcntl.h>
#include <math.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <sys/types.h>
#include <time.h>
#include <unistd.h>

/* ---- counting the file I/O done inside run() ---- */
static __thread int in_run;
static int io_in_run;
static void note(const char *what) {
    if (in_run) {
        if (io_in_run < 5) fprintf(stderr, "file I/O inside run(): %s\n", what);
        io_in_run++;
    }
}
#define NEXT(name) static __typeof__(name) *real_##name; if (!real_##name) real_##name = (__typeof__(name) *)dlsym(RTLD_NEXT, #name)

int open(const char *p, int flags, ...) {
    va_list ap; va_start(ap, flags); mode_t m = va_arg(ap, mode_t); va_end(ap);
    NEXT(open);
    note("open");
    return real_open(p, flags, m);
}
int open64(const char *p, int flags, ...) {
    va_list ap; va_start(ap, flags); mode_t m = va_arg(ap, mode_t); va_end(ap);
    NEXT(open64);
    note("open64");
    return real_open64(p, flags, m);
}
ssize_t pread(int fd, void *b, size_t n, off_t o) {
    NEXT(pread);
    note("pread");
    return real_pread(fd, b, n, o);
}
ssize_t pread64(int fd, void *b, size_t n, off_t o) {
    NEXT(pread64);
    note("pread64");
    return real_pread64(fd, b, n, o);
}
ssize_t read(int fd, void *b, size_t n) {
    NEXT(read);
    note("read");
    return real_read(fd, b, n);
}
int stat(const char *restrict p, struct stat *restrict s) {
    NEXT(stat);
    note("stat");
    return real_stat(p, s);
}
int fstat(int fd, struct stat *s) {
    NEXT(fstat);
    note("fstat");
    return real_fstat(fd, s);
}
int close(int fd) {
    NEXT(close);
    note("close");
    return real_close(fd);
}

/* ---- a minimal LADSPA host ---- */
typedef float LADSPA_Data;
typedef struct _D {
    unsigned long UniqueID; const char *Label; int Properties;
    const char *Name, *Maker, *Copyright; unsigned long PortCount;
    const int *PortDescriptors; const char *const *PortNames; const void *PortRangeHints;
    void *ImplementationData;
    void *(*instantiate)(const struct _D *, unsigned long);
    void (*connect_port)(void *, unsigned long, LADSPA_Data *);
    void (*activate)(void *);
    void (*run)(void *, unsigned long);
    void (*run_adding)(void *, unsigned long);
    void (*set_run_adding_gain)(void *, LADSPA_Data);
    void (*deactivate)(void *);
    void (*cleanup)(void *);
} D;

#define N 480 /* 10 ms at 48 kHz */
static LADSPA_Data inl[N], inr[N], outl[N], outr[N];
static unsigned long pos;
static const D *d;
static void *h;
static char bands[512];
static int failures;

/* one block of a 1 kHz sine at 0.25, returns the output RMS */
static double block(void) {
    for (int i = 0; i < N; i++, pos++) inl[i] = inr[i] = 0.25f * (float)sin(2 * M_PI * 1000.0 * pos / 48000.0);
    in_run = 1;
    d->run(h, N);
    in_run = 0;
    double s = 0;
    for (int i = 0; i < N; i++) s += outl[i] * outl[i];
    return sqrt(s / N);
}

static void sleep_ms(int ms) { struct timespec t = { 0, ms * 1000000L }; nanosleep(&t, NULL); }

/* runs blocks for up to `ms` (about real time) until ok(rms) holds */
static int until(int ms, int (*ok)(double), double *last) {
    for (int t = 0; t < ms; t += 10) {
        *last = block();
        if (ok(*last)) return 1;
        sleep_ms(10);
    }
    return 0;
}

static void write_bands(const float *v, int n) {
    FILE *f = fopen(bands, "r+b");
    if (!f) f = fopen(bands, "wb");
    if (!f) { perror("bands"); exit(2); }
    fwrite(v, sizeof *v, n, f);
    fclose(f);
}

static const double in_rms = 0.25 / 1.41421356;
static int louder(double r) { return r > in_rms * 2.5; }    /* +12 dB at 1 kHz */
static int quieter(double r) { return r < in_rms * 0.4; }   /* -12 dB at 1 kHz */
static int bypass(double r) { return fabs(r - in_rms) < in_rms * 0.02; }
static int silent(double r) { return r < in_rms * 0.01; }

/* the biggest step from one sample to the next, and the biggest sample,
   while the sound changes: `ms` of blocks */
static void steps(int ms, double *step, double *peak) {
    float last = outl[N - 1];
    *step = *peak = 0;
    for (int t = 0; t < ms; t += 10) {
        block();
        for (int i = 0; i < N; i++) {
            double s = fabs(outl[i] - last);
            if (s > *step) *step = s;
            if (fabs(outl[i]) > *peak) *peak = fabs(outl[i]);
            last = outl[i];
        }
        sleep_ms(10);
    }
}

static const D *label(const D *(*fn)(unsigned long), const char *name) {
    const D *x;
    for (unsigned long i = 0; (x = fn(i)); i++) if (strcmp(x->Label, name) == 0) return x;
    return NULL;
}

static void *start(const D *x) {
    void *i = x->instantiate(x, 48000);
    x->connect_port(i, 0, inl); x->connect_port(i, 1, inr);
    x->connect_port(i, 2, outl); x->connect_port(i, 3, outr);
    if (x->activate) x->activate(i);
    return i;
}

static void check(int ok, const char *what, double rms) {
    printf("%-55s %s (rms %.4f)\n", what, ok ? "ok" : "FAILED", rms);
    if (!ok) failures++;
}

int main(int argc, char **argv) {
    char dir[] = "/tmp/sfeq-test-XXXXXX";
    if (!mkdtemp(dir)) { perror("mkdtemp"); return 2; }
    setenv("HOME", dir, 1);
    char p[512];
    snprintf(p, sizeof p, "%s/.config", dir); mkdir(p, 0755);
    snprintf(p, sizeof p, "%s/.config/sfeq", dir); mkdir(p, 0755);
    snprintf(bands, sizeof bands, "%s/.config/sfeq/bands", dir);

    void *lib = dlopen(argc > 1 ? argv[1] : "./sfeq_host.so", RTLD_NOW);
    if (!lib) { printf("dlopen: %s\n", dlerror()); return 2; }
    const D *(*fn)(unsigned long) = (const D *(*)(unsigned long))dlsym(lib, "ladspa_descriptor");
    if (!fn) { printf("no ladspa_descriptor\n"); return 2; }
    d = fn(0);
    h = d->instantiate(d, 48000);
    d->connect_port(h, 0, inl); d->connect_port(h, 1, inr);
    d->connect_port(h, 2, outl); d->connect_port(h, 3, outr);
    if (d->activate) d->activate(h);
    double r = 0;
    int ok;

    ok = until(300, bypass, &r);
    check(ok, "no settings file: bypass", r);

    float v[18] = { 0 };
    v[0] = 1;           /* enabled */
    v[2 + 5] = 12;      /* 1 kHz band +12 dB */
    write_bands(v, 18);
    ok = until(2000, louder, &r);
    check(ok, "a new file is found and applies (+12 dB at 1 kHz)", r);

    v[2 + 5] = -12;
    write_bands(v, 18);
    ok = until(1000, quieter, &r);
    check(ok, "1 kHz -12 dB applies within a second", r);

    memset(v, 0, sizeof v);
    v[17] = 1;          /* equalizer off, app call: duck fully */
    write_bands(v, 18);
    ok = until(1000, silent, &r);
    check(ok, "call duck turns the music down", r);

    unlink(bands);
    ok = until(2500, bypass, &r);
    check(ok, "removed settings file: bypass", r);

    /* another output: from -12 dB to +12 dB and back. A 1 kHz sine at the
       limiter's ceiling moves at most 0.131 from sample to sample. */
    float w[19] = { 0 };
    w[0] = 1; w[2 + 5] = -12; w[18] = 1;
    write_bands(w, 19);
    until(2500, quieter, &r);
    double step, peak;
    for (int k = 0; k < 6; k++) {
        w[2 + 5] = k % 2 ? -12 : 12;
        w[18] = k % 2 ? 1 : 2;
        w[15] = k % 2;          /* the speaker protection changes with it */
        write_bands(w, 19);
        steps(200, &step, &peak);
        check(step < 0.14 && peak <= 1.0, "another output: no click, no burst (biggest step)", step);
        r = block();
        check(k % 2 ? quieter(r) : louder(r), "another output: its sound is there", r);
    }

    /* a Bluetooth equalizer: its own file, from the first block on */
    void *main_h = h;
    const D *b2 = label(fn, "sfeq_bt2");
    check(b2 != NULL && label(fn, "sfeq_bt8") != NULL && label(fn, "sfeq") == fn(0), "the labels are there", 0);
    char own[600];
    snprintf(own, sizeof own, "%s-bt2", bands);
    char shared[512];
    memcpy(shared, bands, sizeof shared);
    memcpy(bands, own, sizeof bands);
    w[2 + 5] = 12; w[15] = 0; w[18] = 3;
    write_bands(w, 19);
    memcpy(bands, shared, sizeof bands);
    w[2 + 5] = -12; w[18] = 1;
    write_bands(w, 19);
    h = start(b2);
    block();                    /* the filter's own start */
    r = block();
    check(louder(r), "Bluetooth: its own sound from the start", r);
    void *bt_h = h;
    h = main_h;
    until(1000, quieter, &r);
    check(quieter(r), "the phone's output keeps its own at the same time", r);
    h = bt_h;
    unlink(own);
    ok = until(2500, quieter, &r);
    check(ok, "Bluetooth without its file: the shared one", r);
    d->cleanup(bt_h);
    h = main_h;
    unlink(bands);

    check(io_in_run == 0, "no file I/O inside run()", (double)io_in_run);

    d->cleanup(h);
    printf("cleanup returned\n");
    rmdir(p);
    snprintf(p, sizeof p, "%s/.config", dir); rmdir(p);
    rmdir(dir);
    if (failures) { printf("%d check(s) failed\n", failures); return 1; }
    printf("all plugin checks passed\n");
    return 0;
}
