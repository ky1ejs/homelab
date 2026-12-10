"""brief-voice: read each published issue aloud with Kokoro, offline.

One tick of the voice job, run by supercronic every few minutes in the
brief-voice container. That container has no network and no credentials: it
runs third-party ML code (onnxruntime, phonemizer, espeak-ng) over text that
the open web influenced, so it is given nothing worth taking and no way to
send anything anywhere. Its only output is /audio/<date>/, which the
publisher checks again before it trusts any of it.

With the personal section on (BRIEF_PERSONAL=on), an episode opens with "your
day", from /personal/published/<date>/personal.json, which brief-personal
writes from the reader's mail. The job waits up to PERSONAL_WAIT after the
issue for it, and goes without it when it is late, failed or refused.

For each recent day with a published issue and no audio yet, it writes:

  episode.mp3    the brief, read aloud
  timings.json   where each section and item starts and ends, in
                 milliseconds, from sample counts; the publisher turns this
                 into Spotify chapters and in-player links

into /audio/.<date>.tmp/ and renames that to /audio/<date>/, so the publisher
never sees half an episode. A day that fails MAX_ATTEMPTS times gets
/audio/<date>/failed.txt instead, and the email says there is no podcast.

Each episode.mp3 goes after AUDIO_RETENTION_DAYS. The rest of a day goes
after RECORD_RETENTION_DAYS, once its issue is gone: see prune_records().

Run it with `python -I`: isolated mode, so nothing in the working directory or
the environment can put a module ahead of the real ones.
"""

import datetime
import fcntl
import glob
import json
import os
import re
import shutil
import sys
import tempfile
import time
import unicodedata

ISSUES_DIR = os.environ.get("ISSUES_DIR", "/issues")
AUDIO_DIR = os.environ.get("AUDIO_DIR", "/audio")
MODEL_DIR = os.environ.get("KOKORO_DIR", "/opt/kokoro")
VOICE = os.environ.get("BRIEF_VOICE", "af_heart")
SPEED = float(os.environ.get("BRIEF_VOICE_SPEED", "1.0"))
LOOKBACK_DAYS = int(os.environ.get("LOOKBACK_DAYS", "2"))
RETENTION_DAYS = int(os.environ.get("AUDIO_RETENTION_DAYS", "30"))
PERSONAL_DIR = os.environ.get("PERSONAL_DIR", "/personal")


_DURATION = re.compile(r"[-+]?(?:(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:ns|us|\u00b5s|\u03bcs|ms|s|m|h))+")
_DURATION_PART = re.compile(r"([0-9]*(?:\.[0-9]*)?)(ns|us|\u00b5s|\u03bcs|ms|s|m|h)")
_UNIT_S = {"ns": 1e-9, "us": 1e-6, "\u00b5s": 1e-6, "\u03bcs": 1e-6, "ms": 1e-3,
           "s": 1, "m": 60, "h": 3600}
MAX_PERSONAL_WAIT_S = 6 * 3600


def parse_duration(s):
    """PERSONAL_WAIT, read as Go's time.ParseDuration reads it for the
    publisher ("90m", "1.5h", "1h30m", "500ms", "0"), from 0 to 6h like
    parsePersonalWait. Returns seconds. Both jobs read the same value, so
    this accepts and refuses what the publisher does."""
    if s in ("0", "+0", "-0"):
        return 0.0
    if not _DURATION.fullmatch(s):
        raise ValueError(f"PERSONAL_WAIT must be a duration from 0 to 6h, like 90m: {s!r}")
    total = sum(float(n) * _UNIT_S[u] for n, u in _DURATION_PART.findall(s.lstrip("+-")))
    if s.startswith("-") and total != 0:
        total = -total
    if total < 0 or total > MAX_PERSONAL_WAIT_S:
        raise ValueError(f"PERSONAL_WAIT must be a duration from 0 to 6h, like 90m: {s!r}")
    return total


def personal_on(raw):
    """BRIEF_PERSONAL, read as main.go's personalOn reads it: anything but on
    or off is refused, so a typo cannot quietly turn the section off here
    while the publisher refuses to start."""
    v = raw.strip().lower()
    if v == "on":
        return True
    if v in ("off", ""):
        return False
    raise ValueError(f"BRIEF_PERSONAL must be on or off: {raw!r}")


PERSONAL = personal_on(os.environ.get("BRIEF_PERSONAL", "off"))
PERSONAL_WAIT_S = parse_duration(os.environ.get("PERSONAL_WAIT", "") or "90m")


