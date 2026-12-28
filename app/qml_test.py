#!/usr/bin/env python3
"""Loads the app with stand-ins for Silica and the service (test/imports) and
uses it: what each page shows, what each control sends, that nothing on the
first page moves, and that it fits the Jolla Phone 2026 without scrolling.

qml_test.py --font LIGHT.ttf --heading EXTRALIGHT.ttf [--shots DIR]

Needs PySide6 and the phone's font: its own from /usr/share/fonts/sail-sans-pro
or Source Sans Pro 2.045, which it is made from and which measures the same.
The sizes of the stand-ins come from a screenshot: the fit is an estimate, good
to about 20 of the 2272 pixels.
"""
import argparse
import json
import os
import sys
import traceback

os.environ.setdefault("QT_QPA_PLATFORM", "offscreen")
os.environ.setdefault("QT_QUICK_BACKEND", "software")
from PySide6.QtCore import QEventLoop, QPoint, QTimer, QUrl, Qt, qInstallMessageHandler
from PySide6.QtGui import QFontDatabase, QGuiApplication, QImage, QPainter, QPen, QColor
from PySide6.QtQml import QQmlComponent, QQmlExpression, qmlContext
from PySide6.QtQuick import QQuickImageProvider, QQuickView
from PySide6.QtTest import QTest

HERE = os.path.dirname(os.path.abspath(__file__))
WIDTH, HEIGHT = 1032, 2272

ap = argparse.ArgumentParser()
ap.add_argument("--font", required=True)
ap.add_argument("--heading", required=True)
ap.add_argument("--shots")
ap.add_argument("--qml", default=os.path.join(HERE, "qml"))
opt = ap.parse_args()

messages = []
qInstallMessageHandler(lambda kind, ctx, text: messages.append(text))
gui = QGuiApplication([])


