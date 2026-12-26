/*
 * Checks what an update without a restart relies on: with the old plugin
 * still loaded under its path, a new file under another name loads as a
 * second, separate library and reports its own revision, and both process
 * audio side by side. Also shows why the name must differ: opening the old
 * path again returns the old library, whatever the file there is now.
 *
 *   two_revisions_test OLD.so NEW.so STABLE_PATH
 * STABLE_PATH is created here (a link to OLD, then to NEW).
 */
#include <dlfcn.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>

typedef struct D {
    unsigned long id; const char *label; int props; const char *name, *maker, *copyright;
    unsigned long ports; const void *a, *b, *c; void *impl;
    void *(*instantiate)(const struct D *, unsigned long);
    void (*connect_port)(void *, unsigned long, float *);
    void (*activate)(void *);
    void (*run)(void *, unsigned long);
    void (*run_adding)(void *, unsigned long);
    void (*set_gain)(void *, float);
    void (*deactivate)(void *);
    void (*cleanup)(void *);
} D;

static const D *load(const char *p, void **lib) {
    /* RTLD_GLOBAL: the worst case for two libraries with the same symbols */
    *lib = dlopen(p, RTLD_LAZY | RTLD_GLOBAL);
    if (!*lib) { printf("dlopen %s: %s\n", p, dlerror()); return NULL; }
    const D *(*fn)(unsigned long) = (const D *(*)(unsigned long))dlsym(*lib, "ladspa_descriptor");
    return fn ? fn(0) : NULL;
}

static int plays(const D *d) {
    static float in[2][256], out[2][256];
    for (int i = 0; i < 256; i++) in[0][i] = in[1][i] = 0.25f;
    void *h = d->instantiate(d, 48000);
    if (!h) return 0;
    for (int i = 0; i < 2; i++) { d->connect_port(h, i, in[i]); d->connect_port(h, 2 + i, out[i]); }
    if (d->activate) d->activate(h);
    d->run(h, 256);
    int ok = out[0][255] > 0.2f && out[1][255] > 0.2f;
    d->cleanup(h);
    return ok;
}

int main(int argc, char **argv) {
    if (argc != 4) return 2;
    void *l1, *l2, *l3;
    unlink(argv[3]);
    if (symlink(argv[1], argv[3])) { perror("symlink"); return 2; }
    const D *old = load(argv[3], &l1);
    unlink(argv[3]);
    if (symlink(argv[2], argv[3])) { perror("symlink"); return 2; }
    const D *again = load(argv[3], &l2);
    const D *new = load(argv[2], &l3);
    if (!old || !again || !new) return 1;
    printf("old: %s\nsame path after the update: %s\nnew name: %s\n", old->name, again->name, new->name);
    int bad = 0;
    if (!strstr(old->name, "revision 11111111")) { printf("FAIL old revision\n"); bad = 1; }
    if (again != old) printf("note: the same path gave the new library here\n");
    if (l3 == l1 || new == old || !strstr(new->name, "revision 22222222")) { printf("FAIL the new file did not load separately\n"); bad = 1; }
    if (!plays(old) || !plays(new)) { printf("FAIL a plugin does not play\n"); bad = 1; }
    if (!bad) printf("ok   two plugin revisions work side by side\n");
    return bad;
}