# Checked in tick(), not here, so a bad value stops only the cleanup.
RECORD_RETENTION_RAW = os.environ.get("RECORD_RETENTION_DAYS", "") or "365"
# records.go's minRecordRetentionDays and maxRecordRetentionDays.
MIN_RECORD_RETENTION_DAYS = 30
MAX_RECORD_RETENTION_DAYS = 3650

MAX_ATTEMPTS = 3

ISSUE_KEYS = {"date", "title", "summary", "sections"}
SECTION_KEYS = {"title", "items"}
ITEM_KEYS = {"headline", "text", "source", "url"}
MAX_ISSUE_BYTES = 256 << 10
# A little above issue.go's maxSpoken (18,000), so that the Go side is the one
# that refuses an over-long issue and says why. This one is only the bound on
# how long a render can run.
MAX_SPOKEN = 20000

PERSONAL_KEYS = {"date", "items", "digest", "unfiltered"}
PERSONAL_ITEM_KEYS = {"headline", "text"}
MAX_PERSONAL_BYTES = 32 << 10
# A little above personal.go's limits, for the reason MAX_SPOKEN is. The
# "unfiltered" senders are for the email only and are never read aloud.
MAX_PERSONAL_ITEMS = 10
MAX_DIGEST_ITEMS = 12
MAX_PERSONAL_SPOKEN = 9000
# personal.go's checkPrivate, again: personal.sh already refused a file that
# fails it, so this only matters if something else wrote the file. What the
# reader's mail holds that a summary never needs: addresses, links, domains,
# long numbers and codes.
_PRIVATE = [
    re.compile(r"@"),
    re.compile(r"://|www\.", re.IGNORECASE),
    re.compile(r"[A-Za-z0-9-](?:\.| \. )[A-Za-z]{2,}"),
]
_LONG_NUMBER = re.compile(r"[0-9](?:[ .,/()+-]{0,3}[0-9]){5,}")
_MONEY = re.compile(r"[\u00a3$\u20ac][0-9]{1,3}(?:,[0-9]{3})*(?:\.[0-9]{2})?([^0-9.,]|[.,][^0-9]|[.,]?$)")
_CODES = [
    re.compile(r"[A-Za-z0-9]{6,}"),
    re.compile(r"[A-Za-z0-9]+(?:-[A-Za-z0-9]+)+"),
    re.compile(r"\b[A-Za-z]*[0-9][A-Za-z0-9]*(?: [A-Za-z]*[0-9][A-Za-z0-9]*)+\b", re.ASCII),
]
# personal.go's foldLookalikes: full-width and small forms of ASCII, and the
# other full stops, read as ASCII.
_FOLD = {c: c - 0xFEE0 for c in range(0xFF01, 0xFF5F)}
_FOLD.update({0x3002: ".", 0xFF61: ".", 0xFE52: ".", 0x2024: ".", 0xFE6B: "@",
              0xFE50: ",", 0xFE63: "-"})

DATE_RE = re.compile(r"^[0-9]{4}-[0-9]{2}-[0-9]{2}$")

# Pauses, in milliseconds, after each kind of line.
PAUSE = {"intro": 700, "summary": 1200, "section": 600, "item": 900, "outro": 0,
         "personal_intro": 600, "personal_item": 900, "digest_intro": 600,
         "news_intro": 900}


def log(msg):
    print(f"brief-voice: {msg}", file=sys.stderr, flush=True)


def valid_date(s):
    if not isinstance(s, str) or not DATE_RE.match(s):
        return False
    try:
        datetime.date.fromisoformat(s)
    except ValueError:
        return False
    return True


class BadIssue(Exception):
    pass


def _str(obj, key, limit):
    v = obj.get(key)
    if not isinstance(v, str) or not v or len(v) > limit:
        raise BadIssue(f"{key} is missing, not text, or over {limit} characters")
    if any(c < " " or c == "\x7f" for c in v):
        raise BadIssue(f"{key} holds a control character")
    return v


