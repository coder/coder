#!/usr/bin/env python3
"""Rewrite ci.yaml in a coder/coder checkout for the test-go-race-pg experiment.

Usage: gen_arm.py <checkout> base       harness only (control arm)
       gen_arm.py <checkout> <arm>      arm change on top of an already applied base
Arms: p6 p10 p12 r32 split
"""
import re
import sys

wt, arm = sys.argv[1], sys.argv[2]
ci_path = f"{wt}/.github/workflows/ci.yaml"
dl_path = f"{wt}/.github/actions/test-cache/download/action.yml"


def sub_once(text, old, new):
    n = text.count(old)
    if n != 1:
        sys.exit(f"expected 1 match, got {n}: {old[:80]!r}")
    return text.replace(old, new)


def split_jobs(text):
    lines = text.split("\n")
    j = lines.index("jobs:")
    starts = [i for i, l in enumerate(lines) if i > j and re.match(r"^  [A-Za-z0-9_-]+:\s*$", l)]
    blocks = {}
    for k, s in enumerate(starts):
        e = starts[k + 1] if k + 1 < len(starts) else len(lines)
        blocks[lines[s].strip()[:-1]] = "\n".join(lines[s:e]).rstrip("\n") + "\n"
    return "\n".join(lines[: j + 1]) + "\n", blocks


NONCE_STEP = """      # Experiment harness: a new value each run makes Go rebuild and retest
      # every package that depends on coderd/database, like a pull request
      # that touches that package, while other packages stay cached.
      - name: Write per-run nonce (experiment)
        shell: bash
        env:
          NONCE: ${{ github.run_id }}-${{ github.run_attempt }}
        run: |
          printf 'package database\\n\\n// CIExperimentNonce changes every run.\\nvar CIExperimentNonce = "%s"\\n' "$NONCE" > coderd/database/zz_ci_experiment_nonce.go
          cat coderd/database/zz_ci_experiment_nonce.go

"""

CPU_STEP = """      - name: Summarize CPU samples (experiment)
        if: always()
        shell: bash
        run: |
          python3 - "${RUNNER_TEMP}/vmstat.log" <<'EOF'
          import json, sys
          rows, idx = [], None
          for line in open(sys.argv[1]):
              f = line.split()
              if "id" in f and "us" in f:
                  idx = {k: f.index(k) for k in ("r", "us", "sy", "id", "wa")}
                  continue
              if idx and f and f[0].isdigit():
                  rows.append({k: int(f[i]) for k, i in idx.items()})
          ids = [r["id"] for r in rows]
          win = [sum(ids[i:i + 30]) / 30 for i in range(max(0, len(ids) - 29))]
          print("CPU_SUMMARY " + json.dumps({
              "samples": len(rows),
              "idle_mean": round(sum(ids) / max(1, len(ids)), 1),
              "idle_min30": round(min(win), 1) if win else None,
              "wa_mean": round(sum(r["wa"] for r in rows) / max(1, len(rows)), 1),
              "runq_mean": round(sum(r["r"] for r in rows) / max(1, len(rows)), 1),
              "runq_max": max((r["r"] for r in rows), default=None),
          }))
          EOF

"""

ci = open(ci_path).read()
header, jobs = split_jobs(ci)

if arm == "base":
    race = jobs["test-go-race-pg"]
    race = re.sub(r"    needs: changes\n    if: [^\n]*\n", "    if: github.event_name == 'workflow_dispatch'\n", race, count=1)
    if "github.event_name == 'workflow_dispatch'" not in race:
        sys.exit("needs/if rewrite failed")
    race = sub_once(race, "      - name: Normalize File and Directory Timestamps\n", NONCE_STEP + "      - name: Normalize File and Directory Timestamps\n")
    race = sub_once(race, "      - name: Publish Go test failure report\n", CPU_STEP + "      - name: Publish Go test failure report\n")
    cut = race.index("      - name: Upload test stats to Datadog\n")
    race = race[:cut].rstrip("\n") + "\n"
    open(ci_path, "w").write(header + race)
    dl = open(dl_path).read()
    dl = sub_once(dl, "if: ${{ github.event_name == 'pull_request' }}", "if: ${{ github.event_name == 'pull_request' || github.event_name == 'workflow_dispatch' }}")
    open(dl_path, "w").write(dl)
elif arm in ("p6", "p10", "p12"):
    open(ci_path, "w").write(sub_once(ci, 'test-parallelism-packages: "8"', f'test-parallelism-packages: "{arm[1:]}"'))
elif arm == "r32":
    open(ci_path, "w").write(sub_once(ci, "'depot-ubuntu-22.04-16'", "'depot-ubuntu-22.04-32'"))
elif arm == "split":
    race = jobs["test-go-race-pg"]
    coderd = race.replace("  test-go-race-pg:\n", "  test-go-race-pg-coderd:\n", 1)
    coderd = sub_once(coderd, 'test-parallelism-packages: "8"\n          test-parallelism-tests: "4"\n',
                      'test-parallelism-packages: "16"\n          test-parallelism-tests: "8"\n          test-packages: "./coderd"\n')
    pkgs_step = """      # Experiment: test-go-race-pg-coderd tests ./coderd on its own runner.
      - name: List packages other than coderd (experiment)
        id: pkgs
        shell: bash
        run: |
          set -euo pipefail
          m=github.com/coder/coder/v2
          list=$(
            {
              echo "$m/enterprise/coderd"
              echo "$m/cli"
              go list ./... | grep -vxF -e "$m/coderd" -e "$m/enterprise/coderd" -e "$m/cli"
            } | tr '\\n' ' '
          )
          echo "count=$(wc -w <<< "$list")"
          echo "list=${list}" >> "${GITHUB_OUTPUT}"

"""
    rest = sub_once(race, "      - name: Run Tests\n", pkgs_step + "      - name: Run Tests\n")
    rest = sub_once(rest, 'test-parallelism-tests: "4"\n', 'test-parallelism-tests: "4"\n          test-packages: ${{ steps.pkgs.outputs.list }}\n')
    open(ci_path, "w").write(header + rest + "\n" + coderd)
else:
    sys.exit(f"unknown arm {arm}")
print(f"applied {arm}")
