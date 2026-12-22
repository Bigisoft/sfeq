/*
 * sfeq: 10-band stereo equalizer plus audio enhancer (bass enhancement,
 * stereo widening, loudness compressor) as a LADSPA plugin, for PulseAudio's
 * module-ladspa-sink on Sailfish OS.
 *
 * The settings are not LADSPA control ports: they are read live from a small
 * shared file, so the settings app can change them without reloading the
 * sink. File: $HOME/.config/sfeq/bands (falls back to
 * /home/defaultuser/.config/sfeq/bands), raw little-endian floats:
 *   [0] enabled (0 or 1)  [1] preamp dB  [2..11] band gains dB
 *   [12] stereo width 0..1  [13] bass enhancement 0..1  [14] loudness 0..1
 *   [15] on speaker (0/1): speaker protection on
 * The writer must update it in place and never truncate it (it is mmapped).
 * A missing or short file means bypass.
 *
 * Chain: preamp -> 10 peaking filters (31 Hz .. 16 kHz, RBJ, Q 1.41)
 *   -> bass enhancement (harmonics of the 40-150 Hz band, so small speakers
 *      suggest bass they cannot play) -> stereo widening (side signal above
 *      200 Hz boosted, bass stays centred) -> compressor with make-up gain
 *   -> soft limiter.
 * Speaker protection (while the loudspeaker is the output and the plugin is
 * active): 4th-order high-pass at 120 Hz after the bass enhancer (the tiny
 * speaker cannot play lower; boosting there only overdrives it), and the
 * limiter ceiling drops from 0 dB to about -1 dB.
 */
#include <math.h>
#include <stdlib.h>
#include <string.h>
#include <fcntl.h>
#include <unistd.h>
#include <sys/mman.h>
#include <sys/stat.h>

/* ---- minimal LADSPA ABI (ladspa.h v1.1) ---- */
typedef float LADSPA_Data;
typedef void *LADSPA_Handle;
typedef int LADSPA_Properties;
typedef int LADSPA_PortDescriptor;
typedef int LADSPA_PortRangeHintDescriptor;
typedef struct { LADSPA_PortRangeHintDescriptor HintDescriptor; LADSPA_Data LowerBound, UpperBound; } LADSPA_PortRangeHint;
typedef struct _LADSPA_Descriptor {
    unsigned long UniqueID;
    const char *Label;
    LADSPA_Properties Properties;
    const char *Name, *Maker, *Copyright;
    unsigned long PortCount;
    const LADSPA_PortDescriptor *PortDescriptors;
    const char *const *PortNames;
    const LADSPA_PortRangeHint *PortRangeHints;
    void *ImplementationData;
    LADSPA_Handle (*instantiate)(const struct _LADSPA_Descriptor *, unsigned long);
    void (*connect_port)(LADSPA_Handle, unsigned long, LADSPA_Data *);
    void (*activate)(LADSPA_Handle);
    void (*run)(LADSPA_Handle, unsigned long);
    void (*run_adding)(LADSPA_Handle, unsigned long);
    void (*set_run_adding_gain)(LADSPA_Handle, LADSPA_Data);
    void (*deactivate)(LADSPA_Handle);
    void (*cleanup)(LADSPA_Handle);
} LADSPA_Descriptor;
#define LADSPA_PORT_INPUT 0x1
#define LADSPA_PORT_OUTPUT 0x2
#define LADSPA_PORT_AUDIO 0x8
#define LADSPA_PROPERTY_HARD_RT_CAPABLE 0x4

#define NBANDS 10
#define V_EN 0
#define V_PRE 1
#define V_BAND 2
#define V_WIDTH 12
#define V_BASS 13
#define V_LOUD 14
#define V_SPK 15
#define NVALUES 16
static const float freqs[NBANDS] = { 31.f, 62.f, 125.f, 250.f, 500.f, 1000.f, 2000.f, 4000.f, 8000.f, 16000.f };

typedef struct { double b0, b1, b2, a1, a2; } coef_t;
typedef struct { double x1, x2, y1, y2; } state_t;

