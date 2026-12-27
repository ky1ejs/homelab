# mac/diag-mcp/diskscan.py - what takes the mac studio's disk, and how its
# memory held up over the week: the disk and usage parts of the diagnostics
# connector's snapshot. ./mac-diag loads this as a module (its run-disk and
# run jobs) and decides when each part is due; this only measures.
#
# What it measures, and what it leaves out on purpose:
# - Disk: the APFS container's free space, each APFS volume's use (Data, Nix
#   Store, VM and the rest, so space outside the Data volume shows), local
#   snapshots, du totals for the folders in CATEGORIES, and the simulator
#   runtimes' sizes from simctl (their disk images are mounted, so du can't
#   size them). A category lists its children's names only when CATEGORIES
#   says "names": the Data volume's and the homes' top levels, CI VM images,
#   device support versions, cache folders, ~/code's top level and the
#   runtimes' platforms and versions. DerivedData, simulators, archives and
#   session worktrees are counted by age instead, because their names are
#   session and branch names, which stay on the mac studio. Any session can
#   name a folder, so a listed name must pass SAFE_NAME_RE, and ~/code lists
#   only CODE_NAMES; the rest add up to one "(other)" line.
# - Growth: each category's change since the scan before (add_growth, with
#   the sizes ./mac-diag kept from it).
# - Memory and disk headroom: a subset of `mac-usage report --json` for the
#   last REPORT_DAYS days: its verdicts and reasons, swap writes, the worst
#   day's minutes at memory pressure and what held memory then; and CI's
#   figures for the week and, day by day, for the last CI_HISTORY_DAYS.
# - Never: file names below the levels above, command lines, transcripts,
#   process arguments or anything from a session's files.
#
# ./ROUTINE.md's table names the setting that trims each category, so a new
# category is a new row there too; a test checks it.
#
# Python 3 standard library only, like mac/usage.

import datetime as dt
import json
import os
import plistlib
import re
import subprocess

# The memory and disk trend quoted from mac-usage.
REPORT_DAYS = 7
# CI's figures day by day, for the dashboard's graphs (api/ci-feed.yaml's
# history), from the same report.
CI_HISTORY_DAYS = 30
# Children listed per named category, largest first, and the smallest one
# worth a line.
TOP_CHILDREN = 8
MIN_CHILD_GB = 0.5
# Age buckets for counted categories, by the newest modification seen near
# the top of each item (newest_mtime). An item whose age can't be read goes
# in "unknown", not in the oldest bucket.
AGE_BUCKETS = (("under_1d", 1), ("1_to_7d", 7), ("over_7d", None))
# Entries newest_mtime looks at per item, so a worktree's node_modules can't
# make the scan slow.
AGE_SCAN_ENTRIES = 400
# A parent's own space, outside its named children, gets a line in the
# summary from this size.
MIN_OWN_GB = 5.0

# --- Where things are --------------------------------------------------------

MAC_USAGE = "/run/current-system/sw/bin/mac-usage"
DATA_ROOT = "/System/Volumes/Data"
WORKER = "/Users/worker"
KYLEJS = "/Users/kylejs"

