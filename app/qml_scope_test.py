#!/usr/bin/env python3
"""An id declared inside a QML Component cannot be used outside it: the name
does not exist there and the function using it stops at that line. Nothing
reports this before the app runs, so this test looks for it.

qml_scope_test.py FILE.qml ...
"""
import re
import sys


def blank(m):
    return re.sub(r"[^\n]", " ", m.group(0))


def problems(text):
    # comments and strings do not count (line numbers stay)
    text = re.sub(r'"(?:\\.|[^"\\\n])*"|\'(?:\\.|[^\'\\\n])*\'|//[^\n]*|/\*.*?\*/', blank, text, flags=re.S)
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
                res.append((text.count("\n", 0, u.start()) + 1, m.group(1)))
    return res


def main():
    assert problems("A { function f() { b.x } c: Component { B { id: b } } }") == [(1, "b")]
    assert problems("A { c: Component { B { id: b; y: b.x } } // b.x\n}") == []
    bad = 0
    for path in sys.argv[1:]:
        with open(path, encoding="utf-8") as f:
            for line, name in problems(f.read()):
                print("%s:%d: %s is declared inside a Component and does not exist here" % (path, line, name))
                bad = 1
    sys.exit(bad)


main()