def load_issue(path, date):
    """Read and check an issue, defensively and independently of issue.go.

    This is not a second copy of the Go validator. It checks only what this
    job relies on: the shape it walks, plain text, and a bound on how much it
    will read aloud. Links are not read aloud and not checked here.
    """
    with open(path, "rb") as f:
        raw = f.read(MAX_ISSUE_BYTES + 1)
    if len(raw) > MAX_ISSUE_BYTES:
        raise BadIssue("file too large")
    try:
        issue = json.loads(raw.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError):
        raise BadIssue("not UTF-8 JSON")
    # Exact key sets at every level, as issue.go's exactKeys checks: the Go
    # reader matches keys without regard to case, so a "Text" beside a "text"
    # would otherwise be read as one thing there and another here.
    if not isinstance(issue, dict) or set(issue) != ISSUE_KEYS:
        raise BadIssue("not an issue")
    if issue["date"] != date:
        raise BadIssue("issue is for another day")
    spoken = len(_str(issue, "title", 200)) + len(_str(issue, "summary", 1000))
    sections = issue["sections"]
    if not isinstance(sections, list) or not 1 <= len(sections) <= 12:
        raise BadIssue("sections")
    for s in sections:
        if not isinstance(s, dict) or set(s) != SECTION_KEYS or not isinstance(s["items"], list) \
                or not 1 <= len(s["items"]) <= 12:
            raise BadIssue("section shape")
        spoken += len(_str(s, "title", 100))
        for it in s["items"]:
            if not isinstance(it, dict) or set(it) != ITEM_KEYS:
                raise BadIssue("item shape")
            spoken += len(_str(it, "headline", 200)) + len(_str(it, "text", 2000))
    if spoken > MAX_SPOKEN:
        raise BadIssue(f"{spoken} characters to read, the most is {MAX_SPOKEN}")
    return issue


def _code_like(w):
    n = sum(1 for c in w if c not in " -")
    digits = sum(1 for c in w if "0" <= c <= "9")
    return n >= 6 and 3 <= digits < n


def private(s):
    s = s.translate(_FOLD)
    if any(ord(c) > 0x7F and unicodedata.category(c)[0] == "N" for c in s):
        return True
    if any(r.search(s) for r in _PRIVATE):
        return True
    if _LONG_NUMBER.search(_MONEY.sub(lambda m: "\u00a3" + m.group(1), s)):
        return True
    return any(_code_like(w) for r in _CODES for w in r.findall(s))


def load_personal(path, date):
    """Read and check brief-personal's file, as defensively as load_issue.
    Raises BadIssue; the caller then goes without the section."""
    with open(path, "rb") as f:
        raw = f.read(MAX_PERSONAL_BYTES + 1)
    if len(raw) > MAX_PERSONAL_BYTES:
        raise BadIssue("personal file too large")
    try:
        pd = json.loads(raw.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError):
        raise BadIssue("personal file is not UTF-8 JSON")
    if not isinstance(pd, dict) or set(pd) != PERSONAL_KEYS or pd["date"] != date:
        raise BadIssue("not a personal file for this day")
    if not isinstance(pd["unfiltered"], list):
        raise BadIssue("personal unfiltered")
    spoken = 0
    for key, most in (("items", MAX_PERSONAL_ITEMS), ("digest", MAX_DIGEST_ITEMS)):
        items = pd[key]
        if not isinstance(items, list) or len(items) > most:
            raise BadIssue(f"personal {key}")
        for it in items:
            if not isinstance(it, dict) or set(it) != PERSONAL_ITEM_KEYS:
                raise BadIssue(f"personal {key} shape")
            for field, limit in (("headline", 200), ("text", 800)):
                v = _str(it, field, limit)
                if private(v):
                    raise BadIssue(f"personal {key} holds an address, link or number")
                spoken += len(v)
    if spoken > MAX_PERSONAL_SPOKEN:
        raise BadIssue("personal section too long")
    return pd


def personal_for(date, script_mtime, now):
    """The personal file for date, "wait", or None to go without it."""
    if not PERSONAL:
        return None
    d = os.path.join(PERSONAL_DIR, "published", date)
    if os.path.exists(os.path.join(d, "failed.txt")):
        log(f"{date}: the personal section failed; the episode goes without it")
        return None
    path = os.path.join(d, "personal.json")
    if os.path.isfile(path) and not os.path.islink(path):
        try:
            return load_personal(path, date)
        except (BadIssue, OSError) as e:
            log(f"{date}: refused the personal section ({e}); the episode goes without it")
            return None
    if now - script_mtime < PERSONAL_WAIT_S:
        return "wait"
    log(f"{date}: no personal section after {int(PERSONAL_WAIT_S // 60)} minutes; the episode goes without it")
    return None


_ORDINALS = (
    "first second third fourth fifth sixth seventh eighth ninth tenth eleventh twelfth "
    "thirteenth fourteenth fifteenth sixteenth seventeenth eighteenth nineteenth twentieth"
).split()