class Icons(QQuickImageProvider):
    """image://theme/<name>?<colour>: a ring in that colour, an arrow for "right"."""

    def __init__(self):
        super().__init__(QQuickImageProvider.ImageType.Image)

    def requestImage(self, name, size, want):
        n = max(want.width(), 16)
        im = QImage(n, n, QImage.Format.Format_ARGB32)
        im.fill(0)
        p = QPainter(im)
        p.setRenderHint(QPainter.RenderHint.Antialiasing)
        p.setPen(QPen(QColor(name.partition("?")[2] or "white"), max(1, n / 14)))
        if "right" in name:
            p.drawPolyline([QPoint(int(n * .4), int(n * .25)), QPoint(int(n * .65), n // 2), QPoint(int(n * .4), int(n * .75))])
        else:
            p.drawEllipse(n // 5, n // 5, n * 3 // 5, n * 3 // 5)
        p.end()
        return im


def family(path):
    return QFontDatabase.applicationFontFamilies(QFontDatabase.addApplicationFont(path))[0]


def wait(ms):
    loop = QEventLoop()
    QTimer.singleShot(ms, loop.quit)
    loop.exec()


FLAT = {"preamp": 0, "gains": [0] * 10, "preset": "flat", "enhancer": "off", "width": 0, "bass": 0, "loudness": 0}


def out(key, kind, name="", connected=False, **sound):
    return dict(FLAT, key=key, kind=kind, name=name, connected=connected, **sound)


SPK, BUDS = "02:00:00:00:00:01", "02:00:00:00:00:02"
OUTPUTS = [out("speaker", "speaker", connected=True), out("wired", "wired", preset="rock", gains=[4, 3, 2, 0, -1, -1, 1, 2, 3, 4]),
           out(BUDS, "bluetooth", "Test Earbuds", preset="vocal", enhancer="voice", loudness=60, custom=[1] * 10),
           out(SPK, "bluetooth", "Test Speaker")]
STATE = {"output": "speaker", "outputs": OUTPUTS, "enabled": True, "preamp": 0, "gains": [0] * 10, "preset": "flat", "active": True, "speaker": True,
         "bluetooth": False, "enhancer": "off", "width": 0, "bass": 0, "loudness": 0, "callMusicLevel": 60}
LEVELS = [{"id": "sbc", "kbps": 328, "state": ""}, {"id": "sbc_xq_453", "kbps": 453, "state": "maybe"}]
SPEAKER = {"addr": "02:00:00:00:00:01", "name": "Test Speaker", "codecNow": "sbc", "kbps": 328, "level": "sbc",
           "choice": "", "reason": "", "slowRadio": False, "levels": LEVELS}
BT = {"speaker": False, "bluetooth": True, "btDevice": SPEAKER, "output": SPK}


class App:
    """The app as started with this state of the service."""

    def __init__(self, conf=None, up=True, scale=1, light=False, **state):
        messages.clear()
        self.view = v = QQuickView()
        e = v.engine()
        e.addImportPath(os.path.join(HERE, "test", "imports"))
        e.addImageProvider("theme", Icons())
        self.keep = []
        self.bus = self.make("import QtQuick 2.6\nQtObject { property var state; property var conf; property bool up; property string refusal; property var calls: [] }")
        self.bus.setProperty("state", {**STATE, **state})
        self.bus.setProperty("conf", conf or {})
        self.bus.setProperty("up", up)
        e.rootContext().setContextProperty("bus", self.bus)
        self.make("import Sailfish.Silica 1.0\nimport QtQuick 2.6\nItem { Component.onCompleted: { Theme.fontFamily = '%s'; Theme.fontFamilyHeading = '%s'; Theme.textScale = %s; Theme.light = %s } }"
                  % (family(opt.font), family(opt.heading), scale, str(light).lower()))
        self.stack = self.make("import Sailfish.Silica 1.0\nPageStack { }")
        e.rootContext().setContextProperty("pageStack", self.stack)
        v.setColor(QColor("#e9e4da" if light else "#2b2622"))
        v.setResizeMode(QQuickView.ResizeMode.SizeRootObjectToView)
        v.resize(WIDTH, HEIGHT)
        v.setSource(QUrl.fromLocalFile(os.path.join(opt.qml, "sfeq.qml")))
        assert v.rootObject(), [x.toString() for x in v.errors()]
        v.show()
        wait(80)

    def make(self, text):
        c = QQmlComponent(self.view.engine())
        c.setData(text.encode(), QUrl("file:///test.qml"))
        o = c.create()
        assert o, c.errorString()
        self.keep += [c, o]
        return o

    def js(self, text, obj=None):
        obj = obj or self.view.rootObject()
        x = QQmlExpression(qmlContext(obj), obj, text)
        r = x.evaluate()
        assert not x.hasError(), x.error().toString()
        r = r[0] if isinstance(r, tuple) else r
        return r.toVariant() if hasattr(r, "toVariant") else r

    def service(self, **change):
        """The service's state changes and the app looks again."""
        self.bus.setProperty("state", {**self.state(), **change})
        self.js("refreshStatus()")
        wait(30)

    def state(self):
        s = self.bus.property("state")
        return s.toVariant() if hasattr(s, "toVariant") else s

    def calls(self, method):
        c = self.bus.property("calls")
        c = c.toVariant() if hasattr(c, "toVariant") else c
        return [x[1:] for x in c if x[0] == method]

    def sent(self):
        wait(120)
        return json.loads(self.calls("Set")[-1][0])

    @property
    def page(self):
        return self.js("pageStack.currentPage")

    def items(self, root=None):
        for c in (root or self.page).childItems():
            yield c
            yield from self.items(c)

    def item(self, name):
        return next(i for i in self.items() if i.objectName() == name)

    def with_prop(self, prop, value):
        return next(i for i in self.items() if i.property(prop) == value and i.metaObject().indexOfProperty(prop) >= 0)

    def texts(self):
        return [i.property("text") for i in self.items()
                if i.metaObject().indexOfProperty("lineCount") >= 0 and i.isVisible() and i.opacity() > 0]

    def tap(self, item, dx=0.5):
        p = item.mapToScene(item.boundingRect().topLeft())
        q = QPoint(int(p.x() + item.width() * dx), int(p.y() + item.height() / 2))
        assert 0 <= q.x() < WIDTH and 0 <= q.y() < HEIGHT, "not on the screen: %s" % q
        QTest.mouseClick(self.view, Qt.MouseButton.LeftButton, Qt.KeyboardModifier.NoModifier, q)
        wait(40)

    def drag(self, item, a, b):
        p = item.mapToScene(item.boundingRect().topLeft())
        at = lambda d: QPoint(int(p.x() + item.width() * d), int(p.y() + item.height() / 2))
        n = Qt.KeyboardModifier.NoModifier
        QTest.mousePress(self.view, Qt.MouseButton.LeftButton, n, at(a))
        QTest.mouseMove(self.view, at((a + b) / 2))
        QTest.mouseMove(self.view, at(b))
        QTest.mouseRelease(self.view, Qt.MouseButton.LeftButton, n, at(b))
        wait(40)

    def menu(self, text):
        m = self.item("pullDownMenu")
        next(i for i in m.childItems() if i.property("text") == text).clicked.emit()
        wait(40)

    def pop(self):
        self.js("pageStack.pop()")
        wait(40)

    def flick(self):
        return next(i for i in self.items() if i.metaObject().indexOfProperty("contentHeight") >= 0)

    def need(self):
        return self.flick().property("contentHeight")

    def column(self):
        return next(i for i in self.items(self.flick()) if i.metaObject().className().startswith("QQuickColumn"))

    def shot(self, name):
        if opt.shots:
            os.makedirs(opt.shots, exist_ok=True)
            wait(60)
            self.view.grabWindow().scaledToWidth(516, Qt.TransformationMode.SmoothTransformation).save(os.path.join(opt.shots, name + ".png"))

    def clean(self):
        bad = [m for m in messages if ".qml" in m and "deprecated" not in m]
        assert not bad, "\n".join(bad)


# ---- the tests

def test_first_page_fits():
    worst = {}
    for name, kw in {
        "speaker": {},
        "bluetooth": dict(BT, enhancer="music", width=35, bass=40, loudness=30),
        "everything": dict(BT, conf={"/apps/sfupdate/available/sfeq": "9.9.9"}, preset="rock", gains=[12] * 10, compat=True, appCall=True, enhancer="custom",
                           btSilent=[{"name": "Test Headphones"}]),
        "restart": dict(active=False, restart=True), "restart again": dict(active=False, restart=True, soundSteps=1), "note": dict(soundSteps=1, conf={"/apps/sfupdate/available/sfeq": "9.9.9"}), "note two": dict(soundSteps=2),
        "note bluetooth": dict(BT, soundSteps=1, enhancer="custom", gains=[12] * 10), "unsupported": dict(active=False, unsupported=True), "notloaded": dict(active=False),
        "off": dict(enabled=False), "silent": dict(btSilent=[{"addr": BUDS, "name": "Test Headphones"}]), "warning": dict(BT, compat=True), "advice": dict(soundAdvice=True), "service": dict(up=False),
    }.items():
        a = App(**kw)
        worst[name] = a.need()
        a.shot("first-" + name)
        a.clean()
    print("   first page needs %s of %d" % ({k: round(v) for k, v in worst.items()}, HEIGHT))
    assert max(worst.values()) <= HEIGHT - 40, worst      # what the stand-ins may be off


def test_nothing_moves():
    a = App()
    before = [i for i in a.column().childItems() if i.objectName() not in ("updateNotice", "restartNote")]
    places = lambda: [(round(i.y()), round(i.height())) for i in before]
    was = places()

    def look(why):
        assert places() == was, "moved: " + why
    for why, change in [("problem", dict(compat=True)), ("no sound", dict(btSilent=[{"name": "Test"}])), ("sound restart", dict(soundAdvice=True)),
                        ("call", dict(appCall=True)), ("not loaded", dict(active=False)), ("restart", dict(restart=True)), ("note", dict(soundSteps=2))]:
        a.service(**change)
        look(why)
    # a Bluetooth device brings the row for its quality, and moves only what is below
    a.service(**BT)
    n = before.index(a.item("callsRow"))
    assert places()[:n - 1] == was[:n - 1] and a.item("qualityRow").isVisible()
    assert [round(p[0] - q[0]) for p, q in zip(places()[n:], was[n:])] == [round(a.item("qualityRow").height())] * len(was[n:])
    was = places()
    a.service(btDevice=dict(SPEAKER, codecNow="sbc_xq_453", level="sbc_xq_453"))
    look("quality")
    a.js("applyPreset('bass')")
    wait(300)
    assert any("Strong boosts" in t for t in a.texts())
    look("clipping hint")
    for e in ("music", "movie", "voice", "custom", "off"):
        a.js("applyEnhancer('%s')" % e)
        look("enhancer " + e)
    a.js("toggle()")
    look("off")
    a.bus.setProperty("conf", {"/apps/sfupdate/available/sfeq": "9.9.9"})
    wait(30)
    assert any("Version 9.9.9" in t for t in a.texts())
    look("update note")
    a.bus.setProperty("up", False)
    a.js("refreshStatus()")
    look("service gone")
    a.clean()


def test_status_line():
    silent = [{"addr": BUDS, "name": "Test Headphones"}]
    for kw, text, more in [
        ({}, "Playing on Phone speaker", None), (BT, "Playing on Test Speaker", None),
        (dict(speaker=False, output="wired"), "Playing on Wired headphones", None),
        # a service from before the update still runs
        (dict(output=None, outputs=None), "Playing on Phone speaker", None), (dict(BT, output=None, outputs=None), "Playing on Test Speaker", None),
        (dict(up=False), "The equalizer service is not running.", None),
        (dict(compat=True), "Paused on this phone", "The equalizer is paused on this phone: its sound"),
        (dict(active=False, unsupported=True), "Not supported", "This phone is not supported: the equalizer"),
        (dict(active=False, restart=True), "Restart the phone once", "This phone's sound system has to read"),
        (dict(active=False, restart=True, soundSteps=1), "Not loaded yet", "This phone's sound system has to read the equalizer's settings first, and does that only when it starts. Restart the sound;"),
        (dict(active=False), "Not loaded yet", "The equalizer is not loaded yet. If this stays, it starts with the next restart of the phone"),
        (dict(active=False, soundSteps=1), "Not loaded yet", "The equalizer is not loaded yet. If this stays, restart the sound."),
        (dict(btSilent=silent), ": no sound", "Test Headphones is connected, but its music channel does not work: no sound can go to it. Music plays on the phone's speaker instead."),
    ]:
        a = App(**kw)
        s = a.item("statusText")
        assert s.property("text") == text and s.isVisible(), (s.property("text"), text)
        assert s.width() >= s.implicitWidth(), "cut: " + text
        first = a.page
        a.tap(a.item("status"))
        assert (a.page != first) == bool(more), text
        if more:
            assert any(t.startswith(more) for t in a.texts()), a.texts()
            assert text in a.texts() or "Test Headphones" + text in a.texts()
            a.shot("problem-" + text.strip(": ").replace(" ", "-").lower())
        a.clean()
    # with larger text this one is cut: then it has a page too
    a = App(up=False, scale=1.3)
    a.tap(a.item("status"))
    assert "The equalizer service is not running." in a.texts() and "Equalizer" in a.texts()
    a.clean()
    # a long name is cut, not what is wrong with it
    a = App(btSilent=[{"name": "A Very Long Device Name " * 4}])
    s = a.item("statusText")
    assert s.width() >= s.implicitWidth() and s.x() + s.width() <= s.parentItem().width()
    # all problems are on the page, and it closes when they are gone
    a = App(compat=True, btSilent=silent)
    a.tap(a.item("status"))
    assert "Test Headphones: no sound" in a.texts() and "Paused on this phone" in a.texts()
    a.service(compat=False, btSilent=[], outputs=[dict(o, linked=o["key"] == BUDS) for o in OUTPUTS])
    assert a.item("statusText").property("text") == "Playing on Phone speaker"
    a.clean()


def test_never_sends_defaults():
    a = App(up=False, preset="rock", gains=[4, 3, 2, 0, -1, -1, 1, 2, 3, 4])
    a.js("toggle()")
    a.js("applyPreset('bass')")
    a.js("setAppCallMic('headset')")
    wait(200)
    assert a.calls("Set") == [], a.calls("Set")
    a.bus.setProperty("up", True)
    a.js("refreshStatus()")
    wait(200)
    assert a.js("preset") == "rock" and a.js("eqOn") is True and a.calls("Set") == []


def test_rows():
    row = lambda a, n: a.item(n).property("name") + a.item(n).property("value")
    dev = lambda **k: dict(BT, btDevice=dict(SPEAKER, **k))
    testing = [dict(LEVELS[0]), dict(LEVELS[1], state="testing")]
    for kw, want in [
        ({}, "Phone speaker, and 3 more"), (dict(speaker=False, output="wired"), "Wired headphones, and 3 more"),
        (BT, "Test Speaker, and 3 more"), (dev(codecNow="sbc_xq_453", level="sbc_xq_453"), "Test Speaker, and 3 more"),
        (dev(codecNow="sbc_xq_453", level="sbc_xq_453", levels=testing), "Test Speaker, and 3 more"),
        (dict(BT, noBtProtect=True), "Test Speaker, protection off, and 3 more"),
        (dict(BT, btDevice=None), "Test Speaker, and 3 more"),
        (dict(btSilent=[{"name": "Test Headphones"}]), "Test Headphones, no sound"),
        (dict(BT, btSilent=[{"name": "Test Headphones"}]), "Test Speaker, and 3 more"),
        (dict(btSilent=[{"name": ""}]), "A Bluetooth device, no sound"),
        (dict(output=None, outputs=None), "Phone speaker"), (dict(BT, output=None, outputs=None), "Test Speaker"),
    ]:
        assert row(App(**kw), "devicesRow") == want, (row(App(**kw), "devicesRow"), want)
    # a long name is cut, not what comes after it
    long = [dict(o, name="A Very Long Device Name " * 4) for o in OUTPUTS]
    a = App(**dict(BT, outputs=long, noBtProtect=True))
    ends = [i for i in a.items(a.item("devicesRow")) if i.property("text") == ", protection off, and 3 more"]
    assert ends[0].width() >= ends[0].implicitWidth() and ends[0].x() + ends[0].width() < WIDTH
    assert row(App(), "callsRow") == "HD voice off"
    assert row(App(hdVoice=True), "callsRow") == "HD voice on"
    assert row(App(appCall=True), "callsRow") == "Music during call 60%"
    assert row(App(), "fineRow") == "Preamp +0.0 dB"
    assert row(App(preamp=-6), "fineRow") == "Preamp -6.0 dB"


def test_quality_row():
    dev = lambda **k: dict(BT, btDevice=dict(SPEAKER, **k))
    high = dict(codecNow="sbc_xq_453", level="sbc_xq_453", kbps=452)
    testing = [LEVELS[0], dict(LEVELS[1], state="testing")]
    linked = [dict(o, linked=o["key"] == BUDS) for o in OUTPUTS]
    buds = [{"addr": BUDS, "name": "Test Earbuds"}]
    for kw, want, key in [
        ({}, None, None), (dict(speaker=False, output="wired"), None, None),
        (BT, "Standard, 328 kbit/s", SPK), (dev(**high), "High, 452 kbit/s", SPK), (dev(kbps=0), "Standard", SPK),
        (dev(levels=testing, **high), "High, being tested", SPK),
        # what plays is about to change
        (dev(later="sbc_xq_453", level="sbc_xq_453", choice="sbc_xq_453"), "Standard now, High at the next pause", SPK),
        (dev(later="sbc_xq_552", choice="sbc_xq_552", **dict(high, level="sbc_xq_552")), "High now, Highest at the next pause", SPK),
        # connected, but without a level: why, in the words of its page
        (dict(BT, btDevice=None), "Not known yet", SPK), (dict(btSilent=buds), "When its music channel works again", BUDS),
        (dict(outputs=linked), "When music goes to it", BUDS),
        (dict(BT, btSilent=buds), "Standard, 328 kbit/s", SPK),    # the one that plays comes first
        (dict(BT, output=None, outputs=None), "Standard, 328 kbit/s", SPK),
    ]:
        a = App(**kw)
        r = a.item("qualityRow")
        assert r.isVisible() == bool(want), kw
        if not want:
            continue
        assert r.property("title") == "Bluetooth quality" and r.property("value") == want, (r.property("value"), want)
        above = a.item("devicesRow")
        assert r.y() == above.y() + above.height(), "directly under Devices"
        first = a.page
        a.tap(r)
        assert a.page != first and a.page.property("key") == key, (a.page.property("key"), key)
        a.clean()
    # two devices: the row is about the one the Devices row names
    for kw in (dict(BT, btDevice=dict(SPEAKER, addr=BUDS, **high)), dict(BT, btDevice=None, btSilent=buds)):
        a = App(**kw)
        assert a.item("devicesRow").property("name") == "Test Speaker" and a.item("qualityRow").property("value") == "Not known yet"
        a.tap(a.item("qualityRow"))
        assert a.page.property("key") == SPK
        a.clean()
    # one that never had an output: the service has no sound for it yet
    new = "02:00:00:00:00:09"
    a = App(btSilent=[{"addr": new, "name": "New Buds"}])
    a.tap(a.item("qualityRow"))
    a.shot("page-device-new")
    assert a.texts()[0] == "New Buds" and "Its Bluetooth quality can be chosen when its music channel works again." in a.texts(), a.texts()
    assert not any("Speaker protection" in t or t in ("Flat", "Sound enhancer") for t in a.texts()) and shown(a, "restartSound")
    assert not a.with_prop("text", "Bluetooth protection").isVisible()
    a.clean()
    # the old service still answers while the sound restarts
    a = App(**dev(**high))
    a.js("restartingSound = true")
    assert a.item("qualityRow").property("value") == "Not known"
    a.clean()
    # what was true before the service went away is not shown
    a = App(**dev(**high))
    a.shot("first-quality")
    a.bus.setProperty("up", False)
    a.js("refreshStatus()")
    assert a.item("qualityRow").property("value") == "Not known"
    a.tap(a.item("qualityRow"))
    assert not a.with_prop("label", "Bluetooth quality").isVisible()
    assert "Its Bluetooth quality is not known: the equalizer service is not running." in a.texts() and not any("452" in t for t in a.texts())
    a.pop()
    a.bus.setProperty("up", True)
    a.service(btDevice=None, bluetooth=False, speaker=True, output="speaker")
    assert not a.item("qualityRow").isVisible()
    a.clean()


def test_quality_in_view():
    # also where the page has to be scrolled for it
    for scale, kw, name in [(1, BT, None), (2.2, BT, None), (2.2, dict(btSilent=[{"addr": BUDS, "name": "Test Earbuds"}]), "noQuality")]:
        a = App(scale=scale, **kw)
        a.js("pageStack.currentPage.openQuality()")
        wait(80)
        item = a.item(name) if name else a.with_prop("label", "Bluetooth quality")
        y = item.mapToScene(QPoint(0, 0)).y()
        assert item.isVisible() and 0 <= y and y + item.height() <= HEIGHT, (scale, y, item.height())
        a.shot("quality-in-view-%s-%s" % (scale, name or "set"))
        wait(400)
        assert a.page.property("showQuality") is False, "now the user scrolls"
        a.clean()
    # from the Devices page it starts at the top
    a = App(scale=2.2, btSilent=[{"addr": BUDS, "name": "Test Earbuds"}])
    a.js("openPage('DevicePage.qml', { 'key': '%s' })" % BUDS)
    wait(80)
    assert a.flick().property("contentY") == 0


def test_first_page_controls():
    a = App()
    a.tap(a.with_prop("text", "Bass boost"))
    assert a.sent()["preset"] == "bass" and a.sent()["gains"][:3] == [6, 5, 4]
    wait(100)
    a.tap(a.item("headroom"))
    assert a.sent()["preamp"] == -6
    a.tap(a.item("headroom"))      # gone: a tap there does nothing
    assert a.sent()["preamp"] == -6 and not any("Strong boosts" in t for t in a.texts() if a.item("headroom").opacity() > 0)
    a.tap(a.with_prop("text", "Movie"))
    assert [a.sent()[k] for k in ("enhancer", "width", "bass", "loudness")] == ["movie", 60, 50, 50]
    a.menu("Reset this sound")
    assert [a.sent()[k] for k in ("preset", "enhancer", "preamp", "width")] == ["flat", "off", 0, 0]
    a.menu("Turn off")
    assert a.sent()["enabled"] is False
    a.menu("Turn on")
    assert a.sent()["enabled"] is True
    for name, title in [("adjust", "Sound enhancer"), ("devicesRow", "Devices"), ("callsRow", "Calls"), ("fineRow", "Fine tuning")]:
        a.tap(a.item(name))
        assert a.texts()[0] == title, a.texts()
        a.pop()
    a.menu("About and updates")
    assert a.texts()[0] == "About"
    a.clean()


def test_enhancer_page():
    a = App(enhancer="music", width=35, bass=40, loudness=30)
    a.tap(a.item("adjust"))
    a.shot("page-enhancer")
    assert a.need() <= HEIGHT
    assert "Wider stereo, fuller bass and a little extra loudness." in a.texts()
    s = a.with_prop("label", "Bass enhancement")
    assert s.property("value") == 40
    a.drag(s, 0.4, 0.8)
    r = a.sent()
    assert r["enhancer"] == "custom" and r["bass"] > 60 and r["width"] == 35
    assert "Your own mix of the three settings below." in a.texts()
    a.tap(a.with_prop("text", "Voice"))
    assert [i.property("value") for i in a.items() if i.property("stepSize") == 5] == [0, 0, 60]
    a.clean()


def open_device(a, name=None):
    a.tap(a.item("devicesRow"))
    a.tap(a.item("playingDevice") if name is None else a.with_prop("title", name))


def test_devices_page():
    a = App(**dict(BT, preset="rock", enhancer="music", btSilent=[{"name": "Test Headphones"}]))
    a.tap(a.item("devicesRow"))
    a.shot("page-devices")
    rows = [(i.property("title"), i.property("value")) for i in a.items() if i.metaObject().indexOfProperty("value") >= 0 and i.metaObject().indexOfProperty("title") >= 0]
    assert rows == [("Test Speaker", "Rock, enhancer Music"), ("Phone speaker", "Flat, enhancer Off"),
                    ("Wired headphones", "Rock, enhancer Off"), ("Test Earbuds", "Vocal, enhancer Voice")], rows
    assert any(t.startswith("Test Headphones is connected, but") for t in a.texts())
    # headphones plugged in while the page is open
    a.service(**dict(output="wired", speaker=False, bluetooth=False, btDevice=None, btSilent=[], preset="flat"))
    assert a.item("playingDevice").property("title") == "Wired headphones"
    a.clean()


def test_bluetooth_device():
    a = App(**BT)
    open_device(a)
    a.shot("page-device")
    assert a.texts()[0] == "Test Speaker" and "Playing now. Shape its curve on the first page." in a.texts()
    box = a.with_prop("label", "Bluetooth quality")
    assert box.property("value") == "Standard, 328 kbit/s" and box.property("description") == "Playing now: Standard, 328 kbit/s."
    assert not a.calls("SetBtDeviceCodec"), "opening the page must not switch"
    a.js("choose(1)", box)
    assert "Try it" in [i.property("acceptText") for i in a.items()] and not a.calls("SetBtDeviceCodec")
    a.js("pageStack.currentPage.rejected()")
    a.pop()
    assert box.property("currentIndex") == 0 and not a.calls("SetBtDeviceCodec")
    a.js("choose(1)", box)
    a.js("pageStack.currentPage.accepted()")
    a.pop()
    assert a.calls("SetBtDeviceCodec") == [[SPK, "sbc_xq_453"]]
    a.tap(a.with_prop("text", "Bluetooth protection"))
    assert a.sent()["noBtProtect"] is True and a.sent()["output"] == SPK
    a.tap(a.with_prop("text", "Bass boost"))
    assert a.sent()["preset"] == "bass" and a.js("preset") == "bass" and not a.calls("SetSound")
    a.clean()
    # opened while High plays: shown, not switched
    a = App(**dict(BT, btDevice=dict(SPEAKER, codecNow="sbc_xq_453", level="sbc_xq_453")))
    open_device(a)
    assert a.with_prop("label", "Bluetooth quality").property("currentIndex") == 1
    a.service(btDevice=None, bluetooth=False, speaker=True, output="speaker")   # it disconnects
    assert not a.calls("SetBtDeviceCodec")
    assert "Connect it to choose its Bluetooth quality." in a.texts() and "Used the next time it connects." in a.texts()
    a.clean()
    # came back at Standard although High was chosen: a tap on it keeps it
    a = App(**dict(BT, btDevice=dict(SPEAKER, choice="sbc_xq_453", reason="reconnected")))
    open_device(a)
    a.js("choose(0)", a.with_prop("label", "Bluetooth quality"))
    assert a.calls("SetBtDeviceCodec") == [[SPK, "sbc"]]


def test_a_name_is_no_markup():
    bad = '<b>x</b><img src="http://example.org/x">'
    named = [dict(o, name=bad) if o["key"] in (SPK, BUDS) else o for o in OUTPUTS]
    a = App(**dict(BT, outputs=named, btDevice=dict(SPEAKER, name=bad), btSilent=[{"addr": BUDS, "name": bad}]))
    seen = []
    def look(where):
        for i in a.items():
            t = i.property("text")
            # titles have no such setting to rely on: the service cleans the name
            title = [x.metaObject().className().split("_")[0] for x in (i, i.parentItem()) if x]
            if isinstance(t, str) and bad in t and not {"PageHeader", "SectionHeader"} & set(title):
                assert a.js("Number(textFormat)", i) == 0, (where, t)
                seen.append(where)
    look("first")
    a.tap(a.item("statusText"))
    look("problem")
    a.pop()
    a.tap(a.item("devicesRow"))
    look("devices")
    a.tap(a.item("playingDevice"))
    look("device")
    a.js("choose(1)", a.with_prop("label", "Bluetooth quality"))
    look("question")
    assert {"first", "problem", "devices", "question"} <= set(seen), seen
    a.clean()


def test_every_way_to_a_level_asks():
    ask = lambda a: "Try it" in [i.property("acceptText") for i in a.items()]
    top = lambda state: LEVELS + [{"id": "sbc_xq_552", "kbps": 552, "state": state}]
    came_back = dict(codecNow="sbc_xq_552", kbps=552, level="sbc_xq_552", choice="sbc_xq_453", reason="reconnected")
    for state, words in [("", "may not work on"), ("maybe", "may not work on"), ("testing", "may not work on"),
                         ("failed", "did not work on"), ("noise", "as noise"), ("proven", None)]:
        for how, dev in [("chosen", {}), ("tapped to keep it", came_back)]:
            a = App(**dict(BT, btDevice=dict(SPEAKER, levels=top(state), **dev)))
            open_device(a)
            box = a.with_prop("label", "Bluetooth quality")
            before = box.property("currentIndex")
            a.js("choose(2)", box)
            sent = a.calls("SetBtDeviceCodec")
            assert ask(a) == (words is not None) and bool(sent) == (words is None), (state, how, sent)
            if words:
                assert any(words in t for t in a.texts()), (state, a.texts())
                a.js("pageStack.currentPage.rejected()")
                a.pop()
                assert box.property("currentIndex") == before and not a.calls("SetBtDeviceCodec"), (state, how)
                a.js("choose(2)", box)
                a.js("pageStack.currentPage.accepted()")
            assert a.calls("SetBtDeviceCodec") == [[SPK, "sbc_xq_552"]], (state, how)
            a.clean()


def test_what_plays_and_what_was_chosen():
    proven = [LEVELS[0], dict(LEVELS[1], state="proven"), {"id": "sbc_xq_552", "kbps": 552}]
    dev = lambda **kw: dict(SPEAKER, levels=proven, **kw)
    waits = dict(later="sbc_xq_453", level="sbc_xq_453", choice="sbc_xq_453")
    for d, row, more in [
        (dev(), "Standard, 328 kbit/s", None),
        (dev(choice="sbc_xq_453", reason="reconnected"), "Standard now, High chosen", "Choose High again to use it, or tap Standard to keep it."),
        (dev(**waits), "Standard now, High at the next pause", "Pause the music for about ten seconds."),
        (dev(auto=True, **waits), "Standard now, High in a longer pause", "It comes by itself"),
        (dev(choice="sbc_xq_453", reason="unknown"), "Standard now, High chosen", "did not say which higher levels"),
        # something else explains the difference: no second name
        (dev(choice="sbc_xq_453", reason="unsupported"), "Standard, 328 kbit/s", "cannot play a higher level"),
        # the longest there is
        (dev(auto=True, choice="sbc_xq_552", later="sbc_xq_552", level="sbc_xq_552"), "Standard now, Highest in a longer pause", None),
        (dev(choice="sbc_xq_552", later="sbc_xq_552", level="sbc_xq_552"), "Standard now, Highest at the next pause", None),
    ]:
        for scale in (1.3, 1):
            a = App(scale=scale, **dict(BT, btDevice=d))
            r = a.item("qualityRow")
            assert r.property("value") == row, (r.property("value"), row)
            v = [i for i in a.items(r) if i.property("text") == row][0]
            assert v.width() >= v.implicitWidth() and v.x() + v.width() < WIDTH, row
        if "chosen" in row:
            a.shot("first-quality-chosen")
        a.tap(r)
        text = a.with_prop("label", "Bluetooth quality").property("description")
        assert row in text and (more or "") in text, text       # the same words on both pages
        if "chosen" in row:
            a.shot("page-quality-chosen")
        a.clean()
    # a tap shows it at once, before the service answers
    a = App(**dict(BT, btDevice=dev()))
    a.js("showBtDevLevel('sbc_xq_453')")
    assert a.item("qualityRow").property("value") == "Standard now, High at the next pause"
    a.js("showBtDevLevel('sbc')")
    assert a.item("qualityRow").property("value") == "Standard, 328 kbit/s"
    a.clean()
    # so does keeping the one that plays, and leaving the question brings the words back
    a = App(**dict(BT, btDevice=dev(choice="sbc_xq_453", reason="reconnected")))
    open_device(a)
    box = a.with_prop("label", "Bluetooth quality")
    a.js("choose(2)", box)
    a.js("pageStack.currentPage.rejected()")
    a.pop()
    assert "Standard now, High chosen" in box.property("description") and not a.calls("SetBtDeviceCodec")
    a.js("choose(0)", box)
    assert a.calls("SetBtDeviceCodec") == [[SPK, "sbc"]]
    a.clean()
    # one that would come by itself: a tap asks for it now
    a = App(**dict(BT, btDevice=dev(auto=True, **waits)))
    open_device(a)
    a.js("choose(1)", a.with_prop("label", "Bluetooth quality"))
    assert a.calls("SetBtDeviceCodec") == [[SPK, "sbc_xq_453"]]
    a.clean()
    # a newer state is not lost when the question is left
    a = App(**dict(BT, btDevice=dev(auto=True, **waits)))
    open_device(a)
    a.js("choose(2)", a.with_prop("label", "Bluetooth quality"))
    a.service(btDevice=dev(codecNow="sbc_xq_453", level="sbc_xq_453", choice="sbc_xq_453", kbps=452))
    a.js("pageStack.currentPage.rejected()")
    wait(50)
    assert a.js("btNowText()") == "High, 452 kbit/s", a.js("btNowText()")
    a.clean()
    # stay at what plays while a level waits
    a = App(**dict(BT, btDevice=dev(**waits)))
    open_device(a)
    a.js("choose(0)", a.with_prop("label", "Bluetooth quality"))
    assert a.calls("SetBtDeviceCodec") == [[SPK, "sbc"]]
    a.clean()


def test_the_quality_is_in_one_place():
    a = App(**dict(BT, noBtQuality=True))      # what the switch of a test version left
    assert a.item("qualityRow").isVisible()
    a.tap(a.item("devicesRow"))
    assert not any("quality" in t for t in a.texts()), a.texts()
    assert a.need() <= HEIGHT and not a.calls("SetBtQuality")
    a.shot("page-devices")
    a.clean()


def test_unknown_sound_system():
    a = App(**dict(BT, limited="phone", btDevice=None))
    s = a.item("statusText")
    assert s.property("text") == "Not used for Bluetooth" and s.width() >= s.implicitWidth() and not a.item("qualityRow").isVisible()
    a.tap(a.item("status"))
    assert any("only changes the sound of the phone's speaker" in t for t in a.texts()) and not shown(a, "restartSound")
    a.shot("limited")
    a.pop()
    a.tap(a.item("devicesRow"))
    a.tap(a.item("playingDevice"))
    assert "cannot be chosen" in a.item("noQuality").property("text")
    a.clean()
    a = App(limited="phone", limitedNow=True)
    a.tap(a.item("status"))
    assert any("until you restart the phone" in t for t in a.texts())
    a.clean()
    a = App(**BT)
    a.service(limited="phone", limitedNow=True)     # while the app is open
    assert a.js("limitedNow") is True
    a.service(limited="", limitedNow=False)
    assert a.js("limitedNow") is False
    a.clean()
    a = App(limited="nothing")
    assert a.item("statusText").property("text") == "Paused on this phone"
    # the restart that is left comes first
    a = App(limited="nothing", soundSteps=1)
    assert a.item("statusText").property("text") == "Playing on Phone speaker" and shown(a, "restartNote")
    a.clean()


def test_battery():
    row = lambda a: a.item("devicesRow").property("name") + a.item("devicesRow").property("value")
    with_battery = lambda key, *b: [dict(o, battery=list(b)) if o["key"] == key else o for o in OUTPUTS]
    a = App(**dict(BT, outputs=with_battery(SPK, {"level": 80})))
    assert row(a) == "Test Speaker, battery 80%, and 3 more", row(a)
    a.shot("first-battery")
    a.tap(a.item("devicesRow"))
    assert a.item("playingDevice").property("value") == "Flat, enhancer Off, battery 80%"
    a.shot("page-devices-battery")
    a.tap(a.item("playingDevice"))
    assert "Battery: 80%" in a.texts()
    a.shot("page-device-battery")
    a.service(outputs=with_battery(SPK, {"level": 0}))
    assert "Battery: 0%" in a.texts()
    a.bus.setProperty("up", False)
    a.js("refreshStatus()")
    wait(30)
    assert not any("attery" in t for t in a.texts()), "an old value while the service is gone"
    a.bus.setProperty("up", True)
    a.service(outputs=OUTPUTS)     # not reported any more: nothing, not the last one
    assert not any("attery" in t for t in a.texts())
    a.pop()
    assert not any("attery" in t for t in a.texts())
    a.pop()
    assert row(a) == "Test Speaker, and 3 more"
    a.clean()
    # several: the row has room for what matters, the device's page has all
    three = with_battery(SPK, {"part": "left", "level": 90}, {"part": "right", "level": 100}, {"part": "case", "level": 40})
    testing = dict(SPEAKER, codecNow="sbc_xq_453", level="sbc_xq_453", levels=[LEVELS[0], dict(LEVELS[1], state="testing")])
    for kw, want in [
        (dict(outputs=three), ", battery left 90%, right 100%, and 3 more"),
        (dict(outputs=three, noBtProtect=True), ", protection off, battery 90%"),
        (dict(outputs=three, noBtProtect=True, btDevice=testing), ", protection off, battery 90%"),
        (dict(outputs=with_battery(SPK, {"level": 20}, {"level": 10})), ", battery 20%, 10%, and 3 more"),
    ]:
        a = App(scale=1.3 if "btDevice" in kw else 1, **dict(BT, **kw))
        v = next(i for i in a.items(a.item("devicesRow")) if i.property("text") == want)
        assert v.width() >= v.implicitWidth() and v.x() + v.width() < WIDTH, want
        a.clean()
    a = App(**dict(BT, outputs=three))
    a.shot("first-battery-several")
    open_device(a)
    assert "Battery: left 90%, right 100%, case 40%" in a.texts()
    a.clean()


def test_old_or_unsaved_things_are_not_shown():
    # a new device that goes while its page is open, before it has a sound
    new = "02:00:00:00:00:09"
    a = App(btSilent=[{"addr": new, "name": "New Buds"}])
    a.js("openPage('DevicePage.qml', { 'key': '%s' })" % new)
    wait(40)
    header = lambda: next(i for i in a.items() if i.metaObject().className().startswith("PageHeader")).property("title")
    assert header() == "New Buds"
    a.service(btSilent=[])
    assert header() == "New Buds" and a.page.property("bluetooth"), header()
    a.clean()
    # a change the service does not take does not stay on the screen
    a = App()
    a.bus.setProperty("up", False)
    a.js("applyPreset('rock')")
    wait(120)
    assert a.item("statusText").property("text") == "The equalizer service is not running."
    a.bus.setProperty("up", True)
    a.js("refreshStatus()")
    wait(30)
    assert a.js("preset") == "flat", a.js("preset")
    a.clean()
    # opened again: look at once, not after four seconds
    a = App()
    poll = a.js("poll")
    assert poll.property("triggeredOnStart") is True
    n = len(a.calls("State"))
    poll.stop()
    poll.start()
    wait(30)
    assert len(a.calls("State")) == n + 1
    a.clean()
    # what matters is not cut
    a = App(**dict(BT, noBtProtect=True, preset="rock", enhancer="music"))
    assert a.js("soundText('%s')" % SPK) == "Protection off, Rock, enhancer Music"
    a.clean()


def test_connected_without_sound():
    # the earbuds are connected, but the music is on the phone's speaker
    connected = [dict(o, connected=True) if o["key"] == BUDS else o for o in OUTPUTS]
    a = App(btSilent=[{"addr": BUDS, "name": "Test Earbuds"}])
    row = a.item("devicesRow")
    assert row.property("name") + row.property("value") == "Test Earbuds, no sound"
    assert not any("Playing on" in t for t in a.texts())
    a.tap(row)
    a.shot("page-devices-nosound")
    assert a.item("playingDevice").property("title") == "Phone speaker"
    assert a.with_prop("title", "Test Earbuds").property("value") == "Connected, but no sound can go to it"
    a.tap(a.with_prop("title", "Test Earbuds"))
    a.shot("page-device-nosound")
    said = a.item("deviceState").property("text")
    assert "Music plays on the phone's speaker instead." in said and "in their case" in said and "disconnect it, tap Restart sound" in said and "restart the phone" not in said, said
    assert a.item("noQuality").property("text") == "Its Bluetooth quality can be chosen when its music channel works again."
    assert not any("Forget" in (i.property("text") or "") and i.isVisible() for i in a.items() if isinstance(i.property("text"), str))
    # each other reason has its own words
    for change, want in [
        (dict(btSilent=[], outputs=[dict(o, linked=True) if o["key"] == BUDS else o for o in OUTPUTS]), "Its Bluetooth quality can be chosen when music goes to it."),
        (dict(btSilent=[], outputs=connected), "Its Bluetooth quality is not known yet."),
        (dict(BT, outputs=connected), "Its Bluetooth quality can be chosen when music goes to it. Now it goes to Test Speaker."),
        (dict(btDevice=None, output="speaker", speaker=True, bluetooth=False, outputs=OUTPUTS), "Connect it to choose its Bluetooth quality."),
    ]:
        a.service(**change)
        assert a.item("noQuality").property("text").startswith(want), (a.item("noQuality").property("text"), want)
    # connected and paused: the quality is there
    a.service(btDevice=dict(SPEAKER, addr=BUDS), output=BUDS, speaker=False, bluetooth=True, outputs=connected)
    assert a.with_prop("label", "Bluetooth quality").isVisible() and not a.item("noQuality").isVisible()
    a.clean()


def shown(a, name):
    return any(i.objectName() == name and i.isVisible() for i in a.items())


def test_restart_sound():
    buds = {"addr": BUDS, "name": "Test Earbuds"}
    a = App(btSilent=[buds], soundSince=1000, serviceSince=2000)
    a.tap(a.item("status"))
    assert shown(a, "restartSound") and any("tap Restart sound" in t for t in a.texts())
    # also a silent one has to go first: the service refuses until then
    assert any("First disconnect Test Earbuds, then tap the button, then connect it again." in t for t in a.texts()), a.texts()
    a.shot("restart-offered")
    assert a.calls("RestartSound") == [], "only after a tap"
    # refused during a call
    a.bus.setProperty("refusal", "Not now: there is a call. Try again after it.")
    a.tap(a.item("restartSound"))
    assert a.calls("RestartSound") == [["app"]] and shown(a, "restartRefused") and not a.js("restartingSound")
    assert "Not now: there is a call. Try again after it." in a.texts()
    a.shot("restart-refused")
    a.bus.setProperty("refusal", "")
    a.tap(a.item("restartSound"))
    assert len(a.calls("RestartSound")) == 2 and a.js("restartingSound") and "Restarting the sound" in a.texts()
    assert not shown(a, "restartRefused")
    a.shot("restart-running")
    a.js("restartSound()")
    assert len(a.calls("RestartSound")) == 2, "one at a time"

    # the services go and come back one after the other
    a.bus.setProperty("up", False)
    a.js("refreshStatus()")
    assert "The equalizer service is not running." not in a.texts() and a.js("restartingSound")
    a.bus.setProperty("up", True)
    a.service(soundSince=3000, active=False)
    assert a.js("restartingSound"), "the old service still answers"
    a.service(serviceSince=4000)
    assert a.js("restartingSound"), "the equalizer is not loaded yet"
    now = a.js("Date.now()")
    a.service(active=True, btSilent=[], serviceSince=now)
    assert a.js("restartingSound"), "the new service cannot know yet that the device is silent"
    a.service(btSilent=[buds])
    assert not a.js("restartingSound") and any("its music channel does not work" in t for t in a.texts()), "the real state, not a success"
    # disconnected first, as asked: the button is still there
    a.service(btSilent=[])
    assert shown(a, "restartSound") and "Test Earbuds had no sound" in a.texts() and not any("First disconnect" in t for t in a.texts()), a.texts()
    a.shot("restart-disconnected")
    a.tap(a.item("restartSound"))
    a.service(soundSince=5000, serviceSince=6000)
    assert not a.js("restartingSound") and a.item("statusText").property("text") == "Playing on Phone speaker"
    a.service(btSilent=[buds])
    a.service(btSilent=[], outputs=[dict(o, linked=o["key"] == BUDS) for o in OUTPUTS])
    assert a.js("wasSilent") is None, "it works again"
    a.service(btSilent=[buds])
    a.service(btSilent=[], outputs=OUTPUTS)
    a.js("wasSilentTimer.triggered()")
    assert a.js("problems") == [], "not for ever"
    a.clean()

    # the device plays again, or is gone
    for change in (dict(BT), dict(serviceSince=1)):
        a = App(btSilent=[buds], soundSince=1000, serviceSince=2000)
        a.js("restartSound()")
        a.service(**dict(dict(btSilent=[], soundSince=3000, serviceSince=a.js("Date.now()")), **change))
        assert not a.js("restartingSound"), change
        a.clean()

    # no second request before the first is answered
    a = App(btSilent=[buds])
    a.js("restartAsked = true")
    a.js("restartSound()")
    assert a.calls("RestartSound") == []
    a.clean()

    # it never came back: not "restarting" for ever
    a = App(btSilent=[buds], soundSince=1000, serviceSince=2000)
    a.js("restartSound()")
    a.bus.setProperty("up", False)
    a.js("refreshStatus()")
    a.js("restartLimit.triggered()")
    assert a.item("statusText").property("text") == "The equalizer service is not running."
    a.clean()

    # the service is of a version without it, or does not answer
    a = App(btSilent=[buds])
    a.bus.setProperty("up", False)
    a.js("restartSound()")
    assert a.js("restartRefused") and not a.js("restartingSound")
    a.clean()


def test_restart_advice():
    a = App(soundAdvice=True)
    s = a.item("statusText")
    assert s.property("text") == "Sound restart advised" and s.width() >= s.implicitWidth()
    a.tap(a.item("status"))
    assert shown(a, "restartSound") and any("when it suits you" in t for t in a.texts())
    a.shot("restart-advice")
    a.clean()
    # a silent device says it already, and does not send the user to the case first
    a = App(soundAdvice=True, btSilent=[{"addr": BUDS, "name": "Test Earbuds"}])
    assert len(a.js("problems")) == 1 and "disconnect the device, tap Restart sound" in a.js("problems[0].text")
    for page in ("DevicesPage.qml", "DevicePage.qml"):
        a.js("openPage('%s', { 'key': '%s' })" % (page, BUDS) if page == "DevicePage.qml" else "openPage('%s')" % page)
        wait(40)
        assert shown(a, "restartSound"), page
        a.shot("restart-" + page[:-4].lower())
    a.clean()


def test_restart_note():
    title, text = "One step left: restart the sound", "Music stops for a few seconds, the phone stays on."
    # nothing left, or it would not help, or something else asks for it already
    silent = [{"addr": BUDS, "name": "Test Earbuds"}]
    for kw in ({}, dict(soundSteps=0, restart=True, active=False), dict(soundSteps=1, soundAdvice=True), dict(soundSteps=1, btSilent=silent),
               dict(soundSteps=1, up=False), dict(soundSteps=1, active=False)):
        a = App(**kw)
        assert not shown(a, "restartNote"), kw
        a.clean()
    # it wins over the update, which comes back after it
    a = App(soundSteps=1, soundSince=1000, serviceSince=2000, conf={"/apps/sfupdate/available/sfeq": "9.9.9"})
    assert shown(a, "restartNote") and not shown(a, "updateNotice") and title in a.texts() and text in a.texts()
    assert a.item("statusText").property("text") == "Playing on Phone speaker"
    assert a.calls("RestartSound") == [], "only after a tap"
    a.bus.setProperty("refusal", "The sound system does not answer, so it is not known whether a call or a recording is running. Try again in a moment.")
    a.tap(a.item("noteButton"))
    assert a.calls("RestartSound") == [["app"]] and shown(a, "noteRefused") and title not in a.texts() and not a.js("restartingSound")
    print("   refused, the first page needs %d of %d" % (a.need(), HEIGHT))
    assert a.need() <= HEIGHT
    a.shot("note-refused")
    a.js("refusedTimer.triggered()")
    assert title in a.texts() and not shown(a, "noteRefused")
    a.bus.setProperty("refusal", "")
    a.tap(a.item("noteButton"))
    assert a.js("restartingSound") and "Restarting the sound..." in a.texts() and not a.item("noteButton").property("enabled")
    a.shot("note-running")
    a.service(soundSteps=0, soundSince=3000, serviceSince=4000)
    assert not a.js("restartingSound") and not shown(a, "restartNote") and shown(a, "updateNotice")
    # it comes back only when it is needed again
    a.service(soundSteps=1)
    assert shown(a, "restartNote")
    a.clean()
    # a fresh install takes two
    a = App(soundSteps=2)
    assert "Two steps left: restart the sound twice" in a.texts() and text in a.texts()
    a.clean()
    # a connected device first: the service would refuse
    for kw in (BT, dict(outputs=OUTPUTS[:3] + [dict(OUTPUTS[3], linked=True)])):
        a = App(soundSteps=1, **kw)
        assert shown(a, "restartNote") and not shown(a, "noteButton")
        assert "Disconnect Test Speaker, restart the sound, connect it again." in a.texts(), a.texts()
        a.clean()
    a = App(soundSteps=1, **dict(BT, btDevice=dict(SPEAKER, name="A Very Long Device Name " * 5), outputs=[]))
    assert a.need() <= HEIGHT
    a.clean()
    # the equalizer cannot be loaded before: header, page and note agree
    a = App(active=False, restart=True, soundSteps=1, soundSince=1000, serviceSince=2000)
    assert shown(a, "restartNote")
    a.tap(a.item("status"))
    assert shown(a, "restartSound")
    a.shot("note-problem-page")
    a.tap(a.item("restartSound"))
    # it did not help: not again, but what is left
    a.service(soundSteps=0, soundSince=3000, serviceSince=4000)
    assert not a.js("restartingSound") and not shown(a, "restartSound") and "Restart the phone once" in a.texts()
    a.pop()
    assert not shown(a, "restartNote")
    a.clean()


def test_note_pictures():
    more = {"/apps/sfupdate/available/sfeq": "9.9.9"}
    for light in (False, True):
        for name, kw in {"one": dict(soundSteps=1, conf=more), "two": dict(soundSteps=2), "device": dict(BT, soundSteps=1),
                         "not-loaded": dict(active=False, restart=True, soundSteps=1), "done": {}}.items():
            a = App(light=light, preset="rock", gains=[4, 3, 2, 0, -1, -1, 1, 2, 3, 4], **kw)
            a.shot("note-%s-%s" % (name, "light" if light else "dark"))
            a.clean()


def test_restart_on_other_pages():
    for page, kw in (("AboutPage.qml", dict(oldPlugin=True)), ("CallsPage.qml", dict(hdVoicePending=True)), ("CallsPage.qml", dict(callRules="old"))):
        a = App(**kw)
        a.js("openPage('%s')" % page)
        wait(40)
        assert shown(a, "restartSound") and any("sound is restarted" in t or "Restart the sound to" in t for t in a.texts() + [i.property("description") or "" for i in a.items()]), page
        a.shot("restart-%s-%s" % (page[:-4].lower(), list(kw)[0].lower()))
        a.service(**{list(kw)[0]: False})
        assert not shown(a, "restartSound"), page
        a.clean()
    a = App(hdVoicePending=True, hdVoiceMissing=True)
    a.js("openPage('CallsPage.qml')")
    wait(40)
    assert not shown(a, "restartSound")
    # a device that plays goes first
    a = App(oldPlugin=True, **BT)
    a.js("openPage('AboutPage.qml')")
    wait(40)
    assert any("First disconnect Test Speaker" in t for t in a.texts())
    a.clean()


def test_device_that_is_not_connected():
    a = App()
    open_device(a, "Test Earbuds")
    a.shot("page-device-away")
    chosen = lambda n: a.item(n).property("current")
    assert (chosen("devicePresets"), chosen("deviceEnhancer")) == ("vocal", "voice")
    change = lambda: (a.calls("SetSound")[-1][0], json.loads(a.calls("SetSound")[-1][1]))
    a.tap(a.with_prop("text", "Treble boost"))
    assert change() == (BUDS, {"preset": "treble", "gains": [0, 0, 0, 0, 0, 0, 2, 4, 5, 6]})
    a.js("pickPreset('%s', 'custom')" % BUDS)
    assert change() == (BUDS, {"preset": "custom", "gains": [1] * 10})
    a.tap(a.with_prop("text", "Music"))
    assert change() == (BUDS, {"enhancer": "music", "width": 35, "bass": 40, "loudness": 30})
    a.tap(a.with_prop("text", "Bluetooth protection"))
    assert change() == (BUDS, {"noBtProtect": True})
    wait(150)
    assert not a.calls("Set") and a.js("preset") == "flat", "the output in use must stay as it is"
    a.menu("Forget this device's sound")
    assert a.calls("ForgetSound") == [[BUDS]] and a.texts()[0] == "Devices"
    a.clean()
    for name, text in [("Phone speaker", "Speaker protection is always on"), ("Wired headphones", "Wired headphones always get the full sound.")]:
        a = App(**BT)
        open_device(a, name)
        assert any(t.startswith(text) for t in a.texts()) and "Bluetooth protection" not in a.texts()
        a.clean()


def test_output_changes():
    a = App(preset="rock")
    a.js("applyPreset('bass')")    # not sent yet when the output changes
    a.service(**dict(BT, preset="vocal", gains=[1] * 10, enhancer="voice", loudness=60, noBtProtect=True))
    sets = [json.loads(c[0]) for c in a.calls("Set")]
    assert [(s["output"], s["preset"]) for s in sets] == [("speaker", "bass")], sets
    assert [a.js(k) for k in ("preset", "enhancer", "loudness", "btProtect", "output")] == ["vocal", "voice", 60, False, SPK]
    wait(150)
    assert len(a.calls("Set")) == 1, "showing another sound must not send it"
    # the same output: what the user is changing stays
    a.js("applyPreset('pop')")
    a.service(appCall=True)
    assert a.js("preset") == "pop" and a.sent()["output"] == SPK
    a.clean()


def test_output_changes_during_a_drag():
    """The finger stays down while the headphones connect."""
    for row, find in [("fineRow", lambda a: [i for i in a.items() if i.metaObject().indexOfProperty("level") >= 0][3]),
                      ("adjust", lambda a: a.with_prop("label", "Bass enhancement")),
                      (None, lambda a: next(i for i in a.items() if i.metaObject().indexOfProperty("dragBand") >= 0))]:
        a = App(preset="rock")
        if row:
            a.tap(a.item(row))
        it = find(a)
        p = it.mapToScene(it.boundingRect().topLeft())
        at = lambda x, y: QPoint(int(p.x() + it.width() * x), int(p.y() + it.height() * y))
        L, n = Qt.MouseButton.LeftButton, Qt.KeyboardModifier.NoModifier
        QTest.mousePress(a.view, L, n, at(.5, .5))
        QTest.mouseMove(a.view, at(.6, .3))
        QTest.mouseMove(a.view, at(.62, .25))
        assert a.sent()["output"] == "speaker", row
        before = len(a.calls("Set"))
        a.service(**dict(BT, preset="vocal", gains=[1] * 10, custom=[9] * 10, bass=10))
        QTest.mouseMove(a.view, at(.7, .2))
        QTest.mouseRelease(a.view, L, n, at(.7, .2))
        wait(200)
        assert len(a.calls("Set")) == before and a.js("preset") == "vocal" and a.js("bass") == 10, row
        # the next one is for the new output
        QTest.mousePress(a.view, L, n, at(.5, .5))
        QTest.mouseMove(a.view, at(.6, .3))
        QTest.mouseMove(a.view, at(.3, .2))
        QTest.mouseRelease(a.view, L, n, at(.3, .2))
        assert len(a.calls("Set")) == before + 1 or a.sent()["output"] == SPK, row
        assert a.sent()["output"] == SPK, row
        a.clean()


def test_calls_page():
    a = App(appCall=True, callRules="old")
    a.tap(a.item("callsRow"))
    a.shot("page-calls")
    s = a.item("callMusic")
    assert "Music during call, % of its normal volume (the volume keys set the voices)" in a.texts()
    assert s.isVisible() and s.property("value") == 60
    a.drag(s, 0.5, 0.3)
    wait(200)
    assert a.calls("SetCallMusic")[-1][0] < 40 and a.js("callMusicDragging") is False
    a.service(callMusicLevel=85)   # set in the top menu: the slider follows also after a drag
    assert s.property("value") == 85
    assert any(t.startswith("Calls in Android apps (Discord, Teams, ...) keep") for t in a.texts())
    a.js("choose(1)", a.with_prop("label", "Microphone in app calls"))
    assert a.sent()["appCallMic"] == "headset"
    a.tap(a.with_prop("text", "Bluetooth HD voice"))
    assert a.sent()["hdVoice"] is True
    a.service(appCall=False, hdVoicePending=True)
    assert not s.isVisible()
    assert a.with_prop("text", "Bluetooth HD voice").property("description").endswith(" Restart the sound to apply the change.")
    a.service(hdVoice=True, hdVoicePending=False, hdVoiceMissing=True)
    hd = a.with_prop("text", "Bluetooth HD voice")
    assert hd.property("description").endswith(" Not available on this phone.") and hd.property("enabled")
    a.js("hdVoice = false")
    assert not hd.property("enabled")
    a.clean()


def test_fine_tuning_page():
    a = App(preset="rock", gains=[4, 3, 2, 0, -1, -1, 1, 2, 3, 4])
    a.tap(a.item("fineRow"))
    a.shot("page-fine")
    print("   fine tuning needs %d of %d" % (a.need(), HEIGHT))
    assert a.need() <= HEIGHT
    rows = [i for i in a.items() if i.metaObject().indexOfProperty("level") >= 0]
    assert [r.property("label") for r in rows][:2] == ["Preamp", "31 Hz"] and len(rows) == 11
    assert [r.property("level") for r in rows[1:]] == [4, 3, 2, 0, -1, -1, 1, 2, 3, 4]
    a.drag(rows[3], 0.5, 0.7)
    r = a.sent()
    assert r["preset"] == "custom" and r["gains"][2] > 2 and r["gains"][:2] == [4, 3] and r["custom"] == r["gains"]
    a.drag(rows[0], 0.5, 0.35)
    assert a.sent()["preamp"] < 0
    a.js("resetAll()")             # a slider follows also after a drag
    for r in (rows[0], rows[3]):
        assert next(i for i in a.items(r) if i.metaObject().indexOfProperty("stepSize") >= 0).property("value") == 0
    a.clean()


def test_about_page():
    a = App(oldPlugin=True)
    assert a.item("statusText").property("text") == "Playing on Phone speaker"
    a.menu("About and updates")
    a.shot("page-about")
    for t in ("The equalizer keeps working with the version from before", "Works for Sailfish and Android apps", "Speaker protection: always on",
              "Keeps the phone's speaker from being damaged"):
        assert any(x.startswith(t) for x in a.texts()), t
    sw = a.with_prop("text", "Check for updates")
    assert sw.property("checked") is True
    a.tap(sw)
    assert a.js("checksValue.value") is False and sw.property("checked") is False
    a.clean()


def test_larger_text():
    a = App(scale=1.3, **BT)
    print("   first page at 130 %% text needs %d of %d" % (a.need(), HEIGHT))
    a.shot("first-large-text")
    a.clean()


def test_cover():
    a = App(preset="rock")
    c = a.js("cover.createObject(pageStack)")
    assert "Rock" in [i.property("text") for i in a.items(c)]
    a.clean()


failed = 0
for name, fn in list(globals().items()):
    if name.startswith("test_"):
        try:
            fn()
            print("ok  ", name, flush=True)
        except Exception as e:
            failed += 1
            print("FAIL", name, type(e).__name__, e, "line", traceback.extract_tb(e.__traceback__)[1].lineno, flush=True)
sys.stdout.flush()
os._exit(1 if failed else 0)
