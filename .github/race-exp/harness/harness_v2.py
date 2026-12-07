#!/usr/bin/env python3
"""Harness v2 fix-up, applied as one more commit on every arm branch.

The v1 nonce was an unreferenced var; the linker drops it, so many test
binaries stayed byte-identical and Go reused their cached results. v2 puts
the nonce in an init function. v2 also restores the original ci.yaml in
the checkout for scripts/docsgenfiltercheck, which reads it.
Usage: harness_v2.py <checkout> <original-ci-commit>
"""
import re, subprocess, sys

wt, orig = sys.argv[1], sys.argv[2]
p = f"{wt}/.github/workflows/ci.yaml"
s = open(p).read()
OLD = re.compile(r"      # Experiment harness: a new value each run makes Go rebuild and retest\n.*?          cat coderd/database/zz_ci_experiment_nonce.go\n", re.S)
NEW = """      # Experiment harness: a new value each run changes the init code of
      # coderd/database, so every test binary that links it differs from the
      # last run and is retested, like a pull request that touches that
      # package. The original ci.yaml is restored for
      # scripts/docsgenfiltercheck, which reads it.
      - name: Write per-run nonce (experiment)
        shell: bash
        env:
          NONCE: ${{ github.run_id }}-${{ github.run_attempt }}
        run: |
          printf 'package database\\n\\nimport "os"\\n\\nfunc init() {\\n\\t_ = os.Setenv("CODER_CI_EXPERIMENT_NONCE", "%s")\\n}\\n' "$NONCE" > coderd/database/zz_ci_experiment_nonce.go
          cat coderd/database/zz_ci_experiment_nonce.go
          cp .github/race-exp/ci.orig.yaml .github/workflows/ci.yaml
"""
jobs = len(re.findall(r"^  test-go-race-pg[a-z-]*:$", s, re.M))
s2, n = OLD.subn(lambda m: NEW, s)
if n != jobs or n == 0:
    sys.exit(f"replaced {n}, jobs {jobs}")
open(p, "w").write(s2)
import os
os.makedirs(f"{wt}/.github/race-exp", exist_ok=True)
open(f"{wt}/.github/race-exp/ci.orig.yaml", "wb").write(subprocess.check_output(["git", "-C", wt, "show", f"{orig}:.github/workflows/ci.yaml"]))
print(f"v2 applied to {n} jobs")