# key, label, path, how children are shown: "names", "ages" or None.
# A folder may sit inside another one's: `parent` says which, so totals are
# never added twice. ROUTINE.md's table says which setting trims each, so a
# new category is a new row there too.
#
# Sizes are du's, in GiB like df -g. du counts an APFS clone at full size,
# so the rows in LOGICAL, which hold clones of one image, overstate the disk
# they take and what deleting them would win; so do the rows above them.
CATEGORIES = (
    ("data-volume", "Data volume top level", DATA_ROOT, "names", None),
    ("worker-home", "worker's home", WORKER, "names", "data-volume"),
    ("kylejs-home", "kylejs's home", KYLEJS, "names", "data-volume"),
    ("tart-vms", "CI VM images and clones", WORKER + "/.tart/vms", "names", "worker-home"),
    ("tart-cache", "CI image pull cache", WORKER + "/.tart/cache", None, "worker-home"),
    ("colima", "Colima's VM disk", WORKER + "/.colima", None, "worker-home"),
    ("code", "worker's ~/code", WORKER + "/code", "names", "worker-home"),
    ("derived-data", "Xcode DerivedData", WORKER + "/Library/Developer/Xcode/DerivedData", "ages", "worker-home"),
    ("archives", "Xcode archives", WORKER + "/Library/Developer/Xcode/Archives", "ages", "worker-home"),
    ("device-support", "iOS device support", WORKER + "/Library/Developer/Xcode/iOS DeviceSupport", "names", "worker-home"),
    ("sim-devices", "Simulator devices", WORKER + "/Library/Developer/CoreSimulator/Devices", "ages", "worker-home"),
    ("sim-test-devices", "Test-run simulator clones", WORKER + "/Library/Developer/XCTestDevices", "ages", "worker-home"),
    ("sim-caches", "Simulator caches", WORKER + "/Library/Developer/CoreSimulator/Caches", None, "worker-home"),
    ("worker-caches", "worker's ~/Library/Caches", WORKER + "/Library/Caches", "names", "worker-home"),
    ("periphery", "Periphery cache", WORKER + "/Library/Caches/com.github.peripheryapp", None, "worker-caches"),
    ("ci-cache", "CI runner cache", WORKER + "/Library/Caches/ci", None, "worker-caches"),
    ("worker-logs", "worker's logs", WORKER + "/Library/Logs", None, "worker-home"),
    ("kylejs-caches", "kylejs's ~/Library/Caches", KYLEJS + "/Library/Caches", "names", "kylejs-home"),
    ("var-log", "/var/log", "/private/var/log", None, "data-volume"),
    ("var-folders", "Temporary folders", "/private/var/folders", None, "data-volume"),
)
# Swap lives on the VM volume, which apfs_info lists, not on Data.
LOGICAL = ("tart-vms", "tart-cache", "sim-test-devices")
# Session worktrees, counted per repo: <code>/<repo>/.claude/worktrees/*.
WORKTREES = (WORKER + "/code", ".claude/worktrees")
# The repos with a Remote Control server: the names in mac/claude/
# default.nix's `repos`, which a test checks. Only these get a worktrees
# row, because a repo's name goes into a public PR's finding key, and any
# session can make a folder under ~/code.
WORKTREE_REPOS = ("cut",)
# ~/code's children the scan may name; the rest are one "(other)" line.
CODE_NAMES = WORKTREE_REPOS + ("any", "codex", "salvage", ".builds", ".builds-config")
# Names the scan passes on at all. A session can name a folder anything,
# up to an instruction to the agent that reads the snapshot, so anything
# else is folded into "(other)".
SAFE_NAME_RE = re.compile(r"^[A-Za-z0-9._ +@()-]{1,64}$")
OTHER = "(other)"


# --- Small helpers -----------------------------------------------------------


def run(cmd, timeout=60):
    """A command's stdout, or "" when it fails."""
    try:
        r = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout)
    except (OSError, subprocess.TimeoutExpired):
        return ""
    return r.stdout if r.returncode == 0 else ""


def gb(kb):
    """KB to GiB, the unit df -g and the heartbeat use."""
    return None if kb is None else round(kb / 1024 / 1024, 1)


# --- Disk --------------------------------------------------------------------


def parse_du(s):
    """`du -k` lines to {path: KB}."""
    out = {}
    for line in s.splitlines():
        kb, _, path = line.partition("\t")
        if kb.strip().isdigit() and path:
            out[path] = int(kb)
    return out


DENIED = ("Operation not permitted", "Permission denied")


def count_denied(stderr):
    """Folders du couldn't read. Even root gets EPERM in privacy-protected
    folders without Full Disk Access, so a total can be short."""
    return sum(1 for line in stderr.splitlines() if any(d in line for d in DENIED))


