"""Unit tests for voice.py, with a fake synthesizer: no model, no audio libs
beyond numpy. CI runs them inside the built image, so the numpy here is the
pinned one.

    python3 -m unittest discover -s voice
"""

import datetime
import fcntl
import json
import os
import shutil
import tempfile
import unittest

import voice

DATE = "2026-11-28"


def issue(**over):
    i = {
        "date": DATE,
        "title": "Rates hold",
        "summary": "The Bank held rates.",
        "sections": [
            {"title": "Business", "items": [
                {"headline": "Rates held", "text": "At four percent.", "source": "BBC", "url": "https://bbc.co.uk/x"},
                {"headline": "FTSE flat?", "text": "Unchanged.", "source": "FT", "url": "https://ft.com/y"},
            ]},
            {"title": "AI", "items": [
                {"headline": "A model", "text": "Shipped.", "source": "Verge", "url": "https://theverge.com/z"},
            ]},
        ],
    }
    i.update(over)
    return i


def fake_synth():
    # 100 samples per character at 1 kHz: 0.1 s each, easy to check.
    return lambda text: ([0.1] * (100 * len(text)), 1000)


class Base(unittest.TestCase):
    def setUp(self):
        self.root = tempfile.mkdtemp()
        voice.ISSUES_DIR = os.path.join(self.root, "issues")
        voice.AUDIO_DIR = os.path.join(self.root, "audio")
        real = voice.write_mp3

        def fake_mp3(path, samples, rate):
            with open(path, "wb") as f:
                f.write(b"ID3" + bytes(len(samples) % 7))

        voice.write_mp3 = fake_mp3
        self.addCleanup(setattr, voice, "write_mp3", real)
        # tick() clears espeak-ng copies from the temp dir: keep it in root.
        self.tmp = os.path.join(self.root, "tmp")
        os.makedirs(self.tmp)
        self.addCleanup(setattr, tempfile, "tempdir", tempfile.tempdir)
        tempfile.tempdir = self.tmp
        self.addCleanup(shutil.rmtree, self.root)

    def publish(self, i, date=DATE, raw=None):
        d = os.path.join(voice.ISSUES_DIR, "published", date)
        os.makedirs(d, exist_ok=True)
        with open(os.path.join(d, "script.json"), "w") as f:
            f.write(raw if raw is not None else json.dumps(i))

    def audio(self, *parts):
        return os.path.join(voice.AUDIO_DIR, *parts)


class TestLoadIssue(Base):
    def test_accepts(self):
        self.publish(issue())
        self.assertEqual(voice.load_issue(os.path.join(voice.ISSUES_DIR, "published", DATE, "script.json"), DATE)["title"], "Rates hold")

    def test_refuses(self):
        cases = {
            "extra key": json.dumps({**issue(), "x": 1}),
            "other day": json.dumps(issue(date="2026-11-27")),
            "control": json.dumps(issue(title="a\nb")),
            "not text": json.dumps(issue(summary=5)),
            "no sections": json.dumps(issue(sections=[])),
            "long": json.dumps(issue(sections=[{"title": "S", "items": [
                {"headline": "h", "text": "a" * 1999, "source": "s", "url": "https://a.com/"}] * 12}])),
            "case variant in an item": json.dumps(issue(sections=[{"title": "S", "items": [
                {"headline": "h", "text": "A", "Text": "B", "source": "s", "url": "https://a.com/"}]}])),
            "case variant in a section": json.dumps(issue(sections=[{"Title": "S", "items": [
                {"headline": "h", "text": "A", "source": "s", "url": "https://a.com/"}]}])),
            "item missing a key": json.dumps(issue(sections=[{"title": "S", "items": [{"headline": "h", "text": "A"}]}])),
            "not json": "nope",
            "list": "[]",
        }
        path = os.path.join(voice.ISSUES_DIR, "published", DATE, "script.json")
        for name, raw in cases.items():
            with self.subTest(name):
                self.publish(None, raw=raw)
                with self.assertRaises(voice.BadIssue):
                    voice.load_issue(path, DATE)


class TestScript(unittest.TestCase):
    def test_ordinals(self):
        self.assertEqual([voice.ordinal_words(n) for n in (1, 2, 3, 11, 20, 21, 28, 30, 31)],
                         ["first", "second", "third", "eleventh", "twentieth", "twenty-first",
                          "twenty-eighth", "thirtieth", "thirty-first"])

    def test_segments(self):
        segs = voice.segments(issue())
        self.assertEqual(segs[0][1], "Good morning. This is your daily brief for Saturday the twenty-eighth of November. Rates hold.")
        self.assertEqual(segs[3], ("item", "Rates held. At four percent.", ("item", 0, 0)))
        self.assertEqual(segs[4][1], "FTSE flat? Unchanged.")
        self.assertEqual([s[0] for s in segs], ["intro", "summary", "section", "item", "item", "section", "item", "outro"])

    def test_lang(self):
        self.assertEqual(voice.lang_for("af_heart"), "en-us")
        self.assertEqual(voice.lang_for("bf_emma"), "en-gb")


