/* module-sfeq-guard: puts back a stream that a failed change of output left
 * without one.
 *
 * Copyright (c) 2026 Nikola K
 * SPDX-License-Identifier: LGPL-2.1-or-later
 *
 * This module is free software; you can redistribute it and/or modify it
 * under the terms of the GNU Lesser General Public License as published by
 * the Free Software Foundation; either version 2.1 of the License, or (at
 * your option) any later version. It is distributed WITHOUT ANY WARRANTY;
 * without even the implied warranty of MERCHANTABILITY or FITNESS FOR A
 * PARTICULAR PURPOSE. See guard/COPYING for the whole text.
 *
 * Before a change of route the audio policy takes every music stream off its
 * output, and puts them on the new one in the same call. When the new route
 * has no output, as with Bluetooth headphones whose music profile fails to
 * start, the streams stay without one, and the sound server ends as soon as
 * anything asks such a stream for its latency.
 *
 * This module notes where each stream comes from when it is taken off. In the
 * next turn of the main loop, when every normal move is long finished, it
 * looks again: a stream that has an output is left alone, one that still has
 * none goes back to where it was, or, when that is gone, where the server puts
 * the streams of an output that disappears. That is also where a stream goes
 * that had no output already when this module was loaded.
 *
 * It uses the server's private structs, so it is only loaded into the very
 * build of the server whose layout was compared (guard/layout.py). */
#ifdef HAVE_CONFIG_H
#include <config.h>
#endif

#include <pulse/mainloop-api.h>
#include <pulse/proplist.h>
#include <pulse/xmalloc.h>
#include <pulsecore/core-util.h>
#include <pulsecore/core.h>
#include <pulsecore/hashmap.h>
#include <pulsecore/idxset.h>
#include <pulsecore/log.h>
#include <pulsecore/modargs.h>
#include <pulsecore/module.h>
#include <pulsecore/namereg.h>
#include <pulsecore/sink-input.h>
#include <pulsecore/sink.h>

PA_MODULE_AUTHOR("Nikola K");
PA_MODULE_DESCRIPTION("Equalizer: puts streams back that a failed change of output left without one");
PA_MODULE_VERSION(PACKAGE_VERSION);
PA_MODULE_LOAD_ONCE(true);
PA_MODULE_USAGE("rev=<which build of this module it is>");

static const char *const valid_modargs[] = { "rev", NULL };

#define PROP_RESCUED "sfeq.guard.rescued"

/* no filter is that many outputs deep, and no turn of the loop needs more */
#define MAX_DEPTH 8
#define MAX_STREAMS 1024

struct from {
    uint32_t index; /* of the stream */
    char *sink;     /* the output it was taken off, NULL: not known */
};

struct userdata {
    pa_module *module;
    pa_hook_slot *start_slot, *unlink_slot;
    pa_defer_event *defer;
    pa_hashmap *from; /* stream index -> struct from */
    unsigned rescued;
};

static void from_free(void *p) {
    struct from *f = p;

    pa_xfree(f->sink);
    pa_xfree(f);
}

static void defer_cb(pa_mainloop_api *a, pa_defer_event *e, void *userdata);

/* The newest of these events runs first, and it has to run before those of the
 * clients: what they ask for next may be about such a stream. */
static void look_first(struct userdata *u) {
    pa_mainloop_api *a = u->module->core->mainloop;

    a->defer_free(u->defer);
    u->defer = a->defer_new(a, defer_cb, u);
}

static void note(struct userdata *u, pa_sink_input *i) {
    struct from *f;

    if (pa_hashmap_isempty(u->from))
        look_first(u);
    pa_hashmap_remove_and_free(u->from, PA_UINT32_TO_PTR(i->index));
    f = pa_xnew(struct from, 1);
    f->index = i->index;
    f->sink = i->sink ? pa_xstrdup(i->sink->name) : NULL;
    pa_hashmap_put(u->from, PA_UINT32_TO_PTR(f->index), f);
}

static pa_hook_result_t start_cb(pa_core *c, pa_sink_input *i, void *userdata) {
    if (i->sink)
        note(userdata, i);
    return PA_HOOK_OK;
}

static pa_hook_result_t unlink_cb(pa_core *c, pa_sink_input *i, void *userdata) {
    struct userdata *u = userdata;

    pa_hashmap_remove_and_free(u->from, PA_UINT32_TO_PTR(i->index));
    return PA_HOOK_OK;
}

static void rescue(struct userdata *u, struct from *f, unsigned depth);

/* An output of a filter (an equalizer, an echo canceller) has nothing behind
 * it while the filter's own stream has no output itself: nothing may be put
 * there. If that stream waits here too, it goes first. */
static bool ready(struct userdata *u, const char *name, unsigned depth) {
    pa_core *c = u->module->core;
    pa_sink *s;
    unsigned n;

    for (n = 0; n < MAX_DEPTH; n++) {
        pa_sink_input *own = NULL;
        struct from *f;
        unsigned k;

        if (!(s = pa_namereg_get(c, name, PA_NAMEREG_SINK)))
            return false;
        for (k = 0; k < MAX_DEPTH && s && s->input_to_master; k++) {
            own = s->input_to_master;
            s = own->sink;
        }
        if (k == MAX_DEPTH)
            return false;
        if (s)
            return true;
        if (depth == 0 || !(f = pa_hashmap_remove(u->from, PA_UINT32_TO_PTR(own->index))))
            return false;
        rescue(u, f, depth - 1); /* anything may have changed: from the start */
    }
    return false;
}