typedef struct {
    LADSPA_Data *port[4]; /* in L, in R, out L, out R */
    double rate;
    float cur[NVALUES];   /* values the coefficients were made from */
    int have;
    int active;           /* anything to do at all */
    int eq;               /* equalizer not flat */
    double pre;           /* preamp, linear */
    double width, bass, loud;
    int spk;              /* speaker protection */
    double ceil;          /* limiter ceiling */
    coef_t prot[2];
    state_t prot_s[2][2];
    coef_t c[NBANDS];
    state_t s[2][NBANDS];
    /* bass enhancement: band-pass the lows, saturate, high-pass the result */
    coef_t bass_lp, bass_hp, harm_hp;
    state_t bass_lp_s, bass_hp_s, harm_hp_s;
    /* widening: high-passed side signal */
    coef_t side_hp;
    state_t side_hp_s;
    /* compressor */
    double env, gain, att, rel, thr_db, ratio, makeup_db;
    float *map;
    size_t maplen;
    unsigned long since;
} eq_t;

static void bands_path(char *out, size_t n) {
    const char *home = getenv("HOME");
    if (!home || !*home) home = "/home/defaultuser";
    size_t l = strlen(home);
    if (l + 20 >= n) { out[0] = 0; return; }
    memcpy(out, home, l);
    memcpy(out + l, "/.config/sfeq/bands", 20);
}

static void try_map(eq_t *e) {
    char path[256];
    struct stat st;
    bands_path(path, sizeof path);
    if (!path[0]) return;
    int fd = open(path, O_RDONLY | O_CLOEXEC);
    if (fd < 0) return;
    if (fstat(fd, &st) == 0 && st.st_size >= (off_t)(NVALUES * sizeof(float))) {
        void *m = mmap(NULL, NVALUES * sizeof(float), PROT_READ, MAP_SHARED, fd, 0);
        if (m != MAP_FAILED) { e->map = m; e->maplen = NVALUES * sizeof(float); }
    }
    close(fd);
}

static float clampf(float v, float lo, float hi) { return v < lo ? lo : (v > hi ? hi : v); }

static double nyq(eq_t *e, double f) { return f > e->rate * 0.45 ? e->rate * 0.45 : f; }

static void peaking(eq_t *e, coef_t *c, double f, double g, double q) {
    double A = pow(10.0, g / 40.0), w = 2.0 * M_PI * nyq(e, f) / e->rate;
    double alpha = sin(w) / (2.0 * q), cw = cos(w), a0 = 1.0 + alpha / A;
    c->b0 = (1.0 + alpha * A) / a0; c->b1 = (-2.0 * cw) / a0; c->b2 = (1.0 - alpha * A) / a0;
    c->a1 = (-2.0 * cw) / a0; c->a2 = (1.0 - alpha / A) / a0;
}

static void lowpass(eq_t *e, coef_t *c, double f) {
    double w = 2.0 * M_PI * nyq(e, f) / e->rate, alpha = sin(w) / (2.0 * 0.7071), cw = cos(w), a0 = 1.0 + alpha;
    c->b0 = (1.0 - cw) / 2.0 / a0; c->b1 = (1.0 - cw) / a0; c->b2 = c->b0;
    c->a1 = -2.0 * cw / a0; c->a2 = (1.0 - alpha) / a0;
}

static void highpass_q(eq_t *e, coef_t *c, double f, double q) {
    double w = 2.0 * M_PI * nyq(e, f) / e->rate, alpha = sin(w) / (2.0 * q), cw = cos(w), a0 = 1.0 + alpha;
    c->b0 = (1.0 + cw) / 2.0 / a0; c->b1 = -(1.0 + cw) / a0; c->b2 = c->b0;
    c->a1 = -2.0 * cw / a0; c->a2 = (1.0 - alpha) / a0;
}

static void highpass(eq_t *e, coef_t *c, double f) { highpass_q(e, c, f, 0.7071); }

static inline double bq(const coef_t *c, state_t *s, double x) {
    double y = c->b0 * x + c->b1 * s->x1 + c->b2 * s->x2 - c->a1 * s->y1 - c->a2 * s->y2;
    s->x2 = s->x1; s->x1 = x; s->y2 = s->y1; s->y1 = y;
    return y;
}

