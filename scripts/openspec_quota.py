#!/usr/bin/env python3
"""Pick agents by the quota they have left. Settings: `quota` in openspec/routing.yaml.

  status REF                     table of every pool: quota left, active locks, state
  pick TIER REF [NOT_AGENT NOT_MODEL]  print "<agent> <model>" of the best pool, or exit 6
  check REF AGENT MODEL          exit 6 if that agent's pool is spent or has too many locks
  low AGENT MODEL                exit 6 if that agent's pool is below its reserve
  launch TIER AGENT MODEL        print the command that starts it, if known

Quota comes from the records of omarchy-agent-usage-update (or any files of the
same shape in $OPENSPEC_USAGE_DIR). Without a record the quota is unknown: the
pool is picked last and never refused.
"""
import json
import os
import pathlib
import re
import shutil
import subprocess
import sys
import time
from datetime import datetime

sys.dont_write_bytecode = True  # a __pycache__ here would count as uncommitted work
from openspec_route import ROUTING, check as check_tier, die, git, norm, show, stale

CFG = ROUTING["quota"]
POOLS = CFG["pools"]
DEFAULT_DIR = pathlib.Path(os.environ.get("XDG_STATE_HOME") or pathlib.Path.home() / ".local/state") / "omarchy/agents/usage"
USAGE = pathlib.Path(os.environ.get("OPENSPEC_USAGE_DIR") or DEFAULT_DIR)
UNKNOWN_SCORE = 0.05
TOO_OLD_HOURS = 6


def record(pool):
    try:
        return json.loads((USAGE / f"{POOLS[pool]['usage']}.json").read_text())
    except (OSError, ValueError):
        return None


def age_minutes(rec):
    if not rec:
        return float("inf")
    fetched = rec.get("limitsFetchedAt") or datetime.fromisoformat(rec["updatedAt"]).timestamp() * 1000
    return (time.time() - fetched / 1000) / 60


def refresh():
    tool = shutil.which("omarchy-agent-usage-update")
    old = [p["usage"] for name, p in POOLS.items() if age_minutes(record(name)) > CFG["max_age_minutes"]]
    if tool and old and "OPENSPEC_USAGE_DIR" not in os.environ:
        try:
            subprocess.run([tool, "--limits-only", *old], capture_output=True, timeout=60)
        except subprocess.TimeoutExpired:
            print("openspec: refreshing the quota took too long; using older numbers", file=sys.stderr)


def window_hours(label):
    m = re.search(r"(\d+)[- ]?(h|d)", label)
    return int(m.group(1)) * (24 if m.group(2) == "d" else 1) if m else None


def quota(pool):
    """(score 0..1, share left or None, note, spent). The tightest window decides."""
    cfg, rec = POOLS[pool], record(pool)
    if rec and not rec.get("ready"):
        return 0, None, "not signed in", False
    if not rec or age_minutes(rec) > TOO_OLD_HOURS * 60:
        return UNKNOWN_SCORE, None, "quota unknown", False
    if "min_balance" in cfg:
        if not rec.get("balance"):
            return UNKNOWN_SCORE, None, "balance unknown", False
        money = rec["balance"]["remaining"]
        left = min(1, money / cfg["full_balance"])
        return left * cfg["weight"], left, f"{money:.2f} {rec['balance']['currency']} left", money < cfg["min_balance"]
    best = None
    for w in rec.get("limits") or []:
        if w.get("percent") is None:
            continue
        left, pace, hours = 1 - w["percent"], None, None
        if w.get("resetsAt"):
            hours = (datetime.fromisoformat(w["resetsAt"]).timestamp() - time.time()) / 3600
            if hours <= 0:
                left = 1.0  # the window has reset since the record was made
            elif window_hours(w["label"]):
                # 20% left is plenty an hour before the reset and little a week before it.
                pace = left / max(hours / window_hours(w["label"]), 0.01)
        row = (min(1, left if pace is None else pace), left, w["label"], hours)
        spent = left * 100 < CFG["reserve_percent"]
        if best is None or (not spent, row[0]) < (not best[1], best[0][0]):
            best = (row, spent)
    if best is None:
        return UNKNOWN_SCORE, None, "quota unknown", False
    (score, left, label, hours), spent = best
    note = label + (f", resets in {hours / 24:.1f} d" if hours and hours > 48 else f", resets in {hours:.1f} h" if hours and hours > 0 else "")
    return score * cfg["weight"], left, note, spent


