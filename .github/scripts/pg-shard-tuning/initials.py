#!/usr/bin/env python3
"""Print sharding initials from saved benchmark inputs or fresh Go JSON traces."""

import argparse
from collections import Counter, defaultdict
from datetime import datetime
import json
from pathlib import Path
from zipfile import ZipFile


SHARD_COUNTS = {"coderd": 10, "cli": 5, "enterprise/coderd": 6, "coderd/x/chatd": 4}
MODULE = "github.com/coder/coder/v2/"
TIMING_ACTIONS = {"start", "run", "pause", "cont", "pass", "skip"}


def add_trace(test_costs, lines, cpu_seconds):
    active = {}
    package_time = Counter()
    test_time = defaultdict(Counter)
    previous = 0.0
    for line in lines:
        event = json.loads(line)
        action = event["Action"]
        if action in {"fail", "build-fail"}:
            raise ValueError(f"benchmark failed in {event.get('Package', event.get('ImportPath'))}")
        if action not in TIMING_ACTIONS:
            continue
        package = event["Package"]
        name = event.get("Test")
        now = datetime.fromisoformat(event["Time"]).timestamp()
        if active:
            share = max(0, now - previous) / len(active)
            for current, running in active.items():
                package_time[current] += share
                for test in running:
                    test_time[current][test] += share / len(running)
        previous = now

        if action == "start":
            active[package] = set()
        if name is None:
            if action in {"pass", "skip"}:
                active.pop(package, None)
            continue
        parent = name.partition("/")[0]
        # Keep tests whose timestamp interval rounds to zero in the profile.
        test_time[package][parent] += 0.000001
        if name == parent:
            if action in {"run", "cont"}:
                active[package].add(parent)
            elif action in {"pause", "pass", "skip"}:
                active[package].discard(parent)
    if active:
        raise ValueError("benchmark trace ended with packages still running")

    total = sum(package_time.values())
    for package, seconds in package_time.items():
        budget = cpu_seconds * seconds / total
        times = test_time[package]
        denominator = sum(times.values())
        for test, seconds in times.items():
            test_costs[package][test] += budget * seconds / denominator


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("inputs", type=Path, nargs="+", help="recorded ZIP or fresh go test -json traces")
    args = parser.parse_args()

    test_costs = defaultdict(Counter)
    for path in args.inputs:
        if path.suffix == ".zip":
            with ZipFile(path) as archive:
                for worker, cpu_seconds in json.loads(archive.read("cpu-seconds.json")).items():
                    with archive.open(f"{worker}.jsonl") as trace:
                        add_trace(test_costs, trace, cpu_seconds)
        else:
            with path.open("rb") as trace:
                # Each fresh trace measures one whole package, so a constant
                # weight for the worker preserves the ranking within it.
                add_trace(test_costs, trace, 1.0)

    for package, count in SHARD_COUNTS.items():
        costs = Counter()
        for name, value in test_costs[MODULE + package].items():
            if name.startswith("Test") and len(name) > len("Test"):
                costs[name[len("Test")]] += value
        if not costs:
            parser.error(f"no test timings for {package}")
        groups = [""] * count
        loads = [0.0] * count
        for initial, value in costs.most_common():
            shard = loads.index(min(loads))
            groups[shard] += initial
            loads[shard] += value
        print(package, groups)


if __name__ == "__main__":
    main()
