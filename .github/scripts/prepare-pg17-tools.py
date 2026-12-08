#!/usr/bin/env python3
"""Install the locked Linux test tools and download the checked-out Go module."""

from concurrent.futures import ThreadPoolExecutor
import hashlib
import os
from pathlib import Path
import subprocess
import tomllib


def download(url, destination, digest):
    subprocess.run(["curl", "-fsSL", "--retry", "3", "--max-time", "120", url, "-o", destination], check=True)
    with destination.open("rb") as f:
        if hashlib.file_digest(f, "sha256").hexdigest() != digest:
            raise ValueError(f"SHA256 mismatch for {destination.name}")


def prepare_terraform(tool, directory):
    release = tool["platforms.linux-x64"]
    archive = directory / "terraform.zip"
    download(release["url"], archive, release["checksum"].removeprefix("sha256:"))
    subprocess.run(["unzip", "-q", archive, "terraform", "-d", directory / "bin"], check=True)


def select_go(tool, directory):
    version = "go" + tool["version"]
    env = os.environ | {"GOTOOLCHAIN": version}
    go_dir = Path(os.environ["RUNNER_TOOL_CACHE"]) / "go" / tool["version"] / "x64" / "bin"
    if not (go_dir / "go").is_file():
        # Go verifies a missing toolchain using the Go checksum database.
        goroot = subprocess.check_output(["go", "env", "GOROOT"], text=True, env=env).strip()
        go_dir = Path(goroot) / "bin"
    for name in ("go", "gofmt"):
        (directory / "bin" / name).symlink_to(go_dir / name)

    go = go_dir / "go"
    if subprocess.check_output([go, "env", "GOVERSION"], text=True, env=env).strip() != version:
        raise ValueError(f"expected {version}")

    return go, env


def prepare_gotestsum(version, directory, go, env):
    if version != "1.9.0":
        # A lockfile update can use the Go module until its release is pinned.
        subprocess.run([go, "install", "gotest.tools/gotestsum@v" + version],
                       env=env | {"GOBIN": str(directory / "bin")}, check=True)
        return
    archive = directory / "gotestsum.tar.gz"
    download("https://github.com/gotestyourself/gotestsum/releases/download/v1.9.0/"
             "gotestsum_1.9.0_linux_amd64.tar.gz", archive,
             "0a0a310d6331447559b836407bcb4b98e758b9d4d3d829f3505f55ec74b26cae")
    subprocess.run(["tar", "-xzf", archive, "-C", directory / "bin", "gotestsum"], check=True)


if __name__ == "__main__":
    with Path("mise.lock").open("rb") as lock:
        tools = tomllib.load(lock)["tools"]
    directory = Path(os.environ["RUNNER_TEMP"]) / "pg17-tools"
    with ThreadPoolExecutor(max_workers=3) as pool:
        terraform = pool.submit(prepare_terraform, tools["terraform"][0], directory)
        go, env = select_go(tools["go"][0], directory)
        version = tools["go:gotest.tools/gotestsum"][0]["version"]
        reporter = pool.submit(prepare_gotestsum, version, directory, go, env)
        mtimehash = "github.com/slsyy/mtimehash/cmd/mtimehash"
        mtime_version = tools["go:" + mtimehash][0]["version"].removeprefix("v")
        normalizer = pool.submit(subprocess.run, [go, "install", mtimehash + "@v" + mtime_version],
                                 env=env | {"GOBIN": str(directory / "bin")}, check=True)
        subprocess.run(["./.github/scripts/retry.sh", "--", "timeout", "120", go, "mod", "download"],
                       env=env, check=True)
        terraform.result()
        reporter.result()
        normalizer.result()
    print(f"Ready: Go {tools['go'][0]['version']}, Terraform {tools['terraform'][0]['version']}, gotestsum {version}, mtimehash {mtime_version}")
