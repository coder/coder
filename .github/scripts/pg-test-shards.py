#!/usr/bin/env python3
"""Run the PG suite, splitting the slowest Go test packages."""

import argparse
from concurrent.futures import ThreadPoolExecutor
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
from threading import Lock


# Queue slow packages early so they can overlap with the rest of the suite.
PRIORITY_PACKAGES = (
    "coderd",
    "enterprise/coderd",
    "cli",
    "enterprise/wsproxy",
    "enterprise",
    "enterprise/coderd/prebuilds",
    "scaletest/createworkspaces",
    "scaletest/reconnectingpty",
    "coderd/database/migrations",
    "coderd/database/pubsub",
    "tailnet",
    "scaletest/workspacebuild",
    "provisioner/terraform",
    "coderd/x/chatd",
    "codersdk/toolsdk",
    "enterprise/cli",
    "support",
    "scaletest/dashboard",
    "enterprise/tailnet",
    "provisionersdk",
)

# The disjoint prefixes balance the estimated cost of top-level tests.
# See https://github.com/coder/coder/pull/33129 for the calculation.
# A final batch always includes the complement, including examples and fuzz seeds.
INITIALS = {
    "coderd": ["W", "P", "C", "O", "AV", "TE", "UNFB", "GRL", "MD_"],
    "cli": ["S", "_BIWN", "CULV", "TRDFH"],
    "enterprise/coderd": ["A", "P_", "GL", "WOD", "UTRMV"],
    "coderd/x/chatd": ["AQUV", "SOG_IH", "PMDELN"],
}

# Limit concurrency within each shard since all shards of a package run together.
# See https://github.com/coder/coder/pull/33129 for the tuning rationale.
SHARD_PARALLELISM = 3

# Keep the CLI server, SSH, Terraform and coordinator tests from queuing
# behind each other. The filters are disjoint within each package. The
# cached job keeps its original Go test filters and cache keys.
UNCACHED_PREFIXES = {
    "cli": ("Server$", "SSH", "S[actu]", "ExpRpty", "[_BCINW]", "[ULV]", "[TRDFH]"),
    "enterprise/coderd": (
        "WorkspaceTagsTerraform$", "WorkspaceTemplateParamsChange$", "WorkspaceAuto",
        "Conn_", "U", "[TRVM]", "P", "G", "A", "[EDLS]",
    ),
}