class TestRender(unittest.TestCase):
    def test_timings_follow_samples(self):
        segs = voice.segments(issue())
        audio, rate, t = voice.render(segs, fake_synth())
        self.assertEqual(rate, 1000)
        self.assertEqual(t["duration_ms"], len(audio))  # 1 sample per ms at 1 kHz
        self.assertEqual(len(t["sections"]), 2)
        self.assertEqual([len(s["items"]) for s in t["sections"]], [2, 1])
        last = 0
        for s in t["sections"]:
            self.assertGreaterEqual(s["start_ms"], last)
            last = s["start_ms"]
            for it in s["items"]:
                self.assertGreaterEqual(it["start_ms"], last)
                self.assertGreater(it["end_ms"], it["start_ms"])
                last = it["end_ms"]
        self.assertLessEqual(last, t["duration_ms"])
        # The first item is read for exactly as long as its text.
        first = t["sections"][0]["items"][0]
        self.assertEqual(first["end_ms"] - first["start_ms"], 100 * len("Rates held. At four percent."))

    def test_rate_change_is_an_error(self):
        rates = iter([1000, 2000])
        with self.assertRaises(RuntimeError):
            voice.render(voice.segments(issue()), lambda text: ([0.0] * 10, next(rates)))


class TestTick(Base):
    def test_renders_once(self):
        self.publish(issue())
        today = datetime.date(2026, 11, 28)
        self.assertEqual(voice.tick(today, fake_synth), 0)
        self.assertTrue(os.path.isfile(self.audio(DATE, "episode.mp3")))
        with open(self.audio(DATE, "timings.json")) as f:
            self.assertEqual(len(json.load(f)["sections"]), 2)
        calls = []
        voice.tick(today, lambda: calls.append(1) or fake_synth())
        self.assertEqual(calls, [], "rendered a day that already has audio")
        self.assertFalse(os.path.exists(self.audio(f".{DATE}.tmp")))

    def test_nothing_published(self):
        self.assertEqual(voice.tick(datetime.date(2026, 11, 28), fake_synth), 0)
        self.assertEqual(sorted(os.listdir(voice.AUDIO_DIR)), [".voice.lock"])

    def test_refused_issue_writes_failed(self):
        self.publish(issue(title="a\tb"))
        voice.tick(datetime.date(2026, 11, 28), fake_synth)
        with open(self.audio(DATE, "failed.txt")) as f:
            self.assertIn("refused the issue", f.read())

    def test_gives_up_after_max_attempts(self):
        self.publish(issue())

        def broken():
            raise MemoryError("killed")

        today = datetime.date(2026, 11, 28)
        for _ in range(voice.MAX_ATTEMPTS):
            self.assertEqual(voice.tick(today, broken), 1)
            self.assertFalse(os.path.exists(self.audio(DATE)))
        voice.tick(today, broken)
        with open(self.audio(DATE, "failed.txt")) as f:
            self.assertIn("gave up", f.read())

        # Moving the day aside, as the README says, renders it again.
        os.rename(self.audio(DATE), self.audio("redo"))
        self.assertEqual(voice.tick(today, fake_synth), 0)
        self.assertTrue(os.path.isfile(self.audio(DATE, "episode.mp3")))
        self.assertFalse(os.path.exists(self.audio(".attempts", DATE)))

    def test_retention(self):
        for d in ("2026-10-01", "2026-11-20", "notadate"):
            os.makedirs(self.audio(d))
            open(self.audio(d, "episode.mp3"), "wb").close()
            open(self.audio(d, "timings.json"), "w").close()
        voice.tick(datetime.date(2026, 11, 28), fake_synth)
        self.assertFalse(os.path.exists(self.audio("2026-10-01", "episode.mp3")))
        self.assertTrue(os.path.exists(self.audio("2026-10-01", "timings.json")))
        self.assertTrue(os.path.exists(self.audio("2026-11-20", "episode.mp3")))
        self.assertTrue(os.path.exists(self.audio("notadate", "episode.mp3")))

    def test_clears_leftover_espeak_copies(self):
        for d, name in (("tmpdead", "libespeak-ng.so"), ("tmpother", "notes.txt")):
            os.makedirs(os.path.join(self.tmp, d))
            open(os.path.join(self.tmp, d, name), "w").close()
        voice.tick(datetime.date(2026, 11, 28), fake_synth)
        self.assertFalse(os.path.exists(os.path.join(self.tmp, "tmpdead")))
        self.assertTrue(os.path.exists(os.path.join(self.tmp, "tmpother", "notes.txt")))

    def test_locked_tick_keeps_espeak_copies(self):
        os.makedirs(os.path.join(self.tmp, "tmplive"))
        open(os.path.join(self.tmp, "tmplive", "libespeak-ng.so"), "w").close()
        os.makedirs(voice.AUDIO_DIR)
        with open(self.audio(".voice.lock"), "w") as held:
            fcntl.flock(held, fcntl.LOCK_EX)
            self.assertEqual(voice.tick(datetime.date(2026, 11, 28), fake_synth), 0)
        self.assertTrue(os.path.exists(os.path.join(self.tmp, "tmplive", "libespeak-ng.so")))