def du_children(path, timeout=1800):
    """A folder's total, each child's, in KB, from one walk, and how many
    folders it couldn't read. -x stays on the folder's volume. du exits 1
    when it can't read a folder but still prints the rest, so that output
    is kept."""
    try:
        r = subprocess.run(["/usr/bin/du", "-xk", "-d", "1", path], capture_output=True, text=True, timeout=timeout)
    except (OSError, subprocess.TimeoutExpired):
        return None, {}, 0
    sizes = parse_du(r.stdout)
    total = sizes.pop(path, None)
    return total, {os.path.basename(p): kb for p, kb in sizes.items()}, count_denied(r.stderr)


def _mtime(path):
    try:
        return os.lstat(path).st_mtime
    except OSError:
        return None


def git_admin_files(path):
    """A worktree's .git is a file naming its admin folder, whose HEAD and
    index change when the worktree is used."""
    try:
        with open(os.path.join(path, ".git")) as f:
            line = f.readline().strip()
    except OSError:
        return []
    if not line.startswith("gitdir: "):
        return []
    gitdir = line[len("gitdir: "):]
    return [os.path.join(gitdir, n) for n in ("HEAD", "index", "logs/HEAD")]


def newest_mtime(path):
    """The newest mtime among an item, its children and grandchildren (up to
    AGE_SCAN_ENTRIES), and a worktree's git admin files. A folder's own mtime
    changes only when its own entries do, so a worktree or DerivedData folder
    in use for a week can still show its creation time; looking two levels
    down catches a new build log or a changed source folder. Still a guess:
    a change deeper down shows nowhere."""
    newest = _mtime(path)
    if newest is None:
        return None
    seen = 0
    paths = git_admin_files(path)
    try:
        kids = os.listdir(path)
    except OSError:
        kids = []
    for kid in kids:
        p = os.path.join(path, kid)
        paths.append(p)
        seen += 1
        if seen >= AGE_SCAN_ENTRIES:
            break
        if os.path.isdir(p) and not os.path.islink(p):
            try:
                grand = os.listdir(p)
            except OSError:
                continue
            for g in grand[:max(0, AGE_SCAN_ENTRIES - seen)]:
                paths.append(os.path.join(p, g))
                seen += 1
    for p in paths:
        t = _mtime(p)
        if t is not None and t > newest:
            newest = t
    return newest


def age_days(path, now):
    t = newest_mtime(path)
    return None if t is None else (now.timestamp() - t) / 86400


def by_age(children, base, now, age=age_days):
    """Counts and sizes per age bucket, plus "unknown". Takes names, returns
    none. Adds KB and converts once, so rounding doesn't build up."""
    names = [n for n, _ in AGE_BUCKETS] + ["unknown"]
    n = dict.fromkeys(names, 0)
    kb_in = dict.fromkeys(names, 0)
    for child, kb in children.items():
        d = age(os.path.join(base, child), now)
        if d is None:
            bucket = "unknown"
        else:
            bucket = next(name for name, limit in AGE_BUCKETS if limit is None or d < limit)
        n[bucket] += 1
        kb_in[bucket] += kb
    out = {name: {"n": n[name], "gb": gb(kb_in[name])} for name, _ in AGE_BUCKETS}
    if n["unknown"]:
        out["unknown"] = {"n": n["unknown"], "gb": gb(kb_in["unknown"])}
    return out


def top_names(children, allowed=None):
    """The largest children by name. A name that fails SAFE_NAME_RE, or is
    not in `allowed` when that is given, is folded into one OTHER line."""
    named, other = {}, 0
    for name, kb in children.items():
        if SAFE_NAME_RE.match(name) and name != OTHER and (allowed is None or name in allowed):
            named[name] = kb
        else:
            other += kb
    if other:
        named[OTHER] = other
    rows = sorted(named.items(), key=lambda kv: -kv[1])
    return [{"name": n, "gb": gb(kb)} for n, kb in rows[:TOP_CHILDREN] if gb(kb) >= MIN_CHILD_GB]


def short_path(path):
    return path.replace(WORKER, "~worker").replace(KYLEJS, "~kylejs")


