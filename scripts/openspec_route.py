#!/usr/bin/env python3
"""Routing and lock decisions for scripts/openspec-*.sh. Never writes to git.

WORK is a whole change (`pbx-voicemail`) or one task of it (`pbx-voicemail/2.7`).

  names WORK                      print its lock key and its branch
  tier REF WORK                   print its tier (a task's own tag wins)
  title REF WORK                  print a PR title
  directories REF WORK            print the change's directories, one per line
  open FILE WORK                  print unticked tasks of a tasks.md that WORK must tick
  check TIER AGENT MODEL          exit 3 if routing.yaml refuses the pair
  available REF WORK AGENT ARRANGED  exit 4 if someone holds it (ARRANGED: 1 or 0)
  others REF AGENT KEY            print other agents' live work, one per line
  next REF TIER                   list the changes and tasks that can be claimed
  auditors MODEL                  audit models of a different family
  lock WORK TIER AGENT MODEL MODE print a new lock as JSON
  touch REF WORK [STATUS]         print the lock with a new heartbeat (and status)
  handoff REF WORK AGENT MODEL    print the lock with a new owner and heartbeat
  field REF WORK NAME             print one field of the lock
  board REF LOCKJSON STATE [MIGRATIONS PROTO]
                                  print docs/WORKBOARD.md with the lock's row set to
                                  STATE, or without it if STATE is `delete`
  restore REF LOCKJSON OLDREF     print docs/WORKBOARD.md with the lock's row as in OLDREF
"""
import json
import pathlib
import re
import subprocess
import sys
from datetime import datetime, timezone

try:
    import yaml
except ImportError:
    sys.exit("openspec: PyYAML is required (python3 -m pip install pyyaml, or your distro's package)")

ROOT = pathlib.Path(__file__).resolve().parent.parent
ROUTING = yaml.safe_load((ROOT / "openspec/routing.yaml").read_text())
CLAIMABLE = ("heavy", "standard")
TASK = r"\d+\.\d+[a-z]?"


def split(work):
    change, _, task = work.partition("/")
    if not re.fullmatch(r"[a-z0-9][a-z0-9-]*", change) or (task or "/" in work) and not re.fullmatch(TASK, task):
        die(f"'{work}' is not <change-id> or <change-id>/<task>", 2)
    return change, task


def key(work):
    change, task = split(work)
    return f"{change}-{task.replace('.', '-')}" if task else change


def branch(work):
    # Helper branches of a workboard change are change/<name>-<slice>.
    return f"change/{key(work)}" if split(work)[1] else f"feat/{work}"


def task_ids(text):
    """'1.1 & 1.3-1.5' -> {1.1, 1.3, 1.4, 1.5}"""
    ids = set()
    for m in re.finditer(rf"({TASK})(?:\s*[–-]\s*({TASK}))?", text):
        ids.add(m.group(1))
        if m.group(2):
            ids.add(m.group(2))
            (a, b), (c, d) = (re.match(r"(\d+)\.(\d+)", x).groups() for x in m.groups())
            if a == c:
                ids.update(f"{a}.{n}" for n in range(int(b), int(d) + 1))
    return ids


def tasks(ref, change):
    """Every task as (id, ticked, tag, text)."""
    found = []
    for m in re.finditer(rf"^\s*- \[([ x])\] ({TASK})\s+(.*)$", show(ref, f"openspec/changes/{change}/tasks.md") or "", re.M):
        tag = re.match(r"\[(heavy|standard)\]\s*", m.group(3))
        found.append((m.group(2), m.group(1) == "x", tag and tag.group(1), m.group(3)[tag.end() if tag else 0:]))
    return found


def committed(change, *revs):
    """Tasks named by '<change> <tasks>: ...' commit subjects in revs."""
    ids = set()
    for line in (git("log", "--no-merges", "--format=%s", "--fixed-strings", f"--grep={change} ", *revs) or "").splitlines():
        m = re.match(rf"{re.escape(change)} ([^:]*):", line)
        if m:
            ids |= task_ids(m.group(1))
    return ids


def in_flight(ref, change):
    """Tasks with commits pushed to a branch that is not merged yet."""
    return committed(change, "--remotes=origin", "--not", ref)


def die(message, code=1):
    print(f"openspec: {message}", file=sys.stderr)
    sys.exit(code)


def git(*args):
    r = subprocess.run(["git", "-C", str(ROOT), *args], capture_output=True, text=True)
    return r.stdout if r.returncode == 0 else None


def show(ref, path):
    return git("show", f"{ref}:{path}")


