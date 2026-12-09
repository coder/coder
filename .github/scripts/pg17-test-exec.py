#!/usr/bin/env python3
"""Run selected groups of Go tests in parallel."""

from concurrent.futures import ThreadPoolExecutor, as_completed
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile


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


def main():
    repo = Path(__file__).resolve().parents[2]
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
    sys.exit(main())