def scan_category(key, label, path, show, parent, now, du=du_children, age=age_days):
    row = {"key": key, "label": label, "path": short_path(path)}
    if parent:
        row["parent"] = parent
    if key in LOGICAL:
        row["logical"] = True
    if not os.path.isdir(path):
        row["missing"] = True
        return row
    total, children, denied = du(path)
    row["gb"] = gb(total)
    row["n"] = len(children)
    if total is None:
        row["unreadable"] = True
    if denied:
        row["partial"] = denied
    if show == "names":
        row["top"] = top_names(children, CODE_NAMES if key == "code" else None)
    elif show == "ages":
        row["ages"] = by_age(children, path, now, age)
    return row


def scan_worktrees(now, du=du_children, age=age_days):
    """Session worktrees for each repo in WORKTREE_REPOS: counts and sizes by
    age, no names."""
    code, sub = WORKTREES
    rows = []
    for repo in WORKTREE_REPOS:
        path = os.path.join(code, repo, sub)
        if not os.path.isdir(path):
            continue
        total, children, denied = du(path)
        row = {"key": "worktrees", "label": "Session worktrees in %s" % repo,
               "repo": repo, "path": "~worker/code/%s/%s" % (repo, sub), "parent": "code",
               "gb": gb(total), "n": len(children), "ages": by_age(children, path, now, age)}
        if denied:
            row["partial"] = denied
        rows.append(row)
    return rows


PLATFORMS = (("iphone", "iOS"), ("appletv", "tvOS"), ("watch", "watchOS"), ("xr", "visionOS"))


def parse_runtimes(out):
    """Simulator runtimes from `simctl runtime list -j`: their disk images
    are mounted, so du can't size them, and simctl reports each one's size."""
    try:
        rts = json.loads(out)
    except ValueError:
        return None
    if not isinstance(rts, dict):
        return None
    kids = {}
    for r in rts.values():
        plat = (r.get("platformIdentifier") or "").lower()
        name = next((n for k, n in PLATFORMS if k in plat), "other")
        name = "%s %s" % (name, r.get("version") or "?")
        kids[name] = kids.get(name, 0) + int(r.get("sizeBytes") or 0) // 1024
    return {"key": "sim-runtimes", "label": "Simulator runtimes", "path": "simctl runtime list",
            "gb": gb(sum(kids.values())), "n": len(rts), "top": top_names(kids)}


def scan_runtimes():
    return parse_runtimes(run(["/usr/bin/xcrun", "simctl", "runtime", "list", "-j"], timeout=120))


def gib(n_bytes):
    return round(n_bytes / 1024 ** 3, 1)


def parse_apfs(plist_bytes):
    """The container that holds the Data volume: its size and free space,
    and each volume's use, from `diskutil apfs list -plist`, in GiB like du's
    and df -g's figures, so the alert lines and the totals compare."""
    try:
        p = plistlib.loads(plist_bytes)
    except Exception:  # noqa: BLE001 - any parse failure means no data
        return None
    for c in p.get("Containers", []):
        vols = c.get("Volumes", [])
        if not any("Data" in (v.get("Roles") or []) for v in vols):
            continue
        return {
            "container_gb": gib(c.get("CapacityCeiling", 0)),
            "free_gb": gib(c.get("CapacityFree", 0)),
            "volumes": sorted(({"name": v.get("Name"), "roles": v.get("Roles") or [],
                                "gb": gib(v.get("CapacityInUse", 0))} for v in vols),
                              key=lambda v: -v["gb"]),
        }
    return None


def apfs_info():
    try:
        r = subprocess.run(["/usr/sbin/diskutil", "apfs", "list", "-plist"], capture_output=True, timeout=60)
    except (OSError, subprocess.TimeoutExpired):
        return None
    return parse_apfs(r.stdout) if r.returncode == 0 else None


def count_snapshots():
    out = run(["/usr/bin/tmutil", "listlocalsnapshots", DATA_ROOT])
    return sum(1 for line in out.splitlines() if "com.apple" in line)


def scan(now, du=du_children, age=age_days):
    cats = [scan_category(*c, now=now, du=du, age=age) for c in CATEGORIES]
    cats += scan_worktrees(now, du=du, age=age)
    runtimes = scan_runtimes()
    if runtimes:
        cats.append(runtimes)
    return {"apfs": apfs_info(), "snapshots": count_snapshots(), "categories": cats}


