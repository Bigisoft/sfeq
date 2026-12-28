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
 *   [16] on Bluetooth (0/1): Bluetooth protection on (optional: a file of
 *        16 values, written by an older service, means off)
 *   [17] call duck 0..1: how far the music is turned down during an app
 *        call (0 = not at all, 1 = silent; optional, missing means 0). The
 *        level changes smoothly over about 30 ms, after everything else, in
 *        bypass too, so it can only ever make the music quieter.
 *   [18] output: a number for the output these values belong to (optional).
 *        When it changes the whole sound is another one: the plugin fades
 *        out, takes the values over and fades in (20 ms in all), so nothing
 *        clicks. Other changes apply at once, as while a slider is dragged.
 * Every output has its own sound. The phone's own (speaker, wired) is in
 * "bands"; each equalizer on a Bluetooth device is loaded with a label of
 * its own, sfeq_bt1 .. sfeq_bt8, and reads bands-bt1 .. bands-bt8 instead,
 * or "bands" while that file does not exist.
 * The file is kept open and read again 20 times a second (it is not mapped
 * into memory: a file cut short under a mapping would kill the sound service
 * with SIGBUS). A missing or short file means bypass; a file that was
 * replaced by another one is found within a second. The reading is done by
 * a helper thread of each instance, never in run(), which PulseAudio calls
 * in its realtime audio thread: a slow file system must not stall audio.
 * The thread publishes what it read in one of two snapshot buffers and
 * then bumps a generation counter; run() only copies the latest snapshot
 * (and keeps the previous values in the unlikely case the thread wrote
 * twice during that copy). Only if the thread cannot be started does run()
 * read the file itself, as before.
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
 * Bluetooth protection (while a Bluetooth device is the output, unless the
 * user turned it off): the same filter at 35 Hz, below what headphones and
 * most Bluetooth speakers play but where bass boosts push a small speaker's
 * cone too far, and the same -1 dB ceiling.
 */
#include <math.h>
#include <stdlib.h>
#include <string.h>
#include <fcntl.h>
#include <unistd.h>
#include <pthread.h>
#include <signal.h>
#include <stdatomic.h>
#include <time.h>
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
#define V_BTP 16
#define V_DUCK 17
#define V_OUTPUT 18
#define NVALUES 19
#define NSLOTS 8 /* Bluetooth equalizers with a file of their own */
#define NREQUIRED 16 /* values an older service writes */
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
    int btp;              /* Bluetooth protection */
    double ceil;          /* limiter ceiling */
    double duck_to;       /* call level target, linear 0..1 */
    double duck;          /* call level now (follows duck_to smoothly) */
    double duck_k;        /* smoothing per sample */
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
    int swap;             /* change of output: 1 fading out, 2 fading in */
    unsigned long swap_n; /* samples of that fade done */
    int slot;             /* 0: "bands", else bands-bt<slot> */
    int shared;           /* a slot without its file reads "bands" */
    int fd;               /* the settings file, -1 while there is none */
    float vals[NVALUES];  /* what it held at the last read; all zero = bypass */
    unsigned long since_check, since_read; /* fallback without the thread */
    /* the helper thread that reads the file, and what it read */
    int thread_ok;
    pthread_t thread;
    pthread_mutex_t lock;
    pthread_cond_t wake;
    int stop;             /* under lock */
    float snap[2][NVALUES];
    atomic_uint gen;      /* snapshot generation; the newest is snap[gen & 1] */
} eq_t;

static void bands_path(char *out, size_t n, int slot) {
    const char *home = getenv("HOME");
    if (!home || !*home) home = "/home/defaultuser";
    size_t l = strlen(home);
    if (l + 24 >= n) { out[0] = 0; return; }
    memcpy(out, home, l);
    memcpy(out + l, "/.config/sfeq/bands", 20);
    if (slot > 0) {
        memcpy(out + l + 19, "-bt0", 5);
        out[l + 22] = (char)('0' + slot);
    }
}

/* once a second (each time while a slot has to do with the shared file):
   open the settings file if none is open, or again if the path now names
   another file (or none) */