def norm(name):
    name = re.sub(r"\s+", "-", name.strip().lower())
    name = re.sub(r"(?<=\d)-(?=\d)", ".", name)
    return ROUTING.get("aliases", {}).get(name, name)


def frontmatter(ref, change):
    text = show(ref, f"openspec/changes/{change}/proposal.md")
    if text is None:
        die(f"no openspec/changes/{change}/proposal.md on {ref}")
    m = re.match(r"---\n(.*?)\n---\n", text, re.S)
    try:
        meta = (yaml.safe_load(m.group(1)) if m else None) or {}
    except yaml.YAMLError as e:
        die(f"{change}: proposal.md frontmatter is not valid YAML: {e}")
    if meta.get("tier") not in CLAIMABLE or not isinstance(meta.get("directories"), list):
        die(f"{change}: proposal.md needs frontmatter with 'tier: heavy|standard' and 'directories: [...]'")
    return meta


def lock(ref, work):
    text = show(ref, f"openspec/locks/{key(work)}.lock.json")
    return json.loads(text) if text else None


def age_hours(stamp):
    then = datetime.fromisoformat(stamp.replace("Z", "+00:00"))
    return (datetime.now(timezone.utc) - then).total_seconds() / 3600


def stale(lk):
    # Work that is in review waits for its reviewer; it never goes stale.
    return lk["status"] == "in_progress" and age_hours(lk["heartbeat_at"]) > ROUTING["lock_ttl_hours"]


def board(ref, section):
    """Rows of one docs/WORKBOARD.md table as (change, agent, last column, first column)."""
    rows, inside = [], False
    for line in (show(ref, "docs/WORKBOARD.md") or "").splitlines():
        if line.startswith("## "):
            inside = line.startswith(f"## {section}")
        elif inside and line.startswith("|"):
            cells = [c.strip() for c in line.strip("|").split("|")]
            m = re.match(r"`([^`]+)`", cells[0])
            if m and len(cells) > 2:
                rows.append((m.group(1), cells[1].replace("*", "").split("(")[0].strip(), cells[-1], cells[0]))
    return rows


def held(lk):
    return (f"{lk['status']} by {lk['owner_agent']} ({lk['model']}), "
            f"heartbeat {age_hours(lk['heartbeat_at']):.1f}h ago")


def owner(ref, change):
    """The agent with the change's workboard claim, if any."""
    return next((agent for name, agent, *_ in board(ref, "Active claims") if name == change), None)


def blocker(ref, work, flight=None):
    """Why nobody can claim this now, or None."""
    change, task = split(work)
    lk = lock(ref, work)
    if lk and not stale(lk):
        return held(lk)
    if not task:
        who = owner(ref, change)
        # The row of a stale lock is replaced with the lock.
        return f"claimed by {who} on docs/WORKBOARD.md; take single tasks ({change}/<task>)" if who and not lk else None
    if not owner(ref, change):
        return f"nobody holds {change} yet; claim the whole change"
    row = next((r for r in tasks(ref, change) if r[0] == task), None)
    if not row:
        return "no such task in tasks.md"
    if row[1]:
        return "already ticked"
    if lk:
        return None  # a takeover: the row and the branch are the stale lock's
    for name, agent, _, cell in board(ref, "Task locks"):
        if name == change and task in task_ids(cell.split("`", 2)[2].split("(")[0]):
            return f"locked by {agent} on docs/WORKBOARD.md"
    if task in (in_flight(ref, change) if flight is None else flight):
        return "already on a pushed branch that is not merged"
    return None


def matches(entry, agent, model):
    if "/" in entry:
        a, m = entry.split("/", 1)
        return norm(a) == agent and norm(m) == model
    return norm(entry) in (agent, model)


def check(tier, agent, model):
    cfg, a, m = ROUTING["tiers"][tier], norm(agent), norm(model)
    if any(matches(e, a, m) for e in cfg["denied"]):
        why = "is too heavy for" if tier == "standard" else "is denied for"
    elif any(matches(e, a, m) for e in cfg["allowed"]):
        return
    else:
        why = "is not allowed to claim"
    die(f"REFUSED: {agent} ({model}) {why} a '{tier}' task. Use {cfg['recommended']}.", 3)


