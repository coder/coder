import pathlib

def show(path, start, end, label=""):
    p = pathlib.Path(path)
    print(f"\n=== {label} :: {path}:{start}-{end} ===")
    if not p.exists():
        print("  [FILE DOES NOT EXIST]")
        return
    lines = p.read_text().splitlines()
    print(f"  (total lines: {len(lines)})")
    for i in range(max(1, start), min(len(lines), end)+1):
        print(f"  {i:4d}: {lines[i-1][:200]}")

show(".github/workflows/ci.yaml", 1, 45, "create/concurrency/changes")
show(".github/workflows/ci.yaml", 190, 215, "lint-docs changed-files")
show(".github/workflows/ci.yaml", 325, 445, "Harden Runner / lint / lint-actions")
show(".github/workflows/ci.yaml", 515, 595, "fmt / test-go-pg macOS")
show(".github/workflows/ci.yaml", 695, 725, "test-go-pg linux/windows")
show(".github/workflows/ci.yaml", 785, 990, "test-go-pg-17 & test-go-race-pg")
