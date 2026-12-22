/* Standalone test host for sfeq.so: loads the plugin like a LADSPA host,
 * runs a 1 kHz and a 62 Hz sine through it and prints the output RMS.
 * Usage: test_host /path/sfeq.so */
#include <dlfcn.h>
#include <math.h>
#include <stdio.h>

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

static double rms_for(const D *d, void *h, double f, int inplace) {
    static LADSPA_Data inl[4800], inr[4800], outl[4800], outr[4800];
    double s = 0;
    for (int blk = 0; blk < 10; blk++) {
        for (int i = 0; i < 4800; i++) inl[i] = inr[i] = 0.5f * (float)sin(2 * M_PI * f * (blk * 4800 + i) / 48000.0);
        d->connect_port(h, 0, inl); d->connect_port(h, 1, inr);
        d->connect_port(h, 2, inplace ? inl : outl); d->connect_port(h, 3, inplace ? inr : outr);
        d->run(h, 4800);
        if (blk >= 5) for (int i = 0; i < 4800; i++) { double v = inplace ? inl[i] : outl[i]; s += v * v; }
    }
    return sqrt(s / (5 * 4800));
}

int main(int argc, char **argv) {
    void *lib = dlopen(argc > 1 ? argv[1] : "./sfeq.so", RTLD_NOW);
    if (!lib) { printf("dlopen: %s\n", dlerror()); return 1; }
    const D *(*fn)(unsigned long) = (const D *(*)(unsigned long))dlsym(lib, "ladspa_descriptor");
    if (!fn) { printf("no ladspa_descriptor\n"); return 1; }
    const D *d = fn(0);
    printf("label %s ports %lu\n", d->Label, d->PortCount);
    void *h = d->instantiate(d, 48000);
    if (d->activate) d->activate(h);
    printf("1k rms %.4f  62Hz rms %.4f  (inplace 1k %.4f)\n", rms_for(d, h, 1000, 0), rms_for(d, h, 62, 0), rms_for(d, h, 1000, 1));
    if (d->deactivate) d->deactivate(h);
    d->cleanup(h);
    return 0;
}