static void check_bands(eq_t *e) {
    char path[256];
    struct stat a, b;
    bands_path(path, sizeof path, e->slot);
    e->shared = e->slot > 0 && path[0] && stat(path, &a) != 0;
    if (e->shared) bands_path(path, sizeof path, 0);
    if (e->fd >= 0) {
        if (path[0] && stat(path, &a) == 0 && fstat(e->fd, &b) == 0
            && a.st_dev == b.st_dev && a.st_ino == b.st_ino) return;
        close(e->fd);
        e->fd = -1;
    }
    if (!path[0]) return;
    /* never wait on a FIFO or a device put in its place */
    int fd = open(path, O_RDONLY | O_CLOEXEC | O_NONBLOCK);
    if (fd < 0) return;
    if (fstat(fd, &b) != 0 || !S_ISREG(b.st_mode)) { close(fd); return; }
    e->fd = fd;
}

/* reads the values into out; all zero (bypass) without a usable file */
static void read_bands(eq_t *e, float *out) {
    float v[NVALUES] = {0};
    if (e->fd >= 0 && pread(e->fd, v, sizeof v, 0) >= (ssize_t)(NREQUIRED * sizeof(float))) {
        for (int i = 0; i < NVALUES; i++) if (!isfinite(v[i])) v[i] = 0.f;
        memcpy(out, v, sizeof v);
    } else {
        memset(out, 0, sizeof v);
    }
}

/* thread side: write the snapshot the reader is not using, then publish */
static void publish(eq_t *e, const float *v) {
    unsigned g = atomic_load_explicit(&e->gen, memory_order_relaxed);
    memcpy(e->snap[(g + 1) & 1], v, sizeof e->snap[0]);
    atomic_store_explicit(&e->gen, g + 1, memory_order_release);
}

/* run() side: copy the newest snapshot into e->vals, no locks, no I/O */
static void take_snapshot(eq_t *e) {
    unsigned g1 = atomic_load_explicit(&e->gen, memory_order_acquire);
    float v[NVALUES];
    memcpy(v, e->snap[g1 & 1], sizeof v);
    atomic_thread_fence(memory_order_acquire);
    unsigned g2 = atomic_load_explicit(&e->gen, memory_order_relaxed);
    if (g2 - g1 < 2) memcpy(e->vals, v, sizeof v); /* else: torn, keep the old values */
}

/* the helper thread: the file check once a second, a read 20 times a
   second, until cleanup() stops it */
static void *reader(void *arg) {
    eq_t *e = arg;
    struct timespec t;
    clock_gettime(CLOCK_MONOTONIC, &t);
    pthread_mutex_lock(&e->lock);
    for (unsigned long n = 1; !e->stop; n++) {
        pthread_mutex_unlock(&e->lock);
        float v[NVALUES];
        if (n % 20 == 0 || e->shared) check_bands(e);
        read_bands(e, v);
        publish(e, v);
        t.tv_nsec += 50000000L;
        if (t.tv_nsec >= 1000000000L) { t.tv_nsec -= 1000000000L; t.tv_sec++; }
        pthread_mutex_lock(&e->lock);
        while (!e->stop && pthread_cond_timedwait(&e->wake, &e->lock, &t) == 0) {}
    }
    pthread_mutex_unlock(&e->lock);
    return NULL;
}