def personal(items=None, digest=None, unfiltered=None):
    return {
        "date": DATE,
        "items": [{"headline": "Sam asked about Saturday", "text": "Reply by Friday."}] if items is None else items,
        "digest": [] if digest is None else digest,
        "unfiltered": [] if unfiltered is None else unfiltered,
    }


class PersonalBase(Base):
    def setUp(self):
        super().setUp()
        voice.PERSONAL_DIR = os.path.join(self.root, "personal")
        for name, value in (("PERSONAL", True), ("PERSONAL_WAIT_S", 90 * 60)):
            self.addCleanup(setattr, voice, name, getattr(voice, name))
            setattr(voice, name, value)

    def personal_file(self, name, body):
        d = os.path.join(voice.PERSONAL_DIR, "published", DATE)
        os.makedirs(d, exist_ok=True)
        with open(os.path.join(d, name), "w") as f:
            f.write(body)


class TestPersonal(PersonalBase):
    def test_parse_duration(self):
        # What Go's time.ParseDuration takes, within parsePersonalWait's 0 to 6h.
        for s, want in (("90m", 5400), ("1h30m", 5400), ("0s", 0), ("0", 0), ("-0", 0),
                        ("1.5h", 5400), (".5h", 1800), ("1h30m0.5s", 5400.5), ("500ms", 0.5),
                        ("250us", 0.00025), ("1\u00b5s", 1e-6), ("+6h", 21600), ("5h59m60s", 21600)):
            with self.subTest(s):
                self.assertAlmostEqual(voice.parse_duration(s), want)
        for bad in ("", "soon", "90", "1hh", ".h", "1d", "7h", "6h1s", "-1m", " 90m", "90 m"):
            with self.subTest(bad), self.assertRaises(ValueError):
                voice.parse_duration(bad)

    def test_personal_on(self):
        for raw, want in (("on", True), (" ON ", True), ("off", False), ("", False), ("Off", False)):
            self.assertIs(voice.personal_on(raw), want)
        for bad in ("true", "yes", "onn", "1"):
            with self.subTest(bad), self.assertRaises(ValueError):
                voice.personal_on(bad)

    def test_private_matches_personal_go(self):
        # The same cases as personal_test.go's TestCheckPrivate*.
        for s in ("Call 555.123.4567 now", "Call 555/123/4567 now", "Call (555) 123 - 4567 now",
                  "Order 12,345,678 shipped", "Call +44 20 7946 0958",
                  "Call \uff15\uff15\uff15\uff11\uff12\uff13\uff14\uff15\uff16\uff17",
                  "Order \u0661\u0662\u0663 is late", "See evil\uff0ecom for details",
                  "See evil\u3002com for details", "See evil\uff61com for details",
                  "See evil . com for details", "Write to x\uff20y", "Write to x\ufe6by",
                  "Call \u00a3555,123,4567", "Call \u00a3555 123 4567",
                  "Code ABC-123-XYZ", "Code A7K 92L Q4",
                  "Code \uff21\uff17\uff2b\uff19\uff12\uff2c"):
            self.assertTrue(voice.private(s), s)
        for s in ("Dinner with Sam at 7:30 on Saturday.",
                  "Your \u00a31,250 invoice from the plumber is due on December 8.",
                  "St. James Park match moved to 3pm.",
                  "The iPhone17 case ships Monday, order of 2 items.",
                  "Call the dentist on 0207 before Friday.",
                  "COVID-19 booster clinic on Dec 6, 2026 at 10:30.",
                  "Two tickets for 3pm, seats 14 and 15.",
                  "Room 4B on the 2nd floor, with Wi-Fi.",
                  "Pay the \u00a31,250.50 bill by the 8th.",
                  "Refund of \u00a31,250.50, then $12.99.",
                  "e.g. the A-level results, out on 13 August."):
            self.assertFalse(voice.private(s), s)

    def test_segments_put_your_day_first(self):
        segs = voice.segments(issue(), personal())
        self.assertEqual([s[0] for s in segs[:5]], ["intro", "personal_intro", "personal_item", "news_intro", "summary"])
        self.assertEqual(segs[0][1], "Good morning. This is your daily brief for Saturday the twenty-eighth of November.")
        self.assertEqual(segs[3][1], "Now the news. Rates hold.")
        empty = voice.segments(issue(), personal([]))
        self.assertEqual(empty[2][1], "Nothing in your mail needs you today.")

    def test_segments_read_the_digest_but_not_the_senders(self):
        segs = voice.segments(issue(), personal(
            digest=[{"headline": "Winter sale", "text": "Thirty percent off jackets."}],
            unfiltered=["Morning Brew"]))
        kinds = [s[0] for s in segs]
        self.assertEqual(kinds[:6], ["intro", "personal_intro", "personal_item", "digest_intro", "personal_item", "news_intro"])
        self.assertEqual(segs[4][1], "Winter sale. Thirty percent off jackets.")
        self.assertFalse(any("Morning Brew" in s[1] for s in segs))

    def test_render_times_your_day(self):
        _, _, t = voice.render(voice.segments(issue(), personal()), fake_synth())
        p = t["personal"]
        self.assertLess(p["start_ms"], p["end_ms"])
        self.assertLessEqual(p["end_ms"], t["sections"][0]["start_ms"])
        _, _, plain = voice.render(voice.segments(issue()), fake_synth())
        self.assertNotIn("personal", plain)

    def test_load_personal_refuses(self):
        path = os.path.join(self.root, "p.json")
        for body in (
            json.dumps(personal([{"headline": "x", "text": "mail sam@example.com"}])),
            json.dumps(personal([{"headline": "x", "text": "call 07700 900123"}])),
            json.dumps(personal([{"headline": "x", "text": "code A7K92LQ"}])),
            json.dumps(personal([{"headline": "x", "text": "y", "url": "z"}])),
            json.dumps(personal(digest=[{"headline": "Sale", "text": "shop at deals.example"}])),
            json.dumps({k: v for k, v in personal().items() if k != "digest"}),
            json.dumps(dict(personal(), date="2026-11-27")),
            "not json",
        ):
            with open(path, "w") as f:
                f.write(body)
            with self.assertRaises(voice.BadIssue, msg=body):
                voice.load_personal(path, DATE)

    def test_waits_without_counting_an_attempt(self):
        self.publish(issue())
        today = datetime.date(2026, 11, 28)
        voice.tick(today, fake_synth)
        self.assertFalse(os.path.exists(self.audio(DATE)))
        self.assertFalse(os.path.exists(self.audio(".attempts", DATE)))
        self.personal_file("personal.json", json.dumps(personal()))
        voice.tick(today, fake_synth)
        with open(self.audio(DATE, "timings.json")) as f:
            self.assertIn("personal", json.load(f))

    def test_wait_runs_out(self):
        self.publish(issue())
        old = time_ago(2 * 3600)
        os.utime(os.path.join(voice.ISSUES_DIR, "published", DATE, "script.json"), (old, old))
        voice.tick(datetime.date(2026, 11, 28), fake_synth)
        with open(self.audio(DATE, "timings.json")) as f:
            self.assertNotIn("personal", json.load(f))

    def test_failed_or_refused_goes_without(self):
        for name, body in (("failed.txt", "gave up"), ("personal.json", "{}")):
            with self.subTest(name):
                shutil.rmtree(voice.AUDIO_DIR, ignore_errors=True)
                shutil.rmtree(voice.PERSONAL_DIR, ignore_errors=True)
                self.publish(issue())
                self.personal_file(name, body)
                voice.tick(datetime.date(2026, 11, 28), fake_synth)
                with open(self.audio(DATE, "timings.json")) as f:
                    self.assertNotIn("personal", json.load(f))

    def test_off_ignores_the_file(self):
        voice.PERSONAL = False
        self.publish(issue())
        self.personal_file("personal.json", json.dumps(personal()))
        voice.tick(datetime.date(2026, 11, 28), fake_synth)
        with open(self.audio(DATE, "timings.json")) as f:
            self.assertNotIn("personal", json.load(f))


