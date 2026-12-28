/* Makes, inside one turn of the sound server's main loop, what
 * module-sfeq-guard has to cope with. Test code, never installed.
 * SPDX-License-Identifier: LGPL-2.1-or-later */
#include <config.h>

#include <string.h>

#include <pulsecore/core-util.h>
#include <pulsecore/core.h>
#include <pulsecore/log.h>
#include <pulsecore/module.h>
#include <pulsecore/namereg.h>
#include <pulsecore/sink-input.h>
#include <pulsecore/sink.h>

PA_MODULE_AUTHOR("Nikola K");
PA_MODULE_DESCRIPTION("test cases for module-sfeq-guard");
PA_MODULE_VERSION(PACKAGE_VERSION);
PA_MODULE_LOAD_ONCE(false);

#define MANY 600

static pa_sink *sink(pa_core *c, const char *name) {
    pa_sink *s = pa_namereg_get(c, name, PA_NAMEREG_SINK);
    if (!s)
        pa_log("no %s", name);
    return s;
}

static unsigned take(pa_core *c, pa_sink *from, pa_sink_input **list) {
    pa_sink_input *i;
    uint32_t idx;
    unsigned n = 0, k, taken = 0;

    PA_IDXSET_FOREACH(i, c->sink_inputs, idx)
        if (i->sink == from && n < MANY)
            list[n++] = i;
    for (k = 0; k < n; k++)
        if (pa_sink_input_start_move(list[k]) >= 0)
            list[taken++] = list[k];
    return taken;
}

int pa__init(pa_module *m) {
    static pa_sink_input *list[MANY];
    pa_core *c = m->core;
    const char *what = m->argument ? m->argument : "";
    pa_sink *a = sink(c, "a"), *b = sink(c, "b"), *f = sink(c, "f");
    unsigned n = 0, k;

    if (pa_streq(what, "left")) /* as the policy leaves them */
        n = take(c, a, list);
    else if (pa_streq(what, "normal")) { /* as in any change of output */
        n = take(c, a, list);
        for (k = 0; k < n; k++)
            pa_assert_se(pa_sink_input_finish_move(list[k], b, false) >= 0);
    } else if (pa_streq(what, "some")) { /* every second one gets an output */
        n = take(c, a, list);
        for (k = 0; k < n; k += 2)
            pa_assert_se(pa_sink_input_finish_move(list[k], b, false) >= 0);
    } else if (pa_streq(what, "output-gone")) {
        n = take(c, b, list);
        pa_module_unload(b->module, true);
    } else if (pa_streq(what, "stream-gone")) {
        n = take(c, a, list);
        pa_sink_input_kill(list[n - 1]);
    } else if (pa_streq(what, "filter")) { /* the filter's own stream too */
        n = take(c, f, list);
        n += take(c, a, list + n);
    } else if (pa_streq(what, "filter-gone")) { /* its output goes, and with it the filter */
        n = take(c, f, list);
        n += take(c, a, list + n);
        pa_module_unload(f->module, true);
    } else if (pa_streq(what, "unload")) { /* the guard itself goes in between */
        pa_module *g;
        uint32_t idx;

        n = take(c, a, list);
        PA_IDXSET_FOREACH(g, c->modules, idx)
            if (pa_streq(g->name, "module-sfeq-guard"))
                break;
        pa_assert_se(g);
        pa_module_unload(g, true);
    } else if (pa_streq(what, "late")) { /* the guard comes when they are off already */
        pa_module *g;

        n = take(c, f, list);
        n += take(c, a, list + n);
        pa_assert_se(pa_module_load(&g, c, "module-sfeq-guard", "rev=1") >= 0);
    } else if (pa_streq(what, "twice")) { /* back and taken again */
        n = take(c, a, list);
        for (k = 0; k < n; k++)
            pa_assert_se(pa_sink_input_finish_move(list[k], b, false) >= 0);
        n = take(c, b, list);
    } else if (pa_startswith(what, "default-gone")) { /* the default output is a filter, all others go */
        bool first = pa_endswith(what, "1");

        /* the filter's streams always before its own: the server cannot do it the other way */
        if (!first)
            n = take(c, b, list);
        n += take(c, f, list + n);
        n += take(c, a, list + n);
        if (first)
            n += take(c, b, list + n);
        pa_module_unload(a->module, true);
        pa_module_unload(b->module, true);
    } else
        return -1;
    pa_log("case %s: %u streams", what, n);
    return 0;
}
