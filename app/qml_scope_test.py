#!/usr/bin/env python3
"""An id declared inside a QML Component cannot be used outside it: the name
does not exist there and the function using it stops at that line. Nothing
reports this before the app runs, so this test looks for it. The same goes
for an id of another file, and for something a page wants from the app (as
eq.name) that the app's window does not have.

qml_scope_test.py FILE.qml ...
"""
import os
import re
import sys


def blank(m):
    return re.sub(r"[^\n]", " ", m.group(0))


def code(text):
    # comments and strings do not count (line numbers stay)
    return re.sub(r'"(?:\\.|[^"\\\n])*"|\'(?:\\.|[^\'\\\n])*\'|//[^\n]*|/\*.*?\*/', blank, text, flags=re.S)


def line(text, pos):
    return text.count("\n", 0, pos) + 1


def ids(text):
    return set(re.findall(r"(?<![\w.])id:\s*([a-z_]\w*)", text))


def members(text):
    """What a file declares: properties, functions, signals."""
    return set(a or b for a, b in re.findall(r"\bproperty\s+[\w.<>]+\s+(\w+)|\b(?:function|signal)\s+(\w+)", text))


def foreign(text, others):
    """Ids that only other files declare."""
    own = ids(text) | members(text)
    return [(line(text, u.start()), u.group(1)) for u in re.finditer(r"(?<![\w.])([a-z_]\w*)(?=\s*\.)", text)
            if u.group(1) in others and u.group(1) not in own]


def missing(text, window):
    """eq.name that the window does not have."""
    return [(line(text, u.start()), "eq." + u.group(1)) for u in re.finditer(r"(?<![\w.])eq\.(\w+)", text)
            if u.group(1) not in window]


def problems(text):
    text = code(text)
    spans, stack = [], []
    for m in re.finditer(r"[{}]", text):
        if m.group() == "{":
            stack.append((m.start(), bool(re.search(r"\bComponent\s*$", text[:m.start()]))))
        else:
            start, component = stack.pop()
            if component:
                spans.append((start, m.end()))
    res = []
    for m in re.finditer(r"(?<![\w.])id:\s*([a-z_]\w*)", text):
        inside = [s for s in spans if s[0] < m.start() < s[1]]
        if not inside:
            continue
        start, end = min(inside, key=lambda s: s[1] - s[0])
        for u in re.finditer(r"(?<![\w.])%s(?=\s*\.)" % m.group(1), text):
            if not start < u.start() < end:
                res.append((line(text, u.start()), m.group(1)))
    return res


def main():
    assert problems("A { function f() { b.x } c: Component { B { id: b } } }") == [(1, "b")]
    assert problems("A { c: Component { B { id: b; y: b.x } } // b.x\n}") == []
    assert foreign("A { id: a; x: a.y + b.z + c.d; property var c }", {"b", "c"}) == [(1, "b")]
    assert missing("A { x: eq.one; y: eq.two(1); z: seq.no }", members("property int one")) == [(1, "eq.two")]
    texts = {}
    for path in sys.argv[1:]:
        with open(path, encoding="utf-8") as f:
            texts[path] = f.read()
    bad = 0

    def report(path, found, why):
        nonlocal bad
        for n, name in found:
            print("%s:%d: %s %s" % (path, n, name, why))
            bad = 1

    for path, text in texts.items():
        report(path, problems(text), "is declared inside a Component and does not exist here")
        same = {p: code(t) for p, t in texts.items() if p != path and os.path.dirname(p) == os.path.dirname(path)}
        others = {i for t in same.values() for i in ids(t)}
        report(path, foreign(code(text), others), "is declared in another file and does not exist here")
        for p, window in same.items():
            if os.path.basename(p) == "sfeq.qml":
                report(path, missing(code(text), members(window)), "does not exist in sfeq.qml")
    sys.exit(bad)


main()
