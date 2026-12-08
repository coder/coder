#!/usr/bin/env python3
"""Run the binary supplied by go test on an available PostgreSQL 17 server."""

from concurrent.futures import ThreadPoolExecutor, as_completed
from contextlib import contextmanager
import fcntl
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time


# The disjoint prefixes group top-level tests by their measured runtime.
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


@contextmanager
def worker():
    root = Path(os.environ["PG17_SOCKETS"])
    count = int(os.environ["PG17_WORKERS"])
    # Two processes can share a server while a test waits on external I/O.
    while True:
        for slot in range(2):
            for offset in range(count):
                index = (os.getpid() + offset) % count
                with (root / f"worker-{index}-{slot}.lock").open("a") as lock:
                    try:
                        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                    except BlockingIOError:
                        continue
                    yield os.environ | {
                        "CODER_TEST_PG_SOCKET_DIR": str(root / str(index)),
                        "GOMAXPROCS": "2",
                        "GOGC": "200",
                    }
                    return
        time.sleep(0.05)


def run(flags, output):
    with worker() as env:
        return subprocess.run(sys.argv[1:] + flags, stdout=output, stderr=subprocess.STDOUT,
                              env=env).returncode


def main():
    root = Path(os.environ["PG17_SOCKETS"])
    with (root / "start.lock").open() as lock:
        fcntl.flock(lock, fcntl.LOCK_SH)
        if not (root / "template").is_file():
            sys.exit(f"PG17 setup failed. See {root / 'start.log'}")
        os.environ["DB_FROM"] = (root / "template").read_text().strip()

    repo = Path(__file__).resolve().parents[2]
    package = str(Path.cwd().relative_to(repo))
    flags = selections(package)
    if len(flags) == 1 or any(arg.startswith(("-test.run=", "-test.skip=", "-test.list="))
                              for arg in sys.argv[2:]):
        return run([], None)

    # All batches of a package share Go's test2json converter. Replay each
    # child's output intact so subtest failures retain their original names.
    failed = False
    with tempfile.TemporaryDirectory(dir=os.getenv("GOTMPDIR")) as directory:
        # Leave slots for packages that Go has already linked and can run.
        with ThreadPoolExecutor(max_workers=min(4, len(flags))) as pool:
            def batch(i, selection):
                path = Path(directory) / str(i)
                with path.open("wb") as out:
                    status = run(selection, out)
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