def next_changes(ref, tier):
    if tier not in CLAIMABLE:
        die("tier must be heavy or standard", 2)
    ids = sorted({p.split("/")[2] for p in (git("ls-tree", "-r", "--name-only", ref, "openspec/changes/") or "").splitlines()
                  if p.endswith("/proposal.md") and p.split("/")[2] != "archive"})
    changes, by_change, busy = [], [], []
    for change in ids:
        try:
            meta = frontmatter(ref, change)
        except SystemExit:
            continue  # the reason is already on stderr
        todo = [r for r in tasks(ref, change) if not r[1]]
        whole = lock(ref, change)
        if not owner(ref, change) or whole and stale(whole):
            if meta["tier"] == tier:
                why = blocker(ref, change)
                if why:
                    busy.append(f"  {change}: {why}")
                else:
                    changes.append(f"  {change}: {len(todo)} open tasks; {', '.join(meta['directories'])}")
            continue
        flight, landed, free = in_flight(ref, change), committed(change, ref), []
        for task, _, tag, text in todo:
            if (tag or meta["tier"]) != tier:
                continue
            why = blocker(ref, f"{change}/{task}", flight)
            if why:
                busy.append(f"  {change}/{task}: {why}")
            else:
                part = "[partly merged] " if task in landed else ""
                free.append(f"    {change}/{task}  {part}{text.replace('*', '')[:70]}")
        if free:
            by_change.append(f"  {change} (owner: {owner(ref, change)}), {len(free)} free, in order:")
            by_change += free[:5] + (["    ..."] if len(free) > 5 else [])
    print(f"Whole {tier} changes nobody holds:")
    print("\n".join(changes) or "  none")
    print(f"Free {tier} tasks in claimed changes (check that the tasks before them are done):")
    print("\n".join(by_change) or "  none")
    if busy:
        print("Taken:\n" + "\n".join(busy))
    cfg = ROUTING["tiers"][tier]
    swarm = cfg.get("swarm")
    print(f"Recommended: {cfg['recommended']}")
    print(f"Swarm: at most {swarm['max_workers']} workers + {swarm['max_verifiers']} verifier on {swarm['model']} "
          f"({swarm['effort']}), only for {swarm['min_directories']}+ directories" if cfg["allow_swarm"] else "Swarm: not allowed")


def find_row(ref, lk):
    """The workboard's lines, its rows in the lock's table, and the lock's own row."""
    change, task = lk["change_id"], lk.get("task", "")
    section = "Task locks" if task else "Active claims"
    label = f"`{change}` {task}" if task else f"`{change}`"
    lines = show(ref, "docs/WORKBOARD.md").splitlines()
    start = next(i for i, l in enumerate(lines) if l.startswith(f"## {section}"))
    end = next((i for i in range(start + 1, len(lines)) if lines[i].startswith("## ")), len(lines))
    rows = [i for i in range(start, end) if lines[i].startswith("|")]
    mine = next((i for i in rows if lines[i].strip("|").split("|")[0].strip() == label), None)
    return lines, rows, mine, label


def restore_board(ref, lk, old_ref):
    lines, rows, mine, _ = find_row(ref, lk)
    old_lines, _, old, _ = find_row(old_ref, lk)
    if mine is not None:
        lines[mine:mine + 1] = [] if old is None else [old_lines[old]]
    elif old is not None:
        lines.insert(rows[-1] + 1, old_lines[old])
    print("\n".join(lines))


def reserve(ref, lines, others, wanted):
    """Refuse migration numbers that are taken or shipped; move 'Next free' past the rest."""
    wanted = set(re.findall(r"\b\d{4}\b", wanted))
    if not wanted:
        return
    taken = {n for i in others if len(lines[i].split("|")) > 4
             for n in re.findall(r"\b\d{4}\b", lines[i].split("|")[4])}
    if wanted & taken:
        die(f"migration {', '.join(sorted(wanted & taken))} is already reserved on docs/WORKBOARD.md", 4)
    shipped = max(re.findall(r"^api/migrations/(\d{4})_", git("ls-tree", "-r", "--name-only", ref, "api/migrations/") or "", re.M),
                  default="0000")
    old = sorted(n for n in wanted if n <= shipped)
    if old:
        die(f"migration {', '.join(old)} is not above {shipped}, the newest on {ref}", 4)
    for i, line in enumerate(lines):
        m = re.match(r"(- Next free migration number: \*\*)(\d{4})(\*\*.*)", line)
        if m and max(wanted) >= m.group(2):
            lines[i] = f"{m.group(1)}{int(max(wanted)) + 1:04d}{m.group(3)}"


def edit_board(ref, lk, state, migrations="none", proto="none"):
    """The workboard with this lock's row added, updated or removed."""
    task = lk.get("task", "")
    lines, rows, mine, label = find_row(ref, lk)
    if state == "delete":
        if mine is not None:
            del lines[mine]
    else:
        old = [c.strip() for c in lines[mine].strip("|").split("|")] if mine is not None else None
        if task:
            cells = [label, lk["owner_agent"], f"`{lk['branch']}`", lk["claimed_at"][:16] + "Z", state]
        else:
            reserve(ref, lines, [i for i in rows if i != mine], migrations)
            if old:  # keep what is reserved already, and add to it
                migrations, proto = (
                    had if new == "none" else new if had.startswith("none") else f"{had}, {new}"
                    for had, new in ((old[3], migrations), (old[4], proto)))
            cells = [label, lk["owner_agent"], f"`{lk['branch']}`", migrations, proto, state]
        row = "| " + " | ".join(c.replace("|", "/") for c in cells) + " |"
        if mine is not None:
            lines[mine] = row
        else:
            lines.insert(rows[-1] + 1, row)
    print("\n".join(lines))


