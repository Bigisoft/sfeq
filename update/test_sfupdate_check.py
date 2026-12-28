#!/usr/bin/python3
"""Tests of sfupdate-check, with a made-up phone and GitHub.

Run: python3 update/test_sfupdate_check.py
This file is the same in every add-on that has it, as sfupdate-check is.
"""
import io, json, os, runpy, subprocess, sys, tempfile, types, unittest, urllib.request
from unittest import mock

try:
    import fcntl
except ImportError:      # not on the phone and not in CI: a PC with Windows
    sys.modules["fcntl"] = types.SimpleNamespace(LOCK_EX=0, LOCK_NB=0, flock=lambda *a: None)

SCRIPT = os.path.join(os.path.dirname(os.path.abspath(__file__)), "sfupdate-check")
KEY = "/apps/sfupdate/available/"
TEST = "0.0.0.202601020304"


class Phone:
    def __init__(self, tmp, **packages):
        self.tmp, self.packages, self.latest = tmp, packages, {}
        self.dconf, self.shown, self.asked, self.banners = {}, {}, [], []
        os.makedirs(os.path.join(tmp, "repos.d"))
        for p in packages:
            self.latest[p] = "2.0.0"
            with open(os.path.join(tmp, "repos.d", p), "w") as f:
                f.write("%s owner/%s Name of %s\n" % (p, p, p))

    def call(self, args, **_):
        out, code = "", 0
        if args[0] == "rpm":
            out = self.packages.get(args[-1])
            out, code = out or "", 0 if out else 1
        elif args[:2] == ["dconf", "read"]:
            out = self.dconf.get(args[2], "")
        elif args[:2] == ["dconf", "write"]:
            self.dconf[args[2]] = args[3]
        elif args[:2] == ["dconf", "reset"]:
            self.dconf.pop(args[2], None)
        elif args[-1].isdigit():                        # CloseNotification
            self.shown.pop(int(args[-1]), None)
        else:                                           # Notify
            text = next(a for a in args if a.startswith("Update available"))
            nid = int(args[args.index("--") + 2]) or len(self.banners) + 1
            self.shown[nid] = text
            self.banners.append(text)
            out = "(uint32 %d,)" % nid
        return subprocess.CompletedProcess(args, code, stdout=out, stderr="")

    def github(self, req, timeout=None):
        pkg = req.full_url.split("/")[-3]
        self.asked.append(pkg)
        return io.BytesIO(json.dumps({"tag_name": "v" + self.latest[pkg],
                                      "html_url": "https://github.com/owner/%s/releases/x" % pkg}).encode())

    def check(self, *args, script=SCRIPT):
        self.asked = []
        env = {"SFUPDATE_DIR": os.path.join(self.tmp, "repos.d"), "XDG_CACHE_HOME": self.tmp}
        with mock.patch.dict(os.environ, env), mock.patch.object(sys, "argv", [script, *args]), \
                mock.patch.object(subprocess, "run", self.call), \
                mock.patch.object(urllib.request, "urlopen", self.github), \
                mock.patch("sys.stdout", io.StringIO()):
            runpy.run_path(script)

    def stored(self, pkg):
        return self.dconf.get(KEY + pkg)


class Check(unittest.TestCase):
    def phone(self, **packages):
        tmp = tempfile.TemporaryDirectory(ignore_cleanup_errors=True)
        self.addCleanup(tmp.cleanup)
        return Phone(tmp.name, **packages)

    def test_release(self):
        p = self.phone(app="1.7.0")
        p.check()
        self.assertEqual(p.stored("app"), "'2.0.0'")
        self.assertEqual(p.banners, ["Update available: Name of app 2.0.0"])
        p.check("--now")
        self.assertEqual(len(p.banners), 1, "one banner for a version")
        p.packages["app"] = "2.0.0"
        p.check()
        self.assertEqual((p.stored("app"), p.shown), (None, {}), "installed")

    def test_test_build_says_nothing(self):
        p = self.phone(app=TEST)
        p.check()
        self.assertEqual((p.dconf, p.banners, p.asked), ({}, [], []))
        p.check()
        self.assertEqual(p.asked, [])

    def test_each_package_for_itself(self):
        p = self.phone(app=TEST, other="1.0")
        p.check()
        self.assertEqual((p.stored("app"), p.stored("other")), (None, "'2.0.0'"))
        self.assertEqual(p.banners, ["Update available: Name of other 2.0.0"])
        self.assertEqual(p.asked, ["other"])

    def test_stored_notice_is_cleared(self):
        p = self.phone(app="1.7.0", other="1.0")
        p.check()
        p.packages["app"] = TEST
        p.check()             # the same day: GitHub is not asked again
        self.assertEqual((p.stored("app"), p.stored("other"), p.asked), (None, "'2.0.0'", []))
        self.assertEqual(list(p.shown.values()), ["Update available: Name of other 2.0.0"])

    def test_stored_notice_without_a_state_file(self):
        p = self.phone(app=TEST)
        p.dconf[KEY + "app"] = "'2.0.0'"
        p.check()
        self.assertEqual(p.dconf, {})

    def test_test_build_then_release(self):
        p = self.phone(app="1.7.0")
        p.check()
        p.packages["app"] = TEST
        p.check()
        p.packages["app"] = "1.8.0"
        p.check("--now")
        self.assertEqual(p.stored("app"), "'2.0.0'")
        self.assertEqual(len(p.banners), 2, "an older release is told again")
        self.assertEqual(len(p.shown), 1)
        p.packages["app"] = TEST
        p.check()
        p.packages["app"] = "2.0.0"
        p.check("--now")
        self.assertEqual((p.dconf, p.shown, len(p.banners)), ({}, {}, 2), "the newest release")

    def test_real_versions_are_no_test_builds(self):
        for have in ("0.1", "0.0.1", "0.9.0", "1.0.0"):
            p = self.phone(app=have)
            p.check()
            self.assertEqual(p.stored("app"), "'2.0.0'", have)

    def test_older_copy_in_another_add_on(self):
        # it does not know test builds and stores the notice again; its banner
        # must not come back every day
        old = os.environ.get("SFUPDATE_OLD")
        if not old:
            self.skipTest("SFUPDATE_OLD names no older copy")
        p = self.phone(app=TEST)
        for _ in range(3):
            p.check("--now", script=old)
            p.check()
            self.assertEqual((p.dconf, p.shown), ({}, {}))
        self.assertEqual(len(p.banners), 1)


if __name__ == "__main__":
    unittest.main()