def pool_of(agent, model):
    a, m = norm(agent), norm(model)
    for name, cfg in POOLS.items():
        if a in cfg["agents"]:
            return name
    for name, cfg in POOLS.items():
        if any(norm(t["model"]) == m for t in cfg["tiers"].values()):
            return name
    return None


def active(ref):
    """Live in_progress locks per pool."""
    count = {}
    for path in (git("ls-tree", "--name-only", ref, "openspec/locks/") or "").splitlines():
        if path.endswith(".lock.json"):
            lk = json.loads(show(ref, path))
            if lk["status"] == "in_progress" and not stale(lk):
                pool = pool_of(lk["owner_agent"], lk["model"])
                count[pool] = count.get(pool, 0) + 1
    return count


def problem(pool, locks):
    """Why this pool should take no new work, or None."""
    _, left, note, spent = quota(pool)
    if spent:
        return f"{note}: below the reserve" if left is None or "min_balance" in POOLS[pool] else \
            f"{left:.0%} left ({note}), below the {CFG['reserve_percent']}% reserve"
    if locks.get(pool, 0) >= POOLS[pool]["max_active"]:
        return f"{locks[pool]} active locks, at most {POOLS[pool]['max_active']}"
    return None


def too_busy(locks):
    if sum(locks.values()) >= CFG["max_active_total"]:
        return f"{sum(locks.values())} active locks in all, at most {CFG['max_active_total']}"
    return None


def installed(choice):
    return shutil.which(choice["launch"].split()[0]) is not None


def pick(tier, ref, not_agent="", not_model=""):
    locks = active(ref)
    # A handoff replaces a lock, so it adds no load.
    skip = pool_of(not_agent, not_model) if not_agent else None
    if not not_agent and too_busy(locks):
        die(f"no agent for new work: {too_busy(locks)}", 6)
    ranked, why = [], []
    for name, cfg in POOLS.items():
        choice = cfg["tiers"].get(tier)
        if not choice or name == skip:
            continue
        score, _, note, _ = quota(name)
        reason = "not signed in" if note == "not signed in" else "not installed" if not installed(choice) else problem(name, locks)
        if reason:
            why.append(f"  {name}: {reason}")
        else:
            # Spread the work: a pool that is already busy counts for less.
            ranked.append((score / (1 + locks.get(name, 0)), name, choice))
    if not ranked:
        die(f"no agent can take {tier} work now:\n" + "\n".join(why), 6)
    choice = max(ranked, key=lambda r: r[0])[2]
    check_tier(tier, choice["agent"], choice["model"])
    print(choice["agent"], choice["model"])


def status(ref):
    locks = active(ref)
    print(f"{'pool':<13}{'left':>5}  {'score':>5}  {'active':<7} {'state':<9} quota")
    for name, cfg in sorted(POOLS.items(), key=lambda p: -quota(p[0])[0]):
        score, left, note, _ = quota(name)
        ready = any(installed(c) for c in cfg["tiers"].values())
        why = problem(name, locks)
        state = "no login" if note == "not signed in" else "no cli" if not ready else "wait" if why else "ok"
        print(f"{name:<13}{'?' if left is None else format(left, '.0%'):>5}  {score:>5.2f}  "
              f"{locks.get(name, 0)}/{cfg['max_active']:<5} {state:<9} {note}")
    print(f"Active in all: {sum(locks.values())}/{CFG['max_active_total']}. Locks written by hand are not counted.")


def main(argv):
    cmd, args = (argv or [""])[0], argv[1:]
    if cmd == "launch":
        tier, agent, model = args
        for cfg in POOLS.values():
            c = cfg["tiers"].get(tier)
            if c and (norm(c["agent"]), norm(c["model"])) == (norm(agent), norm(model)):
                print(c["launch"])
        return
    if cmd not in ("status", "pick", "check", "low"):
        die(__doc__, 2)
    refresh()
    if cmd == "status":
        status(*args)
    elif cmd == "pick":
        pick(*args)
    elif cmd == "low":
        pool = pool_of(*args)
        if pool and quota(pool)[3]:
            die(f"{args[0]} is running out: {problem(pool, {})}", 6)
    else:
        ref, agent, model = args
        locks, pool = active(ref), pool_of(agent, model)
        why = (problem(pool, locks) if pool else None) or too_busy(locks)
        if why:
            die(f"{agent} ({model}) should not take new work: {why}", 6)


if __name__ == "__main__":
    main(sys.argv[1:])
