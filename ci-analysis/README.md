# CI speed analysis (scratch branch, not for merge)

These scripts measure where `ci.yaml` time goes on coder/coder. They produced
`ci-speed-map.html`, from 400 `ci.yaml` runs between Dec 4 and Dec 7 2026.

## Run it

```sh
python3 fetch.py /tmp/ci-data 400 220   # read-only gh api calls, about 1 minute
python3 analyze.py /tmp/ci-data
```

`analyze.py` covers first-attempt green PR runs. It prints:

- the p50 and p90 wait for the `required` check;
- which required job finished last;
- p50 and p90 duration and p90 queue time for each job;
- the slowest steps;
- the runner cost of each PR run at Depot list prices.

Keep `REQUIRED` in sync with `required.needs` in `.github/workflows/ci.yaml`.

## Findings in short (Dec 4–7 2026)

- **Wait:** a PR waits 10.2 min p50 and 16.5 min p90 for `required`, on first attempts only. Counting reruns, it waits 10.6 and 19.1 min.
- **Last job:** `test-e2e` finishes last in 39% of runs and `test-go-race-pg` in 39%, so fix both together.
- **Race job:** keep 8×4 (#33051). It finishes 2 to 2.7 min sooner than 4×4 at each cache level, even though the `coderd` package itself slows from 305 s to 506 s.
- **Flakes:** `test-go-pg-17` flakes rose from 4% to 23% after the 16×16 change (#33021).
- **Main:** 41% of completed main runs were red, and none was a real break.
- **More:** see `ci-speed-map.html` for 27 opportunities, each with a saving, effort, risk and file:line.

## Lessons from the adversarial review

- **Group by the effective setting.** Read the setting a run actually used (`-p`) from its job log. Don't split runs by the time a workflow change merged: PRs on stale bases keep the old config.
- **Compare whole jobs.** Compare total job time (`gotestsum DONE`) grouped by how many packages came from cache, not one package's time.
- **Keep PR and push runs apart.** Push runs use `-count=1` for some jobs and Pixel auto-review for Storybook.
- **Drop reruns.** GitHub resets `run_started_at` on a rerun but keeps the attempt-1 job timestamps, which produces fake short waits.
- **Model fixes only where they apply.** Apply a what-if change only to runs that don't already have it.
- **Check the rollup.** The check-runs API and a PR's `statusCheckRollup` can disagree.

## reference/

These are copies of the scripts the analyst and adversary agents wrote, kept as reference.

- **Paths:** they hard-code absolute paths to Xum scratch folders that no longer exist. Point them at your `fetch.py` output before you run them.
- **`go-tests/`:** parses `go test` package timings from race-job logs.
- **`adversary-*`:** reproduces each finding of the review. Start with these:
  - `f1_race.py`: 8×4 vs 4×4 grouped by cache level.
  - `f2_whatif.py`: per-fix what-if savings.
  - `t8.py`: the wait with and without reruns.
  - `repro_gate.sh`: the `create` event's `required` check vs the PR rollup.
  - `repro_flake.py`: main red rate after the flake fixes.

---
_Generated with [`xum`](https://github.com/coder/xum) • Model: `anthropic:claude-opus-5-5` • Thinking: `high`_
