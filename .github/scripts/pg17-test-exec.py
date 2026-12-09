#!/usr/bin/env python3
"""Run selected groups of Go tests in parallel."""

import argparse
from concurrent.futures import ThreadPoolExecutor, as_completed
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
from threading import Lock
import time


# The disjoint prefixes balance the estimated cost of top-level tests.
# See https://github.com/coder/coder/pull/33129 for the calculation.
# A final batch always includes the complement, including examples and fuzz seeds.
INITIALS = {
    "coderd": ["W", "P", "C", "O", "AV", "TE", "UNFB", "GRL", "MD_"],
    "cli": ["S", "_BIWN", "CULV", "TRDFH"],
    "enterprise/coderd": ["A", "P_", "GL", "WOD", "UTRMV"],
    "coderd/x/chatd": ["AQUV", "SOG_IH", "PMDELN"],
}


def selections(package):
    if package == "enterprise/wsproxy":
        # This test and its BlockDirect counterpart each exercise a full proxy.
        match = "^TestWorkspaceProxyWorkspaceApps$"
        return [["-test.run=" + match], ["-test.skip=" + match]]

    groups = INITIALS.get(package, [])
    if not groups:
        return [[]]
    letters = "".join(groups)
    if len(letters) != len(set(letters)):
        raise ValueError(f"overlapping test groups for {package}")
    return [
        *[["-test.run=^Test[" + group + "]"] for group in groups],
        ["-test.skip=^Test[" + letters + "]"],
    ]


