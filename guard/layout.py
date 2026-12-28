#!/usr/bin/env python3
"""Compares what module-sfeq-guard uses of the sound server's private structs.

    layout.py FILE               prints the layout from FILE's debug information
    layout.py FILE FILE...       ends with an error when they are not the same

FILE is an aarch64 ELF file with debug information (the module built with -g,
or the .debug file of Jolla's pulseaudio-debuginfo package), or a text this
program printed before. Needs pyelftools."""
import sys

# every private field and constant the module touches, also through macros
FIELDS = {
    "pa_module": ["core", "argument", "proplist", "userdata", None],
    "pa_core": ["state", "mainloop", "sink_inputs", "default_sink", "hooks", None],
    "pa_sink": ["name", "input_to_master", None],
    "pa_sink_input": ["index", "sink", "state", "moving", None],
    "pa_hook": [None],
    "pa_object": ["_ref", "type_id", "free", "check_type", None],
}
CONSTANTS = ["PA_CORE_RUNNING", "PA_CORE_HOOK_SINK_INPUT_MOVE_START", "PA_CORE_HOOK_SINK_INPUT_UNLINK", "PA_CORE_HOOK_MAX",
             "PA_HOOK_LATE", "PA_HOOK_OK", "PA_NAMEREG_SINK", "PA_UPDATE_REPLACE",
             "PA_SINK_INPUT_INIT", "PA_SINK_INPUT_RUNNING", "PA_SINK_INPUT_CORKED", "PA_SINK_INPUT_UNLINKED"]


def layout(path):
    with open(path, "rb") as f:
        if f.read(4) != b"\x7fELF":
            return open(path, encoding="utf-8").read().split("\n---\n")[-1].strip().splitlines()
    from elftools.elf.elffile import ELFFile
    with open(path, "rb") as f:
        elf = ELFFile(f)
        if elf["e_machine"] != "EM_AARCH64" or not elf.has_dwarf_info():
            sys.exit(path + ": no aarch64 file with debug information")
        found = {}

        def note(key, value):
            if found.setdefault(key, value) != value:
                sys.exit("%s: two answers for %s: %s and %s" % (path, key, found[key], value))

        def name(die):
            return die.attributes["DW_AT_name"].value.decode() if "DW_AT_name" in die.attributes else ""

        def size(die):
            """bytes a field takes, arrays with their number of elements"""
            while True:
                if "DW_AT_byte_size" in die.attributes:
                    return str(die.attributes["DW_AT_byte_size"].value)
                if die.tag == "DW_TAG_pointer_type":
                    return "8"
                base = die.get_DIE_from_attribute("DW_AT_type")
                if die.tag == "DW_TAG_array_type":
                    n = 1
                    for c in die.iter_children():
                        if "DW_AT_count" in c.attributes:
                            n *= c.attributes["DW_AT_count"].value
                        elif "DW_AT_upper_bound" in c.attributes:
                            n *= c.attributes["DW_AT_upper_bound"].value + 1
                    return "%s x %d" % (size(base), n)
                die = base

        for cu in elf.get_dwarf_info().iter_CUs():
            for die in cu.iter_DIEs():
                if die.tag == "DW_TAG_structure_type" and name(die) in FIELDS and "DW_AT_byte_size" in die.attributes:
                    s = name(die)
                    if None in FIELDS[s]:
                        note("%s size" % s, die.attributes["DW_AT_byte_size"].value)
                    for m in die.iter_children():
                        if m.tag == "DW_TAG_member" and name(m) in FIELDS[s]:
                            note("%s.%s" % (s, name(m)), "at %d, size %s" % (
                                m.attributes["DW_AT_data_member_location"].value, size(m.get_DIE_from_attribute("DW_AT_type"))))
                elif die.tag == "DW_TAG_enumerator" and name(die) in CONSTANTS:
                    note(name(die), die.attributes["DW_AT_const_value"].value)
    want = [("%s.%s" % (s, f) if f else "%s size" % s) for s in FIELDS for f in FIELDS[s]] + CONSTANTS
    missing = [k for k in want if k not in found]
    if missing:
        sys.exit("%s: no debug information about %s" % (path, ", ".join(missing)))
    return ["%s: %s" % (k, found[k]) for k in want]


if len(sys.argv) < 2:
    sys.exit(__doc__)
first = layout(sys.argv[1])
if len(sys.argv) == 2:
    print("\n".join(first))
for other in sys.argv[2:]:
    o = layout(other)
    if o != first:
        sys.exit("NOT THE SAME LAYOUT in %s and %s:\n  %s" % (sys.argv[1], other, "\n  ".join("%s | %s" % p for p in zip(first, o) if p[0] != p[1]) or "different length"))
    print("same layout: %s and %s (%d facts)" % (sys.argv[1], other, len(o)))
