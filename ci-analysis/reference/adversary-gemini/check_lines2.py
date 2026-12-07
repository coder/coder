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

show(".github/workflows/ci.yaml", 1040, 1130, "test-e2e")
show(".github/workflows/ci.yaml", 1205, 1380, "Storybook / offlinedocs / required / sqlc-vet / fetch-depth")
show("Makefile", 650, 675, "Makefile:660 offlinedocs")
show("Makefile", 815, 845, "Makefile:827 lint")
show("Makefile", 1245, 1270, "Makefile:1253-1258 mark-fresh")
show("Makefile", 1690, 1715, "Makefile:1701 TEST_RETRIES")
show(".github/actions/test-go-pg/action.yaml", 1, 100, "test-go-pg/action.yaml")
show(".github/actions/build-coder/action.yml", 170, 200, "build-coder/action.yml:180-188")
show(".github/actions/setup-go-paths/action.yml", 1, 45, "setup-go-paths/action.yml:15-24")
show("site/scripts/pixelStorybookCi.mjs", 1, 50, "pixelStorybookCi.mjs:20-24")
show(".github/workflows/test-go-pg-self-hosted.yaml", 1, 35, "test-go-pg-self-hosted.yaml:18")