def cat_id(row):
    return row["key"] + ("/" + row["repo"] if "repo" in row else "")


def add_growth(cats, previous, days=None):
    """Each category's change in GB since the scan before, and per day when
    the gap is known: a scan asked for comes sooner than the scheduled
    one, so the gap varies."""
    for row in cats:
        before = previous.get(cat_id(row))
        if row.get("gb") is not None and before is not None:
            row["growth_gb"] = round(row["gb"] - before, 1)
            if days:
                row["growth_gb_per_day"] = round(row["growth_gb"] / days, 2)


def add_own(cats):
    """On each category another sits inside: its own space, outside those
    children, so what no child names (salvage, the other caches) shows."""
    for row in cats:
        if row.get("gb") is None:
            continue
        kids = [r for r in cats if r.get("parent") == row["key"] and r.get("gb") is not None]
        if kids:
            row["own_gb"] = round(row["gb"] - sum(r["gb"] for r in kids), 1)


def leaves(cats):
    """Categories no other one names as its parent, largest first, plus a
    "<label>, other" line for a parent whose own space is MIN_OWN_GB or
    more: the ones worth acting on."""
    parents = {r.get("parent") for r in cats}
    rows = [r for r in cats if r["key"] not in parents and r.get("gb")]
    for r in cats:
        if r["key"] in parents and (r.get("own_gb") or 0) >= MIN_OWN_GB:
            rows.append({"key": r["key"], "label": r["label"] + ", other", "path": r["path"],
                         "gb": r["own_gb"], "own": True})
    return sorted(rows, key=lambda r: -r["gb"])


# --- Memory and the trend, from mac-usage ------------------------------------


def usage_summary(now):
    since = (now - dt.timedelta(days=REPORT_DAYS)).strftime("%Y-%m-%d")
    out = run([MAC_USAGE, "report", "--json", "--since", since, "--ci-days", str(CI_HISTORY_DAYS)], timeout=300)
    try:
        return pick_usage(json.loads(out))
    except ValueError:
        return None


# A repository as mac/usage's parse_ci_records keeps it: owner/name.
CI_REPO_RE = re.compile(r"^[A-Za-z0-9._-]{1,40}/[A-Za-z0-9._-]{1,100}$")
CI_RUNNER_KINDS = ("mac-studio", "github-macos", "github-linux")
CI_KIND_KEYS = ("jobs", "minutes", "failed", "never_ran", "wait_median_s", "wait_p90_s", "wait_max_s")
CI_REPO_KEYS = ("jobs", "minutes", "job_seconds", "provision_seconds", "with_result", "failed")
CI_DAY_REPO_KEYS = ("jobs", "job_minutes_mean", "job_minutes_p90", "with_result", "failed")
CI_DAY_KIND_KEYS = ("jobs", "failed", "wait_p90_s", "wait_max_s")
DATE_RE = re.compile(r"^[0-9]{4}-[0-9]{2}-[0-9]{2}$")


def number(v):
    return v if isinstance(v, (int, float)) and not isinstance(v, bool) else None


def ci_repo_name(name):
    return isinstance(name, str) and CI_REPO_RE.match(name) and ".." not in name


def pick_ci_daily(days):
    """mac-usage's day-by-day CI figures: for each day, its date, which
    sources cover it, each repository's numbers and Cut's by runner. Dates,
    booleans, numbers and repository names only."""
    out = []
    for d in days if isinstance(days, list) else []:
        if not (isinstance(d, dict) and isinstance(d.get("date"), str) and DATE_RE.match(d["date"])):
            continue
        row = {"date": d["date"]}
        for key in ("runner_record", "results", "github"):
            row[key] = d.get(key) is True
        repos = d.get("repositories") if isinstance(d.get("repositories"), dict) else {}
        row["repositories"] = {name: {k: number(r.get(k)) for k in CI_DAY_REPO_KEYS}
                               for name, r in sorted(repos.items())
                               if ci_repo_name(name) and isinstance(r, dict)}
        kinds = d.get("cut_by_runner") if isinstance(d.get("cut_by_runner"), dict) else {}
        row["cut_by_runner"] = {k: {key: number(kinds[k].get(key)) for key in CI_DAY_KIND_KEYS}
                                for k in CI_RUNNER_KINDS if isinstance(kinds.get(k), dict)}
        out.append(row)
    return out