def ordinal_words(n):
    """1 -> "first", 28 -> "twenty-eighth". Days of the month only."""
    if 1 <= n <= 20:
        return _ORDINALS[n - 1]
    tens = {2: "twenty", 3: "thirty"}[n // 10]
    if n % 10 == 0:
        return {20: "twentieth", 30: "thirtieth"}[n]
    return f"{tens}-{_ORDINALS[n % 10 - 1]}"


def sentence(s):
    """End a line with a full stop if it has no closing punctuation, so the
    voice falls at the end of a headline rather than running on."""
    return s if s[-1] in ".!?…\"'”’" else s + "."


def segments(issue, personal=None):
    """The script, as (kind, text, marker) in reading order. marker is
    ("section", i), ("item", i, j), ("personal_start",), ("personal_end",) or
    None. With personal, "your day" comes before the news."""
    day = datetime.date.fromisoformat(issue["date"])
    when = f"{day.strftime('%A')} the {ordinal_words(day.day)} of {day.strftime('%B')}"
    if personal is None:
        out = [("intro", f"Good morning. This is your daily brief for {when}. {sentence(issue['title'])}", None)]
    else:
        out = [
            ("intro", f"Good morning. This is your daily brief for {when}.", None),
            ("personal_intro", "First, your day.", ("personal_start",)),
        ]
        for it in personal["items"]:
            out.append(("personal_item", f"{sentence(it['headline'])} {it['text']}", None))
        if not personal["items"]:
            out.append(("personal_item", "Nothing in your mail needs you today.", None))
        if personal["digest"]:
            out.append(("digest_intro", "From your digest.", None))
            for it in personal["digest"]:
                out.append(("personal_item", f"{sentence(it['headline'])} {it['text']}", None))
        out.append(("news_intro", f"Now the news. {sentence(issue['title'])}", ("personal_end",)))
    out.append(("summary", issue["summary"], None))
    for i, s in enumerate(issue["sections"]):
        out.append(("section", sentence(s["title"]), ("section", i)))
        for j, it in enumerate(s["items"]):
            out.append(("item", f"{sentence(it['headline'])} {it['text']}", ("item", i, j)))
    out.append(("outro", "That's the brief for today.", None))
    return out


def render(segs, synth):
    """Speak each segment with synth(text) -> (samples, rate) and join them
    with pauses. Returns (samples, rate, timings) with timings in the shape
    timings.go reads."""
    import numpy as np  # here, so the unit tests need no numpy

    chunks, n, rate = [], 0, None
    sections = []
    personal = None
    for kind, text, marker in segs:
        samples, sr = synth(text)
        if rate is None:
            rate = sr
        elif sr != rate:
            raise RuntimeError("sample rate changed mid-episode")
        ms = lambda k: k * 1000 // rate  # noqa: E731
        start = n
        chunks.append(np.asarray(samples, dtype=np.float32))
        n += len(samples)
        if marker and marker[0] == "personal_start":
            personal = {"start_ms": ms(start)}
        elif marker and marker[0] == "personal_end":
            personal["end_ms"] = ms(start)
        elif marker and marker[0] == "section":
            sections.append({"start_ms": ms(start), "items": []})
        elif marker and marker[0] == "item":
            sections[marker[1]]["items"].append({"start_ms": ms(start), "end_ms": ms(n)})
        pause = rate * PAUSE[kind] // 1000
        if pause:
            chunks.append(np.zeros(pause, dtype=np.float32))
            n += pause
    audio = np.concatenate(chunks) if chunks else np.zeros(0, dtype=np.float32)
    timings = {"duration_ms": n * 1000 // rate, "sections": sections}
    if personal is not None:
        timings["personal"] = personal
    return audio, rate, timings


def lang_for(voice):
    # Kokoro voice names start with a language letter: a is American English,
    # b is British English (bf_emma, bm_george).
    return "en-gb" if voice.startswith("b") else "en-us"


def kokoro_synth():
    from kokoro_onnx import Kokoro

    k = Kokoro(os.path.join(MODEL_DIR, "kokoro-v1.0.onnx"), os.path.join(MODEL_DIR, "voices-v1.0.bin"))
    lang = lang_for(VOICE)
    return lambda text: k.create(text, voice=VOICE, speed=SPEED, lang=lang)


def write_mp3(path, samples, rate):
    import soundfile as sf

    sf.write(path, samples, rate, format="MP3", subtype="MPEG_LAYER_III")


def publish_dir(date, files):
    """Write files ({name: bytes}) as AUDIO_DIR/<date>/ in one rename.

    Either outcome ends the day's attempt count, so moving AUDIO_DIR/<date>/
    aside renders the day again from a count of zero."""
    final = os.path.join(AUDIO_DIR, date)
    tmp = os.path.join(AUDIO_DIR, f".{date}.tmp")
    shutil.rmtree(tmp, ignore_errors=True)
    os.makedirs(tmp)
    for name, data in files.items():
        with open(os.path.join(tmp, name), "wb") as f:
            f.write(data)
            f.flush()
            os.fsync(f.fileno())
    os.rename(tmp, final)
    try:
        os.remove(os.path.join(AUDIO_DIR, ".attempts", date))
    except FileNotFoundError:
        pass


def bump_attempts(date):
    """Count this attempt before it starts, so a render the kernel kills for
    memory still counts and the job cannot loop on one issue forever."""
    d = os.path.join(AUDIO_DIR, ".attempts")
    os.makedirs(d, exist_ok=True)
    path = os.path.join(d, date)
    try:
        with open(path) as f:
            n = int(f.read().strip() or 0)
    except (FileNotFoundError, ValueError):
        n = 0
    n += 1
    with open(path + ".tmp", "w") as f:
        f.write(str(n))
    os.replace(path + ".tmp", path)
    return n


def voice_day(date, make_synth):
    if os.path.exists(os.path.join(AUDIO_DIR, date)):
        return
    script = os.path.join(ISSUES_DIR, "published", date, "script.json")
    if not os.path.isfile(script):
        return  # not written yet, or the writer failed (failed.txt)
    # Before counting an attempt: waiting for "your day" is not a failure.
    personal = personal_for(date, os.path.getmtime(script), time.time())
    if personal == "wait":
        return
    attempt = bump_attempts(date)
    if attempt > MAX_ATTEMPTS:
        publish_dir(date, {"failed.txt": f"gave up after {MAX_ATTEMPTS} attempts\n".encode()})
        log(f"{date}: gave up after {MAX_ATTEMPTS} attempts")
        return
    try:
        issue = load_issue(script, date)
    except BadIssue as e:
        publish_dir(date, {"failed.txt": f"refused the issue: {e}\n".encode()})
        log(f"{date}: refused the issue: {e}")
        return
    log(f"{date}: rendering (attempt {attempt})")
    t0 = time.monotonic()
    samples, rate, timings = render(segments(issue, personal), make_synth())
    tmp_mp3 = os.path.join(AUDIO_DIR, f".{date}.mp3.tmp")
    write_mp3(tmp_mp3, samples, rate)
    try:
        with open(tmp_mp3, "rb") as f:
            mp3 = f.read()
    finally:
        os.remove(tmp_mp3)
    publish_dir(date, {"episode.mp3": mp3, "timings.json": json.dumps(timings).encode()})
    log(f"{date}: {timings['duration_ms'] // 1000}s of audio in {time.monotonic() - t0:.0f}s")


def retention(today):
    """Delete old episodes' MP3s. Only directories named as dates are
    touched, and only their episode.mp3: the small files stay until
    prune_records() takes them."""
    if RETENTION_DAYS <= 0:
        return
    cutoff = (today - datetime.timedelta(days=RETENTION_DAYS)).isoformat()
    for name in os.listdir(AUDIO_DIR):
        if valid_date(name) and name < cutoff:
            mp3 = os.path.join(AUDIO_DIR, name, "episode.mp3")
            if os.path.isfile(mp3) and not os.path.islink(mp3):
                os.remove(mp3)
                log(f"{name}: deleted the MP3 (older than {RETENTION_DAYS} days)")


def record_retention_days():
    """RECORD_RETENTION_DAYS as a number, or None when it is not 0 or a whole
    number from MIN_RECORD_RETENTION_DAYS to MAX_RECORD_RETENTION_DAYS."""
    raw = RECORD_RETENTION_RAW.strip()
    if not re.fullmatch(r"[0-9]{1,4}", raw):
        return None
    n = int(raw)
    if n != 0 and not MIN_RECORD_RETENTION_DAYS <= n <= MAX_RECORD_RETENTION_DAYS:
        return None
    return n


def _day_of(name):
    """The date an entry of AUDIO_DIR belongs to, or None: <date>/ (the day),
    .<date>.tmp/ and .<date>.mp3.tmp (a render that was killed)."""
    for prefix, suffix in (("", ""), (".", ".tmp"), (".", ".mp3.tmp")):
        if name.startswith(prefix) and name.endswith(suffix):
            date = name[len(prefix):len(name) - len(suffix)]
            if valid_date(date):
                return date
    return None


def _remove(path):
    """Delete a file, a link (not what it points at) or a directory tree."""
    if os.path.isdir(path) and not os.path.islink(path):
        shutil.rmtree(path)
    else:
        os.remove(path)


def prune_records(today, days):
    """Delete what this job keeps for days older than `days` whose issue is
    gone: AUDIO_DIR/<date>/ and its attempt count, and what a killed render
    left. records.go has the rule and why it can never make a job redo a day:
    every job acts on a day only while its issue exists, and only the writer
    deletes issues. A day whose episode.mp3 is still there is left to
    AUDIO_RETENTION_DAYS, which may keep MP3s longer or for ever."""
    if days == 0:
        return
    cutoff = (today - datetime.timedelta(days=days)).isoformat()

    def prunable(date):
        return date is not None and date < cutoff and \
            not os.path.lexists(os.path.join(ISSUES_DIR, "published", date))

    gone = 0
    for name in sorted(os.listdir(AUDIO_DIR)):
        date = _day_of(name)
        if not prunable(date):
            continue
        path = os.path.join(AUDIO_DIR, name)
        if name == date and not os.path.islink(path) and os.path.lexists(os.path.join(path, "episode.mp3")):
            continue
        _remove(path)
        gone += 1
    attempts = os.path.join(AUDIO_DIR, ".attempts")
    if os.path.isdir(attempts) and not os.path.islink(attempts):
        for name in sorted(os.listdir(attempts)):
            date = name[:-len(".tmp")] if name.endswith(".tmp") else name
            if valid_date(date) and prunable(date):
                _remove(os.path.join(attempts, name))
                gone += 1
    if gone:
        log(f"deleted {gone} record(s) older than {days} days")


def clear_espeak_copies():
    """Delete the espeak-ng copies that killed renders left behind.

    phonemizer copies libespeak-ng.so into a fresh temp dir for each espeak
    backend it creates and deletes the copy when the process exits. A render
    the kernel kills for memory never gets there, and brief-voice's temp
    mount is 16 MB and lasts as long as the container, so the copies would
    pile up until every render fails. Called under the voice lock, before
    the model loads, so no render of ours owns one."""
    for lib in glob.glob(os.path.join(tempfile.gettempdir(), "tmp*", "libespeak-ng.so")):
        shutil.rmtree(os.path.dirname(lib), ignore_errors=True)


def tick(today, make_synth=kokoro_synth):
    os.makedirs(AUDIO_DIR, exist_ok=True)
    with open(os.path.join(AUDIO_DIR, ".voice.lock"), "w") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            log("a render is still running; skipping this tick")
            return 0
        clear_espeak_copies()
        failed = 0
        for back in range(LOOKBACK_DAYS - 1, -1, -1):
            date = (today - datetime.timedelta(days=back)).isoformat()
            try:
                voice_day(date, make_synth)
            except Exception as e:  # noqa: BLE001 - one day's failure must not stop the next
                log(f"{date}: render failed: {type(e).__name__}: {e}")
                failed += 1
        retention(today)
        days = record_retention_days()
        if days is None:
            log(f"RECORD_RETENTION_DAYS must be 0, or a whole number from {MIN_RECORD_RETENTION_DAYS} "
                f"to {MAX_RECORD_RETENTION_DAYS}, not {RECORD_RETENTION_RAW!r}; deleting no old records")
            failed += 1
        else:
            try:
                prune_records(today, days)
            except OSError as e:
                log(f"deleting old records: {e}")
                failed += 1
        return 1 if failed else 0


def self_test():
    """Read one sentence with the real model and write it as MP3. The image
    build runs this, so a model, a wheel and espeak-ng that do not work
    together fail the build rather than the first morning."""
    samples, rate = kokoro_synth()("This is a test of the daily brief.")
    fd, path = tempfile.mkstemp(suffix=".mp3")
    os.close(fd)
    try:
        write_mp3(path, samples, rate)
        size = os.path.getsize(path)
    finally:
        os.remove(path)
    if len(samples) < rate or size < 4096:
        log(f"self-test FAILED: {len(samples)} samples at {rate} Hz, {size} bytes of MP3")
        return 1
    log(f"self-test: {len(samples) / rate:.1f}s of audio, {size} bytes of MP3")
    return 0


if __name__ == "__main__":
    if sys.argv[1:] == ["--self-test"]:
        sys.exit(self_test())
    sys.exit(tick(datetime.date.today()))
