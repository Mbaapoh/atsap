#!/usr/bin/env python3
"""Routing and lock decisions for scripts/openspec-*.sh. Never writes to git.

  tier REF ID                     print the change's tier
  directories REF ID              print the change's directories, one per line
  check TIER AGENT MODEL          exit 3 if routing.yaml refuses the pair
  available REF ID                exit 4 if the change is locked or claimed
  others REF AGENT ID             print other agents' live work, one per line
  next REF TIER                   list the changes that can be claimed
  auditors MODEL                  audit models of a different family
  lock ID TIER AGENT MODEL MODE   print a new lock as JSON
  touch REF ID [STATUS]           print the lock with a new heartbeat (and status)
  field REF ID NAME               print one field of the lock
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


def lock(ref, change):
    text = show(ref, f"openspec/locks/{change}.lock.json")
    return json.loads(text) if text else None


def age_hours(stamp):
    then = datetime.fromisoformat(stamp.replace("Z", "+00:00"))
    return (datetime.now(timezone.utc) - then).total_seconds() / 3600


def stale(lk):
    # Work that is in review waits for its reviewer; it never goes stale.
    return lk["status"] == "in_progress" and age_hours(lk["heartbeat_at"]) > ROUTING["lock_ttl_hours"]


def board(ref, section):
    """Rows of one docs/WORKBOARD.md table as (change, agent, last column)."""
    rows, inside = [], False
    for line in (show(ref, "docs/WORKBOARD.md") or "").splitlines():
        if line.startswith("## "):
            inside = line.startswith(f"## {section}")
        elif inside and line.startswith("|"):
            cells = [c.strip() for c in line.strip("|").split("|")]
            m = re.match(r"`([^`]+)`", cells[0])
            if m and len(cells) > 2:
                rows.append((m.group(1), cells[1].replace("*", "").split("(")[0].strip(), cells[-1]))
    return rows


def blocker(ref, change):
    lk = lock(ref, change)
    if lk:
        if stale(lk):
            return None
        return f"{lk['status']} by {lk['owner_agent']} ({lk['model']}), heartbeat {age_hours(lk['heartbeat_at']):.1f}h ago"
    for name, agent, _ in board(ref, "Active claims"):
        if name == change:
            return f"claimed by {agent} on docs/WORKBOARD.md"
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
    found, held = [], []
    for change in ids:
        try:
            meta = frontmatter(ref, change)
        except SystemExit:
            continue  # the reason is already on stderr
        if meta["tier"] != tier:
            continue
        why = blocker(ref, change)
        if why:
            held.append(f"  {change}: {why}")
            continue
        counts = dict.fromkeys(CLAIMABLE, 0)
        for m in re.finditer(r"^\s*- \[ \](.*)$", show(ref, f"openspec/changes/{change}/tasks.md") or "", re.M):
            tag = re.search(r"\[(heavy|standard)\]", m.group(1))
            counts[tag.group(1) if tag else tier] += 1
        note = "  (takes over a stale lock)" if lock(ref, change) else ""
        found.append(f"  {change}: open tasks {counts['heavy']} heavy, {counts['standard']} standard; "
                     f"{', '.join(meta['directories'])}{note}")
    print(f"Available {tier} changes:")
    print("\n".join(found) or "  none")
    if held:
        print("Not available:\n" + "\n".join(held))
    cfg = ROUTING["tiers"][tier]
    swarm = cfg.get("swarm")
    print(f"Recommended: {cfg['recommended']}")
    print(f"Swarm: at most {swarm['max_workers']} workers + {swarm['max_verifiers']} verifier on {swarm['model']} "
          f"({swarm['effort']}), only for {swarm['min_directories']}+ directories" if cfg["allow_swarm"] else "Swarm: not allowed")


def main(argv):
    cmd, args = argv[0], argv[1:]
    now = datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    if cmd == "tier":
        print(frontmatter(*args)["tier"])
    elif cmd == "directories":
        print("\n".join(frontmatter(*args)["directories"]))
    elif cmd == "check":
        check(*args)
    elif cmd == "available":
        why = blocker(*args)
        if why:
            die(f"{args[1]} is not available: {why}", 4)
    elif cmd == "others":
        ref, agent, change = args
        for path in (git("ls-tree", "--name-only", ref, "openspec/locks/") or "").splitlines():
            if path.endswith(".lock.json"):
                lk = json.loads(show(ref, path))
                if lk["change_id"] != change and lk["status"] == "in_progress" and not stale(lk):
                    print(f"{lk['change_id']} ({lk['owner_agent']})")
        for name, who, state in board(ref, "Task locks"):
            if norm(who) != norm(agent) and not state.startswith("merged"):
                print(f"{name} ({who}, workboard task lock)")
    elif cmd == "next":
        next_changes(*args)
    elif cmd == "auditors":
        family = norm(args[0]).split("-")[0]
        print(", ".join(m for m in ROUTING["tiers"]["audit"]["allowed"] if m.split("-")[0] != family))
    elif cmd == "lock":
        change, tier, agent, model, mode = args
        print(json.dumps({"change_id": change, "tier": tier, "owner_agent": agent, "model": model,
                          "branch": f"feat/{change}", "worktree": f"../atsap-{change}", "mode": mode,
                          "claimed_at": now, "heartbeat_at": now, "status": "in_progress"}, indent=2))
    elif cmd in ("touch", "field"):
        lk = lock(args[0], args[1]) or die(f"{args[1]} has no lock on {args[0]}")
        if cmd == "field":
            print(lk[args[2]])
        else:
            lk["heartbeat_at"] = now
            if len(args) > 2:
                lk["status"] = args[2]
            print(json.dumps(lk, indent=2))
    else:
        die(__doc__, 2)


if __name__ == "__main__":
    main(sys.argv[1:] or ["help"])