def utc_time(v):
    """A time, rewritten here as UTC, or None: get_ci serves it to agents."""
    try:
        t = dt.datetime.fromisoformat(v.replace("Z", "+00:00"))
        t = t if t.tzinfo else t.replace(tzinfo=dt.timezone.utc)
        return t.astimezone(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    except (AttributeError, TypeError, ValueError):
        return None


def pick_ci(s):
    """The CI part of mac-usage's summary: Cut's jobs from GitHub by where
    they ran (the Studio, or GitHub's macOS runners as its fallback), with
    failures and queue waits, and each Studio entry's jobs, minutes and
    failures from the runner's own record. Numbers and repository names
    only: never a job's name, which is the speed table's key. The days are
    pick_ci_daily's, beside this as ci_daily, which get_ci leaves out."""
    ci = s.get("ci") or {}
    kinds = {}
    for k in CI_RUNNER_KINDS:
        o = ci.get(k)
        if isinstance(o, dict):
            kinds[k] = {key: number(o.get(key)) for key in CI_KIND_KEYS}
    repos = {}
    for name, o in ((s.get("ci_repos") or {}).get("repos") or {}).items():
        if ci_repo_name(name) and isinstance(o, dict):
            r = {key: number(o.get(key)) for key in CI_REPO_KEYS}
            if r["jobs"]:
                r["job_minutes_mean"] = round((r["job_seconds"] or 0) / r["jobs"] / 60, 1)
                r["provision_minutes_mean"] = round((r["provision_seconds"] or 0) / r["jobs"] / 60, 1)
            repos[name] = r
    # How old Cut's GitHub figures are: the collector that fetches them runs
    # only while worker is logged in, so without these a stopped fetch
    # would read as a quiet week.
    # When the runners' own record begins: until it is a week old, the
    # repository table covers fewer days than Cut's figures from GitHub.
    first = utc_time((s.get("ci_repos") or {}).get("first_record"))
    return {"cut_by_runner": kinds, "by_repository": repos,
            "record_started_at": first,
            "results_started_at": utc_time((s.get("ci_repos") or {}).get("first_result")),
            "cut_data_age_hours": number(s.get("ci_age_hours")),
            "cut_data_stale": s.get("ci_stale") if isinstance(s.get("ci_stale"), bool) else None}


def pick_usage(s):
    """The part of mac-usage's summary the snapshot needs: no session names."""
    h = s.get("headroom") or {}
    host = s.get("host") or {}

    def groups(b):
        return None if not b else {k: b.get(k) for k in ("t", "pressure", "swap_gb", "free_pct", "groups_gb", "ci_vms", "sims_booted", "claude_procs")}

    return {
        "memory": h.get("memory"),
        "memory_why": h.get("memory_why"),
        "disk": h.get("disk"),
        "disk_why": h.get("disk_why"),
        "disk_gb_per_day": h.get("disk_gb_per_day"),
        "disk_free_min_gb": h.get("disk_free_min_gb"),
        "swap_written_per_day_gb": h.get("swap_written_per_day_gb"),
        "worst_day": h.get("worst_day"),
        "worst_day_not_normal_min": h.get("worst_day_not_normal_min"),
        "mem_total_gb": h.get("mem_total_gb"),
        "at_peak": groups(h.get("at_peak")),
        "at_worst": groups(h.get("at_worst")),
        "cpu_busy_p95": host.get("cpu_busy_p95"),
        "mem_used_max_gb": host.get("mem_used_max_gb"),
        "ci": pick_ci(s),
        "ci_daily": pick_ci_daily(s.get("ci_daily")),
    }