static void start_reader(eq_t *e) {
    pthread_condattr_t ca;
    if (pthread_mutex_init(&e->lock, NULL) != 0) return;
    if (pthread_condattr_init(&ca) != 0) { pthread_mutex_destroy(&e->lock); return; }
    pthread_condattr_setclock(&ca, CLOCK_MONOTONIC);
    int ok = pthread_cond_init(&e->wake, &ca) == 0;
    pthread_condattr_destroy(&ca);
    if (!ok) { pthread_mutex_destroy(&e->lock); return; }
    /* the thread takes no signals: they stay with the sound service */
    sigset_t all, old;
    sigfillset(&all);
    pthread_sigmask(SIG_SETMASK, &all, &old);
    e->thread_ok = pthread_create(&e->thread, NULL, reader, e) == 0;
    pthread_sigmask(SIG_SETMASK, &old, NULL);
    if (!e->thread_ok) {
        pthread_cond_destroy(&e->wake);
        pthread_mutex_destroy(&e->lock);
    }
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
    int spk = v[V_SPK] >= 0.5f;
    int btp = !spk && v[V_BTP] >= 0.5f;
    /* a filter switched in or retuned starts from rest, not from the old
       filter's memory (that would click) */
    if (spk != e->spk || btp != e->btp) memset(e->prot_s, 0, sizeof e->prot_s);
    e->spk = spk;
    e->btp = btp;
    e->ceil = (e->spk || e->btp) ? 0.89 : 1.0;
    double pf = e->spk ? 120.0 : 35.0;
    highpass_q(e, &e->prot[0], pf, 0.5412); /* 4th-order Butterworth */
    highpass_q(e, &e->prot[1], pf, 1.3066);
    /* compressor: more amount = lower threshold, higher ratio, more make-up */
    e->thr_db = -8.0 - 22.0 * e->loud;
    e->ratio = 1.0 + 3.0 * e->loud;
    e->makeup_db = -e->thr_db * (1.0 - 1.0 / e->ratio) * 0.8;
    e->att = exp(-1.0 / (0.005 * e->rate));
    e->rel = exp(-1.0 / (0.200 * e->rate));
    e->active = v[V_EN] >= 0.5f && (e->eq || e->width > 0 || e->bass > 0 || e->loud > 0);
    e->duck_to = 1.0 - clampf(v[V_DUCK], 0.f, 1.f);
    memcpy(e->cur, v, sizeof e->cur);
    e->have = 1;
}