static void make_coefs(eq_t *e, const float *v) {
    int flat = 1;
    for (int b = 0; b < NBANDS; b++) {
        double g = clampf(v[V_BAND + b], -12.f, 12.f);
        if (g != 0.0) flat = 0;
        peaking(e, &e->c[b], freqs[b], g, 1.41);
    }
    float pre = clampf(v[V_PRE], -12.f, 12.f);
    if (pre != 0.f) flat = 0;
    e->pre = pow(10.0, pre / 20.0);
    e->eq = !flat;
    e->width = clampf(v[V_WIDTH], 0.f, 1.f);
    e->bass = clampf(v[V_BASS], 0.f, 1.f);
    e->loud = clampf(v[V_LOUD], 0.f, 1.f);
    lowpass(e, &e->bass_lp, 150.0);
    highpass(e, &e->bass_hp, 40.0);
    highpass(e, &e->harm_hp, 180.0);
    highpass(e, &e->side_hp, 200.0);
    e->spk = v[V_SPK] >= 0.5f;
    e->ceil = e->spk ? 0.89 : 1.0;
    highpass_q(e, &e->prot[0], 120.0, 0.5412); /* 4th-order Butterworth */
    highpass_q(e, &e->prot[1], 120.0, 1.3066);
    /* compressor: more amount = lower threshold, higher ratio, more make-up */
    e->thr_db = -8.0 - 22.0 * e->loud;
    e->ratio = 1.0 + 3.0 * e->loud;
    e->makeup_db = -e->thr_db * (1.0 - 1.0 / e->ratio) * 0.8;
    e->att = exp(-1.0 / (0.005 * e->rate));
    e->rel = exp(-1.0 / (0.200 * e->rate));
    e->active = v[V_EN] >= 0.5f && (e->eq || e->width > 0 || e->bass > 0 || e->loud > 0);
    memcpy(e->cur, v, sizeof e->cur);
    e->have = 1;
}

static LADSPA_Handle instantiate(const LADSPA_Descriptor *d, unsigned long rate) {
    (void)d;
    eq_t *e = calloc(1, sizeof *e);
    if (!e) return NULL;
    e->rate = (double)rate;
    e->gain = 1.0;
    try_map(e);
    return e;
}

static void connect_port(LADSPA_Handle h, unsigned long p, LADSPA_Data *data) {
    if (p < 4) ((eq_t *)h)->port[p] = data;
}

static void activate(LADSPA_Handle h) {
    eq_t *e = h;
    memset(e->s, 0, sizeof e->s);
    memset(&e->bass_lp_s, 0, sizeof e->bass_lp_s);
    memset(&e->bass_hp_s, 0, sizeof e->bass_hp_s);
    memset(&e->harm_hp_s, 0, sizeof e->harm_hp_s);
    memset(&e->side_hp_s, 0, sizeof e->side_hp_s);
    memset(e->prot_s, 0, sizeof e->prot_s);
    e->env = 0; e->gain = 1.0;
}

/* soft limiter: linear up to 90 % of the ceiling, then bends smoothly so the
   output never exceeds the ceiling */
static inline double softlimit(double x, double c) {
    double k = 0.9 * c, r = c - k;
    if (x > k) return k + r * tanh((x - k) / r);
    if (x < -k) return -k - r * tanh((-x - k) / r);
    return x;
}

