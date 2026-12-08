#!/usr/bin/env python3
"""Run the binary supplied by go test on an available PostgreSQL 17 server."""

from contextlib import contextmanager
import fcntl
import os
from pathlib import Path
import subprocess
import sys
import time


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
                    }
                    return
        time.sleep(0.05)


if __name__ == "__main__":
    with worker() as env:
        sys.exit(subprocess.run(sys.argv[1:], env=env).returncode)