/* Takes over f. */
static void rescue(struct userdata *u, struct from *f, unsigned depth) {
    pa_core *c = u->module->core;
    pa_sink_input *i;
    pa_sink *s;
    bool back;

    i = pa_idxset_get_by_index(c->sink_inputs, f->index);
    if (!i || i->sink || !PA_SINK_INPUT_IS_LINKED(i->state))
        goto finish; /* the normal case */

    back = f->sink && ready(u, f->sink, depth);

    /* helping another stream may have ended this one or given it an output */
    i = pa_idxset_get_by_index(c->sink_inputs, f->index);
    if (!i || i->sink || !PA_SINK_INPUT_IS_LINKED(i->state))
        goto finish;

    u->rescued++;
    pa_sink_input_ref(i);
    if (back && (s = pa_namereg_get(c, f->sink, PA_NAMEREG_SINK)) && pa_sink_input_finish_move(i, s, false) >= 0)
        pa_log_warn("Stream %u was left without an output, it is back on %s.", f->index, f->sink);
    else if (PA_SINK_INPUT_IS_LINKED(i->state) && !i->sink) {
        char *name = NULL;
        bool there = false;
        unsigned n;

        /* helping others may end the default output, and its name with it, and
         * then the server has chosen another one */
        for (n = 0; n < MAX_DEPTH && !there && c->default_sink && !(name && pa_streq(name, c->default_sink->name)); n++) {
            pa_xfree(name);
            name = pa_xstrdup(c->default_sink->name);
            there = ready(u, name, depth);
        }

        if (there && PA_SINK_INPUT_IS_LINKED(i->state) && !i->sink) {
            pa_log_warn("Stream %u was left without an output and %s is gone, it goes where the server puts it.", f->index, f->sink ? f->sink : "its own");
            pa_sink_input_fail_move(i);
        } else if (PA_SINK_INPUT_IS_LINKED(i->state) && !i->sink) {
            pa_log_warn("Stream %u was left without an output and there is none for it: ending it.", f->index);
            if (i->moving) /* a filter lets go of its output's queue, which may be gone */
                i->moving(i, NULL);
            pa_sink_input_kill(i);
        }
        pa_xfree(name);
    }
    pa_sink_input_unref(i);

finish:
    from_free(f);
}

static void look(struct userdata *u) {
    unsigned before = u->rescued, n;
    struct from *f;

    /* putting one back runs hooks that change the map: always take the first */
    for (n = 0; n < MAX_STREAMS && (f = pa_hashmap_steal_first(u->from)); n++)
        rescue(u, f, MAX_DEPTH);

    if (u->rescued != before) {
        pa_proplist *p = pa_proplist_new();

        pa_proplist_setf(p, PROP_RESCUED, "%u", u->rescued);
        pa_module_update_proplist(u->module, PA_UPDATE_REPLACE, p);
        pa_proplist_free(p);
    }
}

static void defer_cb(pa_mainloop_api *a, pa_defer_event *e, void *userdata) {
    struct userdata *u = userdata;

    a->defer_enable(e, 0);
    look(u); /* what is taken off meanwhile may have made another event of it */
    if (!pa_hashmap_isempty(u->from))
        a->defer_enable(u->defer, 1);
}

int pa__init(pa_module *m) {
    struct userdata *u;
    pa_modargs *ma;
    pa_sink_input *i;
    uint32_t idx;

    pa_assert(m);

    if (!(ma = pa_modargs_new(m->argument, valid_modargs))) {
        pa_log("Failed to parse module arguments.");
        return -1;
    }
    pa_modargs_free(ma);

    m->userdata = u = pa_xnew0(struct userdata, 1);
    u->module = m;
    u->from = pa_hashmap_new_full(pa_idxset_trivial_hash_func, pa_idxset_trivial_compare_func, NULL, from_free);
    u->defer = m->core->mainloop->defer_new(m->core->mainloop, defer_cb, u);
    m->core->mainloop->defer_enable(u->defer, 0);
    u->start_slot = pa_hook_connect(&m->core->hooks[PA_CORE_HOOK_SINK_INPUT_MOVE_START], PA_HOOK_LATE, (pa_hook_cb_t) start_cb, u);
    u->unlink_slot = pa_hook_connect(&m->core->hooks[PA_CORE_HOOK_SINK_INPUT_UNLINK], PA_HOOK_LATE, (pa_hook_cb_t) unlink_cb, u);
    pa_proplist_sets(m->proplist, PROP_RESCUED, "0");
    PA_IDXSET_FOREACH(i, m->core->sink_inputs, idx)
        if (!i->sink && PA_SINK_INPUT_IS_LINKED(i->state))
            note(u, i);
    return 0;
}

void pa__done(pa_module *m) {
    struct userdata *u;

    pa_assert(m);

    if (!(u = m->userdata))
        return;

    /* what was just taken off is still looked after */
    if (m->core->state == PA_CORE_RUNNING)
        look(u);

    if (u->start_slot)
        pa_hook_slot_free(u->start_slot);
    if (u->unlink_slot)
        pa_hook_slot_free(u->unlink_slot);
    if (u->defer)
        m->core->mainloop->defer_free(u->defer);
    if (u->from)
        pa_hashmap_free(u->from);
    pa_xfree(u);
    m->userdata = NULL;
}