static void run(LADSPA_Handle h, unsigned long n) {
    eq_t *e = h;
    float v[NVALUES];
    if (!e->map) {
        e->since += n;
        if (e->since > (unsigned long)e->rate) { e->since = 0; try_map(e); } /* retry once a second */
    }
    if (e->map) {
        memcpy(v, e->map, sizeof v);
        for (int i = 0; i < NVALUES; i++) if (!isfinite(v[i])) v[i] = 0.f;
    } else {
        memset(v, 0, sizeof v);
    }
    if (!e->have || memcmp(v, e->cur, sizeof v) != 0) make_coefs(e, v);

    const LADSPA_Data *inl = e->port[0], *inr = e->port[1];
    LADSPA_Data *outl = e->port[2], *outr = e->port[3];
    if (!inl || !inr || !outl || !outr) return;
    if (!e->active) {
        if (outl != inl) memcpy(outl, inl, n * sizeof *inl);
        if (outr != inr) memcpy(outr, inr, n * sizeof *inr);
        return;
    }
    const double makeup = pow(10.0, e->makeup_db / 20.0);
    for (unsigned long i = 0; i < n; i++) {
        /* a NaN or Inf sample from a client would poison the filter states
           and silence everything after it: treat it as silence */
        double il = isfinite(inl[i]) ? inl[i] : 0.0, ir = isfinite(inr[i]) ? inr[i] : 0.0;
        double l = il * e->pre, r = ir * e->pre;
        if (e->eq) {
            for (int b = 0; b < NBANDS; b++) {
                l = bq(&e->c[b], &e->s[0][b], l);
                r = bq(&e->c[b], &e->s[1][b], r);
            }
        }
        if (e->bass > 0) {
            double lows = bq(&e->bass_hp, &e->bass_hp_s, bq(&e->bass_lp, &e->bass_lp_s, 0.5 * (l + r)));
            /* asymmetric saturation makes 2nd and 3rd harmonics */
            double sat = tanh(4.0 * lows) * 0.25 + 0.15 * lows * lows;
            double harm = bq(&e->harm_hp, &e->harm_hp_s, sat);
            double add = 1.6 * e->bass * harm + 0.25 * e->bass * lows; /* harmonics plus a little real bass */
            l += add; r += add;
        }
        if (e->spk) {
            l = bq(&e->prot[1], &e->prot_s[0][1], bq(&e->prot[0], &e->prot_s[0][0], l));
            r = bq(&e->prot[1], &e->prot_s[1][1], bq(&e->prot[0], &e->prot_s[1][0], r));
        }
        if (e->width > 0) {
            double m = 0.5 * (l + r), s = 0.5 * (l - r);
            s += 1.2 * e->width * bq(&e->side_hp, &e->side_hp_s, s);
            double norm = 1.0 / (1.0 + 0.25 * e->width); /* keep the level about the same */
            l = (m + s) * norm; r = (m - s) * norm;
        }
        if (e->loud > 0) {
            double peak = fabs(l) > fabs(r) ? fabs(l) : fabs(r);
            double coef = peak > e->env ? e->att : e->rel;
            e->env = coef * e->env + (1.0 - coef) * peak;
            double lvl = 20.0 * log10(e->env + 1e-9), target = 1.0;
            if (lvl > e->thr_db) target = pow(10.0, ((e->thr_db - lvl) * (1.0 - 1.0 / e->ratio)) / 20.0);
            e->gain += (target - e->gain) * 0.01;
            l *= e->gain * makeup; r *= e->gain * makeup;
        }
        if (!isfinite(l) || !isfinite(r)) {
            /* a filter state went bad anyway: start clean, output silence */
            activate(e);
            l = r = 0.0;
        }
        outl[i] = (LADSPA_Data)softlimit(l, e->ceil);
        outr[i] = (LADSPA_Data)softlimit(r, e->ceil);
    }
}

static void cleanup(LADSPA_Handle h) {
    eq_t *e = h;
    if (e->map) munmap(e->map, e->maplen);
    free(e);
}

static const LADSPA_PortDescriptor pdesc[4] = {
    LADSPA_PORT_INPUT | LADSPA_PORT_AUDIO, LADSPA_PORT_INPUT | LADSPA_PORT_AUDIO,
    LADSPA_PORT_OUTPUT | LADSPA_PORT_AUDIO, LADSPA_PORT_OUTPUT | LADSPA_PORT_AUDIO,
};
static const char *const pnames[4] = { "Input L", "Input R", "Output L", "Output R" };
static const LADSPA_PortRangeHint phints[4] = { { 0, 0, 0 }, { 0, 0, 0 }, { 0, 0, 0 }, { 0, 0, 0 } };

static const LADSPA_Descriptor desc = {
    .UniqueID = 0x5fe0,
    .Label = "sfeq",
    .Properties = LADSPA_PROPERTY_HARD_RT_CAPABLE,
    .Name = "Sailfish equalizer and enhancer",
    .Maker = "sfeq",
    .Copyright = "MIT",
    .PortCount = 4,
    .PortDescriptors = pdesc,
    .PortNames = pnames,
    .PortRangeHints = phints,
    .instantiate = instantiate,
    .connect_port = connect_port,
    .activate = activate,
    .run = run,
    .cleanup = cleanup,
};

__attribute__((visibility("default")))
const LADSPA_Descriptor *ladspa_descriptor(unsigned long index) {
    return index == 0 ? &desc : NULL;
}