def run_direct(repo, args):
    parser = argparse.ArgumentParser(prog=f"{sys.argv[0]} --direct")
    parser.add_argument("--uncached", action="store_true", help="run with -count=1")
    parser.add_argument("--reuse-binaries", action="store_true", help="link each split package once")
    parser.add_argument("--package-parallelism", type=int, default=8)
    parser.add_argument("--prelink-parallelism", type=int, default=1)
    parser.add_argument("--prelink-first", action="store_true", help="prelink explicit packages before listing the suite")
    parser.add_argument("--skip-repeated-vet", action="store_true", help="vet reused binaries only during prelink")
    parser.add_argument("packages", nargs="*", default=["./..."])
    options = parser.parse_args(args)
    if min(options.package_parallelism, options.prelink_parallelism) < 1:
        parser.error("parallelism must be positive")

    trace_path = os.getenv("PG17_TRACE_DIR")
    trace_dir = Path(trace_path) if trace_path else None

    def record(name, data):
        if trace_dir:
            (trace_dir / f"{name}.timing.json").write_text(json.dumps(data) + "\n")

    if trace_dir:
        trace_dir.mkdir(parents=True, exist_ok=True)
        record("direct-start", {"start_ns": time.time_ns()})

    tags = "-tags=testsmallbatch"
    command = ["go", "test", "-json", tags, "-v", "-timeout=25m"]
    if options.uncached:
        command.append("-count=1")

    def package_plan():
        list_start = time.time_ns()
        directories = subprocess.check_output(
            ["go", "list", "-find", tags, "-f", "{{.Dir}}", *options.packages],
            cwd=repo, text=True,
        ).splitlines()
        record("go-list", {"start_ns": list_start, "end_ns": time.time_ns()})
        split_packages = []
        whole_packages = []
        for directory in directories:
            package = str(Path(directory).relative_to(repo))
            groups = selections(package)
            if len(groups) == 1:
                whole_packages.append("./" + package)
            else:
                split_packages.append(("./" + package, groups))
        if not split_packages and not whole_packages:
            parser.error("no test packages matched")
        return split_packages, whole_packages

    output_lock = Lock()

    def run(arguments, label=None, go_trace=False):
        # Each Go command emits JSON. Keep whole lines together for gotestsum.
        trace = [f"-debug-trace={trace_dir / (label + '.trace.json')}"] if trace_dir and go_trace else []
        start = time.time_ns()
        first_test = None
        with subprocess.Popen(command + trace + arguments, cwd=repo, stdout=subprocess.PIPE) as process:
            for line in process.stdout:
                if trace_dir and label and first_test is None and b'"Action":"start"' in line:
                    first_test = json.loads(line)["Time"]
                with output_lock:
                    sys.stdout.buffer.write(line)
            status = process.wait()
        if label:
            record(label, {"start_ns": start, "end_ns": time.time_ns(), "first_test": first_test})
        return status

    def shard_arguments(package, selection):
        return ["-p=1", "-parallel=3", *("-" + flag.removeprefix("-test.") for flag in selection), package]

    def prelink(package, directory):
        outputs = Path(directory) / package.removeprefix("./")
        outputs.mkdir(parents=True, exist_ok=True)
        binary = outputs / (Path(package).name + ".test")
        # The usual temporary go test binaries are linked without DWARF.
        link_flags = ["-ldflags=-w", f"-p={options.prelink_parallelism}"]
        label = package.removeprefix("./").replace("/", "-")
        status = run([*link_flags, "-c", "-o", str(binary), package], f"{label}-prelink", True)
        return binary, status

    def run_prelinked(package, groups, directory, pending):
        binary, status = pending.result() if pending else prelink(package, directory)
        if status:
            return status

        label = package.removeprefix("./").replace("/", "-")
        binary_flags = ["-ldflags=-w"]
        if options.skip_repeated_vet:
            # The prelink command already vetted this package before saving its binary.
            binary_flags.append("-vet=off")
        commands = []
        for i, selection in enumerate(groups):
            # Each invocation has its own output path and Go checks its build ID.
            output = binary.with_name(f"{i}.test")
            output.symlink_to(binary)
            commands.append([*binary_flags, "-o", str(output), *shard_arguments(package, selection)])
        with ThreadPoolExecutor(max_workers=len(commands)) as pool:
            futures = [
                pool.submit(run, command, f"{label}-shard-{i}", i == 0)
                for i, command in enumerate(commands)
            ]
            statuses = [future.result() for future in as_completed(futures)]
        return int(any(statuses))

    with tempfile.TemporaryDirectory(dir=os.getenv("GOTMPDIR")) as directory, \
            ThreadPoolExecutor(max_workers=max(1, options.package_parallelism - 1)) as builders:
        pending = {}
        if options.reuse_binaries and options.prelink_first:
            # The workflow names the slow packages explicitly. Start linking them
            # while go list expands the rest of the suite.
            for package in dict.fromkeys(options.packages):
                if package.startswith("./") and len(selections(package[2:])) > 1:
                    pending[package] = builders.submit(prelink, package, directory)

        split_packages, whole_packages = package_plan()
        shard_count = sum(len(groups) for _, groups in split_packages)
        # A direct invocation on a cache miss can run its own linker. Reserve
        # some of the package budget for shards and the rest for whole packages.
        shard_budget = options.package_parallelism
        if whole_packages:
            shard_budget = max(1, shard_budget // 2)
        shard_slots = min(shard_count, shard_budget)
        if options.reuse_binaries:
            shard_slots = min(len(split_packages), max(1, options.package_parallelism - bool(whole_packages)))
        whole_slots = max(1, options.package_parallelism - shard_slots)
        # Preserve the Go test cache keys of whole packages on the PR path.
        whole_parallelism = 3 if options.uncached else 16
        workers = min(options.package_parallelism, shard_slots + bool(whole_packages))
        with ThreadPoolExecutor(max_workers=workers) as pool:
            futures = []
            if whole_packages:
                futures.append(pool.submit(
                    run, [f"-p={whole_slots}", f"-parallel={whole_parallelism}", *whole_packages], "whole",
                ))
            if options.reuse_binaries:
                for package, groups in split_packages:
                    futures.append(pool.submit(run_prelinked, package, groups, directory, pending.get(package)))
            else:
                # Give each split package a chance to start before queuing its next shard.
                for i in range(max((len(groups) for _, groups in split_packages), default=0)):
                    for package, groups in split_packages:
                        if i < len(groups):
                            futures.append(pool.submit(run, shard_arguments(package, groups[i])))
            statuses = [future.result() for future in as_completed(futures)]
    return int(any(statuses))


def run_exec(repo):
    package = str(Path.cwd().relative_to(repo))
    flags = selections(package)
    command = sys.argv[1:]
    if len(flags) == 1 or any(
        arg.startswith(("-test.run=", "-test.skip=", "-test.list="))
        for arg in command[1:]
    ):
        return subprocess.run(command, stderr=subprocess.STDOUT).returncode

    # All batches of a package share Go's test2json converter. Replay each
    # child's output intact so subtest failures retain their original names.
    failed = False
    with tempfile.TemporaryDirectory(dir=os.getenv("GOTMPDIR")) as directory:
        with ThreadPoolExecutor(max_workers=len(flags)) as pool:
            def batch(i, selection):
                path = Path(directory) / str(i)
                with path.open("wb") as out:
                    status = subprocess.run(
                        command + selection, stdout=out, stderr=subprocess.STDOUT,
                    ).returncode
                return path, status

            futures = [pool.submit(batch, i, selection) for i, selection in enumerate(flags)]
            for future in as_completed(futures):
                path, status = future.result()
                failed |= status != 0
                with path.open("rb") as output:
                    shutil.copyfileobj(output, sys.stdout.buffer)
                path.unlink()
    return int(failed)


if __name__ == "__main__":
    repo = Path(__file__).resolve().parents[2]
    if sys.argv[1:2] == ["--direct"]:
        sys.exit(run_direct(repo, sys.argv[2:]))
    sys.exit(run_exec(repo))