def time_ago(seconds):
    import time
    return time.time() - seconds


class TestPruneRecords(Base):
    TODAY = datetime.date(2026, 11, 28)  # cutoff with 30 days: 2026-10-29

    def setUp(self):
        super().setUp()
        self.addCleanup(setattr, voice, "RECORD_RETENTION_RAW", voice.RECORD_RETENTION_RAW)
        voice.RECORD_RETENTION_RAW = "30"
        os.makedirs(voice.AUDIO_DIR)

    def put(self, *parts, data=b"x"):
        path = self.audio(*parts)
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "wb") as f:
            f.write(data)
        return path

    def test_prunes_only_old_days_whose_issue_is_gone(self):
        # MP3s kept for ever: a day that still has one is left alone.
        self.addCleanup(setattr, voice, "RETENTION_DAYS", voice.RETENTION_DAYS)
        voice.RETENTION_DAYS = 0
        old = self.put("2026-09-01", "timings.json")
        failed = self.put("2026-09-02", "failed.txt")
        with_mp3 = self.put("2026-09-03", "episode.mp3")
        killed_dir = self.put(".2026-09-04.tmp", "timings.json")
        killed_mp3 = self.put(".2026-09-04.mp3.tmp")
        attempts = self.put(".attempts", "2026-09-04")
        attempts_tmp = self.put(".attempts", "2026-09-04.tmp")
        issue_there = self.put("2026-09-05", "timings.json")
        self.publish(issue(date="2026-09-05"), date="2026-09-05")
        recent = self.put("2026-11-20", "timings.json")
        not_a_day = self.put("notes", "x")
        self.assertEqual(voice.tick(self.TODAY, fake_synth), 0)
        for path in (old, failed, killed_dir, killed_mp3, attempts, attempts_tmp):
            self.assertFalse(os.path.lexists(path), path)
        self.assertFalse(os.path.lexists(self.audio("2026-09-01")))
        for path in (with_mp3, issue_there, recent, not_a_day, self.audio(".voice.lock")):
            self.assertTrue(os.path.exists(path), path)

    def test_a_link_is_removed_not_followed(self):
        outside = os.path.join(self.root, "outside")
        os.makedirs(outside)
        keep = os.path.join(outside, "keep.txt")
        open(keep, "w").close()
        os.symlink(outside, self.audio("2026-09-01"))
        os.makedirs(self.audio(".attempts"))
        os.symlink(keep, self.audio(".attempts", "2026-09-01"))
        voice.tick(self.TODAY, fake_synth)
        self.assertFalse(os.path.lexists(self.audio("2026-09-01")))
        self.assertFalse(os.path.lexists(self.audio(".attempts", "2026-09-01")))
        self.assertTrue(os.path.exists(keep))

    def test_zero_keeps_everything(self):
        voice.RECORD_RETENTION_RAW = "0"
        old = self.put("2026-01-01", "timings.json")
        self.assertEqual(voice.tick(self.TODAY, fake_synth), 0)
        self.assertTrue(os.path.exists(old))

    def test_a_bad_value_deletes_nothing_and_fails_the_tick(self):
        old = self.put("2026-01-01", "timings.json")
        for raw in ("7", "29", "3651", "-30", "a year"):
            voice.RECORD_RETENTION_RAW = raw
            self.assertEqual(voice.tick(self.TODAY, fake_synth), 1, raw)
            self.assertTrue(os.path.exists(old), raw)

    def test_never_renders_a_day_twice(self):
        """The day is rendered, then time runs on past both retentions with a
        tick a day, the writer deleting the issue at the cutoff or a week
        late. It is never rendered again, and its audio is there whenever its
        issue is."""
        voice.LOOKBACK_DAYS, real = 7, voice.LOOKBACK_DAYS
        self.addCleanup(setattr, voice, "LOOKBACK_DAYS", real)
        script = os.path.join(voice.ISSUES_DIR, "published", DATE)
        for lag in (0, 7):
            shutil.rmtree(voice.AUDIO_DIR)
            os.makedirs(voice.AUDIO_DIR)
            self.publish(issue())
            renders = []

            def counting():
                renders.append(1)
                return fake_synth()

            for k in range(0, 120):
                today = self.TODAY + datetime.timedelta(days=k)
                writer_cutoff = (today - datetime.timedelta(days=30 + lag)).isoformat()
                if os.path.exists(script) and DATE < writer_cutoff:
                    shutil.rmtree(script)
                self.assertEqual(voice.tick(today, counting), 0)
                if os.path.exists(script):
                    self.assertTrue(os.path.isdir(self.audio(DATE)), (lag, k))
            self.assertEqual(len(renders), 1, lag)
            self.assertFalse(os.path.lexists(self.audio(DATE)), lag)

if __name__ == "__main__":
    unittest.main()