def selections(package, uncached=False):
    if uncached and package in UNCACHED_PREFIXES:
        groups = UNCACHED_PREFIXES[package]
        return [
            *[f"-run=^Test{group}" for group in groups],
            f"-skip=^Test({'|'.join(groups)})",
        ]

    if package == "enterprise/wsproxy":
        # This test and its BlockDirect counterpart each exercise a full proxy.
        match = "^TestWorkspaceProxyWorkspaceApps$"
        return [f"-run={match}", f"-skip={match}"]

    groups = INITIALS.get(package, [])
    if not groups:
        return []
    letters = "".join(groups)
    if len(letters) != len(set(letters)):
        raise ValueError(f"overlapping test groups for {package}")
    return [
        *[f"-run=^Test[{group}]" for group in groups],
        f"-skip=^Test[{letters}]",
    ]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("-p", type=int, default=8, help="package parallelism")
    parser.add_argument("-parallel", type=int, default=8, help="test parallelism for whole packages")
    parser.add_argument("-timeout", default="25m")
    parser.add_argument("-count", type=int)
    parser.add_argument("packages", nargs="*", default=["./..."])
    options = parser.parse_args()
    if options.p < 1 or options.parallel < 1:
        parser.error("parallelism must be positive")

    repo = Path(__file__).resolve().parents[2]
    tags = "-tags=testsmallbatch"
    # Several Go drivers and linkers run concurrently. Cap each driver's GC
    # workers independently of the number of packages it can schedule.
    direct = options.count is not None and sys.platform == "linux"
    if direct:
        os.environ.setdefault("GOMAXPROCS", str(min(4, options.p)))
        os.environ.setdefault("GOGC", "175")
    listing = subprocess.run(
        ["go", "list", "-find", tags, "-f", "{{.ImportPath}} {{.Dir}}", *options.packages],
        cwd=repo, stdout=subprocess.PIPE, text=True,
    )
    if listing.returncode:
        return listing.returncode
    command = ["go", "test", "-json", tags, "-v", f"-timeout={options.timeout}"]
    if options.count is not None:
        command.append(f"-count={options.count}")

    imports = {}
    for line in listing.stdout.splitlines():
        import_path, directory = line.split(" ", 1)
        imports[str(Path(directory).relative_to(repo))] = import_path
    packages = list(imports)
    priority = {package: index for index, package in enumerate(PRIORITY_PACKAGES)}
    packages.sort(key=lambda package: priority.get(package, len(priority)))

    split_packages = []
    whole_packages = []
    for package in packages:
        filters = selections(package, uncached=direct)
        if filters:
            split_packages.append((f"./{package}", filters))
        else:
            whole_packages.append(f"./{package}")
    if not split_packages and not whole_packages:
        parser.error("no test packages matched")

    output_lock = Lock()

    def emit(args, cwd=repo, env=None):
        # Each Go command emits JSON. Keep whole lines together for gotestsum.
        with subprocess.Popen(args, cwd=cwd, env=env, stdout=subprocess.PIPE) as process:
            for line in process.stdout:
                with output_lock:
                    sys.stdout.buffer.write(line)
            return process.wait()

    link_flags = "-ldflags=-w"
    if direct and shutil.which("ld.lld"):
        link_flags += " -extldflags=-fuse-ld=lld"

    def run(arguments):
        return emit(command + arguments)

    def run_shards(package, filters, tools):
        with tempfile.TemporaryDirectory(dir=os.getenv("GOTMPDIR")) as directory:
            binary = Path(directory) / "package.test"
            # Match the usual temporary test binary (no DWARF). In CI, four build
            # and vet workers let shards start sooner than a single worker.
            status = run([link_flags, f"-p={min(4, options.p)}", "-c", "-o", str(binary), package])
            if status:
                return status

            if tools is not None and binary.exists():
                # Go has already built and vetted this package. Feed each
                # binary's events directly to the same converter go test uses.
                directory = package.removeprefix("./")
                converter, goroot = tools.result()
                cwd = repo / directory
                env = dict(os.environ, PWD=str(cwd), PATH=f"{goroot}/bin{os.pathsep}{os.environ['PATH']}")

                def shard(selection):
                    parallelism = SHARD_PARALLELISM
                    if package == "./cli" and selection == "-run=^TestServer$":
                        # These isolated subtests spend most of their time waiting on server I/O.
                        parallelism = 8
                    return emit([
                        converter, "-t", "-p", imports[directory],
                        # test2json ignores these signals before starting its child.
                        "env", "--default-signal=INT,QUIT", str(binary),
                        "-test.v=test2json", "-test.paniconexit0",
                        f"-test.timeout={options.timeout}", f"-test.count={options.count}",
                        f"-test.parallel={parallelism}", "-test." + selection.lstrip("-"),
                    ], cwd=cwd, env=env)

                with ThreadPoolExecutor(max_workers=len(filters)) as pool:
                    return int(any(list(pool.map(shard, filters))))

            commands = []
            for i, selection in enumerate(filters):
                # Each shard has its own output path. Go reuses the linked binary
                # when its build ID matches and caches the result for this filter.
                output = binary.with_name(f"shard-{i}.test")
                output.symlink_to(binary)
                commands.append([
                    "-ldflags=-w", "-p=1", f"-parallel={SHARD_PARALLELISM}",
                    "-o", str(output), selection, package,
                ])
            with ThreadPoolExecutor(max_workers=len(commands)) as pool:
                statuses = list(pool.map(run, commands))
            return int(any(statuses))

    def build_tools(tool_dir):
        # With GOCACHEPROG, go tool -n can return a path removed at exit.
        converter = str(Path(tool_dir) / "test2json")
        subprocess.run(["go", "build", "-o", converter, "cmd/test2json"], check=True)
        goroot = subprocess.check_output(["go", "env", "GOROOT"], text=True).strip()
        return converter, goroot

    with (
        tempfile.TemporaryDirectory(dir=os.getenv("GOTMPDIR")) as tool_dir,
        ThreadPoolExecutor(max_workers=options.p) as pool,
    ):
        tools = pool.submit(build_tools, tool_dir) if direct and split_packages else None
        runs = []
        if whole_packages:
            whole_slots = max(1, options.p - len(split_packages))
            runs.append(pool.submit(
                run, [*([link_flags] if direct else []), f"-p={whole_slots}", f"-parallel={options.parallel}", *whole_packages],
            ))
        for package, filters in split_packages:
            runs.append(pool.submit(run_shards, package, filters, tools))
        statuses = [future.result() for future in runs]
    return int(any(statuses))


if __name__ == "__main__":
    sys.exit(main())