def main(argv):
    cmd, args = argv[0], argv[1:]
    now = datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    if cmd == "names":
        print(key(args[0]), branch(args[0]))
    elif cmd == "tier":
        change, task = split(args[1])
        tag = next((r[2] for r in tasks(args[0], change) if r[0] == task), None)
        print(tag or frontmatter(args[0], change)["tier"])
    elif cmd == "title":
        change, task = split(args[1])
        if task:
            text = next((r[3] for r in tasks(args[0], change) if r[0] == task), "")
        else:
            text = re.search(r"^# (.*)$", show(args[0], f"openspec/changes/{change}/proposal.md") or "", re.M)
            text = text.group(1) if text else "ready to merge"
        text = re.sub(r"[*`]", "", text)
        print(f"{change}{' ' + task if task else ''}: {text if len(text) <= 80 else text[:77] + '...'}")
    elif cmd == "open":
        task = split(args[1])[1]
        text = pathlib.Path(args[0]).read_text()
        if not task:
            print("\n".join(l for l in text.splitlines() if re.match(r"\s*- \[ \]", l)))
        elif not re.search(rf"^\s*- \[x\] {re.escape(task)}\s", text, re.M):
            print(f"- [ ] {task}")
    elif cmd == "directories":
        print("\n".join(frontmatter(args[0], split(args[1])[0])["directories"]))
    elif cmd == "check":
        check(*args)
    elif cmd == "available":
        ref, work, agent, arranged = args
        why = blocker(ref, work)
        if why:
            die(f"{work} is not available: {why}", 4)
        change, task = split(work)
        who = owner(ref, change)
        if task and norm(who) != norm(agent) and arranged != "1":
            die(f"{change} belongs to {who}. If they agreed to hand you {task} (COLLABORATION.md §2a), add --arranged.", 4)
    elif cmd == "others":
        ref, agent, change = args
        for path in (git("ls-tree", "--name-only", ref, "openspec/locks/") or "").splitlines():
            if path.endswith(".lock.json"):
                lk = json.loads(show(ref, path))
                if pathlib.Path(path).name != f"{change}.lock.json" and lk["status"] == "in_progress" and not stale(lk):
                    print(f"{lk['change_id']} {lk.get('task', '')} ({lk['owner_agent']})")
        for section in ("Active claims", "Task locks"):
            for name, who, state, _ in board(ref, section):
                # A claim with a lock file was judged by its heartbeat above.
                scripted = section == "Active claims" and lock(ref, name)
                if norm(who) != norm(agent) and not state.startswith("merged") and not scripted:
                    print(f"{name} ({who}, workboard {section.lower()})")
    elif cmd == "next":
        next_changes(*args)
    elif cmd == "auditors":
        family = norm(args[0]).split("-")[0]
        print(", ".join(m for m in ROUTING["tiers"]["audit"]["allowed"] if m.split("-")[0] != family))
    elif cmd == "lock":
        work, tier, agent, model, mode = args
        change, task = split(work)
        print(json.dumps({"change_id": change, **({"task": task} if task else {}),
                          "tier": tier, "owner_agent": agent, "model": model,
                          "branch": branch(work), "worktree": f"../atsap-{key(work)}", "mode": mode,
                          "claimed_at": now, "heartbeat_at": now, "status": "in_progress"}, indent=2))
    elif cmd in ("touch", "field", "handoff"):
        lk = lock(args[0], args[1]) or die(f"{args[1]} has no lock on {args[0]}")
        if cmd == "field":
            print(lk[args[2]])
        else:
            lk["heartbeat_at"] = now
            if cmd == "handoff":
                lk["owner_agent"], lk["model"] = args[2:]
            elif len(args) > 2:
                lk["status"] = args[2]
            print(json.dumps(lk, indent=2))
    elif cmd == "board":
        edit_board(args[0], json.loads(args[1]), *args[2:])
    elif cmd == "restore":
        restore_board(args[0], json.loads(args[1]), args[2])
    else:
        die(__doc__, 2)


if __name__ == "__main__":
    main(sys.argv[1:] or ["help"])