static LADSPA_Handle instantiate(const LADSPA_Descriptor *d, unsigned long rate) {
    eq_t *e = calloc(1, sizeof *e);
    if (!e) return NULL;
    e->slot = d->ImplementationData ? *(const int *)d->ImplementationData : 0;
    e->rate = (double)rate;
    e->gain = 1.0;
    e->duck = e->duck_to = 1.0;
    e->duck_k = 1.0 - exp(-1.0 / (0.010 * e->rate)); /* ~30 ms to settle */
    e->fd = -1;
    /* first read here (not in the audio thread), so audio starts with the
       settings; then the helper thread keeps them current */
    check_bands(e);
    float v[NVALUES];
    read_bands(e, v);
    publish(e, v);
    start_reader(e);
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

static void process(eq_t *e, const LADSPA_Data *inl, const LADSPA_Data *inr, LADSPA_Data *outl, LADSPA_Data *outr, unsigned long n);

static void run(LADSPA_Handle h, unsigned long n) {
    eq_t *e = h;
    if (e->thread_ok) {
        take_snapshot(e);
    } else {
        /* no helper thread: read the file here, as older versions did */
        e->since_check += n;
        e->since_read += n;
        if (e->since_check > (unsigned long)e->rate) { e->since_check = 0; check_bands(e); }
        if (!e->have || e->since_read >= (unsigned long)e->rate / 20) { e->since_read = 0; read_bands(e, e->vals); }
    }
    if (e->have && e->swap != 1 && e->vals[V_OUTPUT] != e->cur[V_OUTPUT]) {
        /* another output's sound: finish the old one softly first */
        e->swap = 1;
        e->swap_n = 0;
    }
    if (!e->have || (e->swap != 1 && memcmp(e->vals, e->cur, sizeof e->cur) != 0)) make_coefs(e, e->vals);

    const LADSPA_Data *inl = e->port[0], *inr = e->port[1];
    LADSPA_Data *outl = e->port[2], *outr = e->port[3];
    if (!inl || !inr || !outl || !outr) return;
    while (n > 0) {
        if (!e->swap) {
            process(e, inl, inr, outl, outr, n);
            return;
        }
        unsigned long len = (unsigned long)(e->rate * (e->swap == 1 ? 0.005 : 0.015)) + 1;
        unsigned long m = len - e->swap_n < n ? len - e->swap_n : n;
        process(e, inl, inr, outl, outr, m);
        for (unsigned long i = 0; i < m; i++) {
            float g = (float)(e->swap_n + i + 1) / (float)len;
            if (e->swap == 1) g = 1.f - g;
            outl[i] *= g;
            outr[i] *= g;
        }
        e->swap_n += m;
        if (e->swap_n >= len) {
            e->swap_n = 0;
            if (e->swap == 1) {
                make_coefs(e, e->vals);
                activate(e); /* the new sound starts from rest */
                e->swap = 2;
            } else {
                e->swap = 0;
            }
        }
        inl += m; inr += m; outl += m; outr += m; n -= m;
    }
}

static void process(eq_t *e, const LADSPA_Data *inl, const LADSPA_Data *inr, LADSPA_Data *outl, LADSPA_Data *outr, unsigned long n) {
    if (!e->active) {
        if (e->duck_to >= 1.0 && e->duck >= 0.9999) {
            e->duck = 1.0;
            if (outl != inl) memcpy(outl, inl, n * sizeof *inl);
            if (outr != inr) memcpy(outr, inr, n * sizeof *inr);
            return;
        }
        for (unsigned long i = 0; i < n; i++) {
            e->duck += (e->duck_to - e->duck) * e->duck_k;
            double il = isfinite(inl[i]) ? inl[i] : 0.0, ir = isfinite(inr[i]) ? inr[i] : 0.0;
            outl[i] = (LADSPA_Data)(il * e->duck);
            outr[i] = (LADSPA_Data)(ir * e->duck);
        }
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
        if (e->spk || e->btp) {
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
        e->duck += (e->duck_to - e->duck) * e->duck_k;
        outl[i] = (LADSPA_Data)(softlimit(l, e->ceil) * e->duck);
        outr[i] = (LADSPA_Data)(softlimit(r, e->ceil) * e->duck);
    }
}

static void cleanup(LADSPA_Handle h) {
    eq_t *e = h;
    if (e->thread_ok) {
        pthread_mutex_lock(&e->lock);
        e->stop = 1;
        pthread_cond_signal(&e->wake);
        pthread_mutex_unlock(&e->lock);
        pthread_join(e->thread, NULL);
        pthread_cond_destroy(&e->wake);
        pthread_mutex_destroy(&e->lock);
    }
    if (e->fd >= 0) close(e->fd);
    free(e);
}

static const LADSPA_PortDescriptor pdesc[4] = {
    LADSPA_PORT_INPUT | LADSPA_PORT_AUDIO, LADSPA_PORT_INPUT | LADSPA_PORT_AUDIO,
    LADSPA_PORT_OUTPUT | LADSPA_PORT_AUDIO, LADSPA_PORT_OUTPUT | LADSPA_PORT_AUDIO,
};
static const char *const pnames[4] = { "Input L", "Input R", "Output L", "Output R" };
static const LADSPA_PortRangeHint phints[4] = { { 0, 0, 0 }, { 0, 0, 0 }, { 0, 0, 0 }, { 0, 0, 0 } };

static const int slots[NSLOTS + 1] = { 0, 1, 2, 3, 4, 5, 6, 7, 8 };

/* the service reads the revision from the sink (device.ladspa.name) to see
   which plugin the sound service has loaded; set by the build */
#ifdef SFEQ_REV
#define SFEQ_NAME "Sailfish equalizer and enhancer, revision " SFEQ_REV
#else
#define SFEQ_NAME "Sailfish equalizer and enhancer"
#endif

/* Properties are left at 0 as before: run() does no I/O now, but the flag
   changes nothing for module-ladspa-sink */
#define DESC(n, label) { \
    .UniqueID = 0x5fe0, .Label = label, .Properties = 0, .Name = SFEQ_NAME, \
    .Maker = "sfeq", .Copyright = "MIT", \
    .PortCount = 4, .PortDescriptors = pdesc, .PortNames = pnames, .PortRangeHints = phints, \
    .ImplementationData = (void *)&slots[n], \
    .instantiate = instantiate, .connect_port = connect_port, .activate = activate, \
    .run = run, .cleanup = cleanup }

static const LADSPA_Descriptor desc[NSLOTS + 1] = {
    DESC(0, "sfeq"),     DESC(1, "sfeq_bt1"), DESC(2, "sfeq_bt2"),
    DESC(3, "sfeq_bt3"), DESC(4, "sfeq_bt4"), DESC(5, "sfeq_bt5"),
    DESC(6, "sfeq_bt6"), DESC(7, "sfeq_bt7"), DESC(8, "sfeq_bt8"),
};

__attribute__((visibility("default")))
const LADSPA_Descriptor *ladspa_descriptor(unsigned long index) {
    return index <= NSLOTS ? &desc[index] : NULL;
}
