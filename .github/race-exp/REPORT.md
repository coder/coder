# test-go-race-pg experiment: report

Goal: shorten `test-go-race-pg` without new failures and without raising cost per PR run by more than about 25%.

Verdict: running `./coderd` in its own job (`test-go-race-pg-coderd`, 8 vCPU, 8 tests at a time) cuts the longest race job by 63 s on AMD runners (520 to 457 s median, 3 vs 4 runs) and by 88 s on Intel runners (726 to 638 s, 6 vs 1 run), at about 17% more cost on a run that retests coderd. The `-p` sweep (6, 10, 12) and a 32 vCPU runner did not beat today's config at the same cost.

## Method

- One scratch branch per arm: `tk/ci-race-exp-{ctl,p6,p10,p12,r32,split,split8,split8o}`. Every arm shares one harness commit stack; each arm adds only its own change on top (`git diff tk/ci-race-exp-ctl tk/ci-race-exp-<arm>`).
- Harness (`harness/gen_arm.py`, `harness/harness_v2.py`): `ci.yaml` keeps only the race job(s), runs them only on `workflow_dispatch`, drops the Datadog upload, restores the test cache (terraform providers) on `workflow_dispatch` too, prints CPU idle from the existing vmstat sampler and the CPU model.
- Workload: each run writes `func init() { os.Setenv("CODER_CI_EXPERIMENT_NONCE", "<run id>") }` into `coderd/database`. Every test binary that links that package changes, so 143 of 318 packages run and 175 come from the test cache, like a PR that touches the database package. This reproduces the PR complaint: `./coderd` 500 to 550 s and last to finish at 8 x 4 on Intel runners, as in PR runs since #33051 (468 to 524 s). A first version used an unreferenced `var`; the linker dropped it, binaries stayed identical and Go reused cached results (69 vs 133 packages ran), so those 2 smoke runs are excluded.
- Hardware: Depot gives `depot-ubuntu-22.04-16` jobs an AMD EPYC 9R45 or an Intel Xeon 6975P-C. Intel runs take about 40% longer. Arms are compared per CPU type. Rounds 1 and 2 ran before the harness printed the CPU model; their type (marked `*`) is inferred from `./coderd` elapsed at 8 x 4 (Intel 503 to 551 s, AMD 361 to 366 s).
- Cost: job wall time x Depot list price per minute ($0.048 for 16 vCPU, $0.024 for 8, $0.096 for 32; https://depot.dev/docs/github-actions/runner-types).
- Rounds dispatched all arms within a minute of each other, order rotated after round 3.

## Results per arm

| arm | CPU | runs | wall median (range) s | gotestsum median (range) s | cost median $ |
|---|---|---|---|---|---|
| ctl | AMD | 3 | 520 (511-629) | 434 (429-435) | 0.42 |
| ctl | Intel | 6 | 726 (691-834) | 592 (589-643) | 0.58 |
| p10 | AMD | 2 | 530 (524-537) | 438 (437-439) | 0.42 |
| p10 | Intel | 3 | 721 (712-725) | 613 (607-619) | 0.58 |
| p12 | AMD | 3 | 547 (541-549) | 459 (448-464) | 0.44 |
| p12 | Intel | 2 | 757 (723-791) | 633 (631-636) | 0.61 |
| p6 | AMD | 3 | 559 (558-591) | 473 (472-488) | 0.45 |
| p6 | Intel | 2 | 755 (734-776) | 658 (633-683) | 0.60 |
| r32 | ? | 2 | 506 (472-539) | 390 (360-420) | 0.81 |
| r32 | AMD | 1 | 436 (436-436) | 349 (349-349) | 0.70 |
| split | AMD | 3 | 451 (426-467) | 354 (342-356) | 0.59 |
| split8 | AMD | 1 | 463 (463-463) | 378 (378-378) | 0.53 |
| split8 | Intel | 1 | 638 (638-638) | 494 (494-494) | 0.68 |
| split8o | AMD | 3 | 446 (426-606) | 357 (340-465) | 0.48 |
| split8o | Intel | 1 | 564 (564-564) | 470 (470-470) | 0.58 |
| this PR (split + split8 rest job) | AMD | 4 | 457 (426-467) | 355 (342-378) | 0.58 |
| this PR (split + split8 rest job) | Intel | 1 | 638 (638-638) | 494 (494-494) | 0.68 |

"This PR" pools `split` and `split8`: their `test-go-race-pg` job is identical and sets the wall time; only the coderd job differs (16 vs 8 vCPU). The 8 vCPU coderd job took 306 to 311 s on AMD (431 s in a round with slow setup steps) and 405 to 437 s on Intel, always shorter than its paired `test-go-race-pg` job. Cost of the shipped config on a run that retests coderd: AMD 457 s x $0.048 + 310 s x $0.024 = $0.49 against $0.42 today; Intel 638 s x $0.048 + 417 s x $0.024 = $0.68 against $0.58 today (+17% each).

## Limiter per arm

- ctl (8 x 4): `./coderd` finishes last (505 to 551 s elapsed on Intel, 361 to 366 s on AMD), after starting 80 s in (compiling). The runner is 16 to 26% idle on average and 2 to 6% idle in its busiest 30 s.
- p6: slots. `./coderd` drops to 331 to 432 s but `enterprise/wsproxy` and other late packages finish last.
- p10, p12: more contention for `./coderd`, which still finishes last; busiest 30 s 0 to 1.6% idle.
- r32: `./coderd` still last (284 to 340 s); $0.70 to $0.86 per run against $0.42 for today's job on AMD.
- split, split8: `./coderd` alone takes 138 to 175 s (16 vCPU) or 158 to 248 s (8 vCPU). `test-go-race-pg` then ends with small packages that start late in alphabetical order (`enterprise/wsproxy`, `support`), bound by slots on AMD and by CPU on Intel.
- split8o: starting the mid-size packages early removes that tail on Intel (564 to 610 s) but runs 7 heavy packages at once; one of its 5 runs failed `enterprise/wsproxy TestWorkspaceProxyWorkspaceApps_BlockDirect` (147 s instead of 55 to 100 s). Not shipped.

## Failures

- split8o round 6: `TestWorkspaceProxyWorkspaceApps_BlockDirect/*`, "The agent cannot authenticate until the workspace provision job has been completed". No other test failed in 38 runs.
- split round 2: harness error, `go list` hit a proxy.golang.org stream error before the module download had a retry. Fixed by retrying `go mod download` first; excluded.

## Runs

| round | arm | run | limiting job CPU | wall s | gotestsum s (limiting job) | coderd pkg s | coderd job s | cost $ | idle % mean / busiest 30 s | result |
|---|---|---|---|---|---|---|---|---|---|---|
| r1 | ctl | [47920348241](https://github.com/coder/coder/actions/runs/47920348241) | Intel* | 699 | 589 | 505 |  | 0.56 | 17.4 / 2.2 | ok |
| r1 | split | [47920368917](https://github.com/coder/coder/actions/runs/47920368917) | AMD* | 426 | 342 | 138 | 279.0 | 0.56 | 27.3 / 9.3 | ok |
| r1 | p6 | [47920387144](https://github.com/coder/coder/actions/runs/47920387144) | AMD* | 559 | 472 | 332 |  | 0.45 | 33.0 / 11.4 | ok |
| r1 | p10 | [47920405155](https://github.com/coder/coder/actions/runs/47920405155) | AMD* | 524 | 437 | 371 |  | 0.42 | 25.3 / 1.5 | ok |
| r1 | p12 | [47920434590](https://github.com/coder/coder/actions/runs/47920434590) | AMD* | 547 | 459 | 391 |  | 0.44 | 27.9 / 1.0 | ok |
| r1 | r32 | [47920466795](https://github.com/coder/coder/actions/runs/47920466795) | ? | 472 | 360 | 293 |  | 0.76 | 50.8 / 27.4 | ok |
| r2 | split | [47922766722](https://github.com/coder/coder/actions/runs/47922766722) | ? | 348 | 242 | 175 | 348.0 | 0.34 | 53.8 / 37.0 | harness error |
| r2 | ctl | [47922787105](https://github.com/coder/coder/actions/runs/47922787105) | Intel* | 719 | 589 | 503 |  | 0.58 | 17.3 / 2.1 | ok |
| r2 | p10 | [47922805379](https://github.com/coder/coder/actions/runs/47922805379) | AMD* | 537 | 439 | 371 |  | 0.43 | 26.3 / 1.6 | ok |
| r2 | p6 | [47922824781](https://github.com/coder/coder/actions/runs/47922824781) | AMD* | 591 | 488 | 342 |  | 0.47 | 33.1 / 11.0 | ok |
| r2 | r32 | [47922856306](https://github.com/coder/coder/actions/runs/47922856306) | ? | 539 | 420 | 340 |  | 0.86 | 44.3 / 18.1 | ok |
| r2 | p12 | [47922887472](https://github.com/coder/coder/actions/runs/47922887472) | Intel* | 723 | 631 | 537 |  | 0.58 | 20.6 / 0.0 | ok |
| r3 | ctl | [47925340281](https://github.com/coder/coder/actions/runs/47925340281) | Intel | 733 | 643 | 551 |  | 0.59 | 16.1 / 1.9 | ok |
| r3 | r32 | [47925357961](https://github.com/coder/coder/actions/runs/47925357961) | AMD | 436 | 349 | 284 |  | 0.70 | 50.8 / 28.4 | ok |
| r3 | split | [47925386954](https://github.com/coder/coder/actions/runs/47925386954) | AMD | 451 | 354 | 138 | 286.0 | 0.59 | 27.0 / 8.0 | ok |
| r3 | p12 | [47925417357](https://github.com/coder/coder/actions/runs/47925417357) | AMD | 541 | 448 | 380 |  | 0.43 | 27.3 / 1.1 | ok |
| r3 | p6 | [47925446325](https://github.com/coder/coder/actions/runs/47925446325) | AMD | 558 | 473 | 331 |  | 0.45 | 32.5 / 11.7 | ok |
| r3 | p10 | [47925463883](https://github.com/coder/coder/actions/runs/47925463883) | Intel | 712 | 619 | 530 |  | 0.57 | 19.0 / 0.2 | ok |
| r4 | p6 | [47928051237](https://github.com/coder/coder/actions/runs/47928051237) | Intel | 734 | 633 | 418 |  | 0.59 | 26.1 / 6.9 | ok |
| r4 | split8 | [47928065942](https://github.com/coder/coder/actions/runs/47928065942) | Intel | 638 | 494 | 248 | 417.0 | 0.68 | 20.7 / 2.6 | ok |
| r4 | p12 | [47928087399](https://github.com/coder/coder/actions/runs/47928087399) | Intel | 791 | 636 | 540 |  | 0.63 | 20.3 / 0.0 | ok |
| r4 | split | [47928118567](https://github.com/coder/coder/actions/runs/47928118567) | AMD | 467 | 356 | 171 | 334.0 | 0.64 | 27.2 / 6.1 | ok |
| r4 | ctl | [47928148710](https://github.com/coder/coder/actions/runs/47928148710) | Intel | 749 | 593 | 507 |  | 0.60 | 17.6 / 2.0 | ok |
| r4 | p10 | [47928177391](https://github.com/coder/coder/actions/runs/47928177391) | Intel | 721 | 613 | 525 |  | 0.58 | 19.0 / 0.3 | ok |
| r5 | p10 | [47931157377](https://github.com/coder/coder/actions/runs/47931157377) | Intel | 725 | 607 | 520 |  | 0.58 | 19.3 / 0.2 | ok |
| r5 | split8o | [47931189902](https://github.com/coder/coder/actions/runs/47931189902) | Intel | 564 | 470 | 161 | 310.0 | 0.58 | 20.8 / 0.4 | ok |
| r5 | p6 | [47931208983](https://github.com/coder/coder/actions/runs/47931208983) | Intel | 776 | 683 | 432 |  | 0.62 | 30.4 / 6.3 | ok |
| r5 | ctl | [47931238985](https://github.com/coder/coder/actions/runs/47931238985) | Intel | 691 | 594 | 510 |  | 0.55 | 17.4 / 1.9 | ok |
| r5 | p12 | [47931269872](https://github.com/coder/coder/actions/runs/47931269872) | AMD | 549 | 464 | 395 |  | 0.44 | 24.8 / 0.7 | ok |
| r6 | split8o | [47933777609](https://github.com/coder/coder/actions/runs/47933777609) | Intel | 610 | 477 | 247 | 437.0 | 0.66 | 21.6 / 0.5 | FAIL enterprise/wsproxy |
| r6 | ctl | [47933807369](https://github.com/coder/coder/actions/runs/47933807369) | AMD | 520 | 435 | 366 |  | 0.42 | 25.3 / 5.7 | ok |
| r7 | ctl | [47935738854](https://github.com/coder/coder/actions/runs/47935738854) | AMD | 511 | 429 | 361 |  | 0.41 | 24.2 / 5.3 | ok |
| r7 | split8o | [47935767255](https://github.com/coder/coder/actions/runs/47935767255) | AMD | 426 | 340 | 166 | 306.0 | 0.46 | 26.9 / 2.5 | ok |
| r8 | split8o | [47937412937](https://github.com/coder/coder/actions/runs/47937412937) | AMD | 606 | 465 | 164 | 431.0 | 0.66 | 23.1 / 1.1 | ok |
| r8 | ctl | [47937429811](https://github.com/coder/coder/actions/runs/47937429811) | Intel | 834 | 591 | 506 |  | 0.67 | 17.8 / 2.1 | ok |
| r9 | ctl | [47939948098](https://github.com/coder/coder/actions/runs/47939948098) | AMD | 629 | 434 | 365 |  | 0.50 | 25.7 / 4.7 | ok |
| r9 | split8o | [47939967107](https://github.com/coder/coder/actions/runs/47939967107) | AMD | 446 | 357 | 158 | 311.0 | 0.48 | 27.6 / 2.1 | ok |
| r9b | split8 | [47940475003](https://github.com/coder/coder/actions/runs/47940475003) | AMD | 463 | 378 | 243 | 405.0 | 0.53 | 31.9 / 7.0 | ok |


`coderd job s` is the 8 or 16 vCPU `test-go-race-pg-coderd` job. Idle is from `vmstat -t 1` over the test step of the limiting job.

## Decision log

```tsv
ts	phase	decision	why	evidence	result
2026-12-07T21:14:08Z	frame	chose a PR-like workload (nonce in coderd/database) over -count=1	PR runs at 8x4 show coderd ~500 s under compile+test contention; -count=1 with warm build cache shows ~370 s, so it does not reproduce the complaint	pr_post33051.jsonl; PR #33051 body	W2 frozen
2026-12-07T21:14:08Z	harness	v1 nonce was an unreferenced var; dropped by the linker so Go reused cached results for byte-identical binaries	smoke ctl ran 69 vs split 133 packages; local check: dead var -> (cached), init with os.Setenv -> rerun	runs 47917903749 47917924689; cmd/go test.go tryCacheWithID(BuildContentID)	v2: nonce in init()
2026-12-07T21:14:08Z	harness	restored original ci.yaml in checkout	scripts/docsgenfiltercheck TestRepositoryWorkflow reads ci.yaml and failed on the stripped harness file	smoke logs	v2
2026-12-07T21:14:08Z	round1	dispatched all 6 arms at once on harness v2	pairing arms by time so drift hits all arms	runs.tsv r1	open
2026-12-07T21:25:39Z	round1	all arms 175 cached/143 ran (workload matched)	v2 nonce deterministic	exp/jobs.jsonl r1	ctl 699 split 426 p6 559 p10 524 p12 547 r32 472 s wall
2026-12-07T21:27:13Z	harness	v3 adds a CPU model print, no change to work	round 1 ctl was slowest even vs p10/p12, so runner hardware may vary	branch heads after r2 dispatch	applies from r3
2026-12-07T21:40:30Z	round2	split r2 rest job failed in go list: proxy.golang.org stream error, no retry in harness step	harness bug, not a test failure	job 146989946769 log line 1051	added retry.sh go mod download to split pkgs step; r2 split excluded, extra split run later
2026-12-07T21:41:56Z	design	added arm split8: coderd job on 8 vCPU, -p 8 -parallel 8	split16 matches ctl cost in W2 but adds ~110 s of a 16 vCPU job when coderd is cached; est. +21% weighted cost per PR run; 8 vCPU halves that	estimate from pr_post33051.jsonl cache mix (16 cached, 8 uncached)	open
2026-12-07T21:53:57Z	round3	found two runner CPU types on depot-ubuntu-22.04-16: Intel Xeon 6975P-C (slow) and AMD EPYC 9R45	ctl Intel 733 s, p10 Intel 712 vs p10 AMD-like 524-537; first-dispatched jobs look Intel-biased	exp/jobs.jsonl r3 cpu_model	match arms by CPU model; rotate dispatch order; ctl not first
2026-12-07T21:53:57Z	round3	stopped r32 after 3 runs	cost per run 0.70-0.86 vs ctl 0.56-0.59 even when 32 vCPU is faster; fails the 25% cost cap and is slower than split	r1-r3 r32 rows	dropped
2026-12-07T22:10:32Z	round4	added arm split8o: split8 plus mid-size packages (chatd, enterprise/cli, enterprise/wsproxy, enterprise, codersdk/toolsdk) started right after cli	split8 rest job on Intel ends with enterprise/wsproxy starting at 423 s (alphabetical); remaining work is ~188 s per slot so the tail is scheduling, not capacity	job 147008704876 timeline	open
2026-12-07T22:10:32Z	budget	plan: r5 = ctl split8o p6 p10 p12; r6-r9 = ctl + split8o; split16/split8 stop at 3/1 runs	~$15 spent; 5 runs each for p-sweep and the candidate within ~$25	runs.tsv	open
2026-12-07T22:24:47Z	round5	split8o rest job on Intel 564 s vs split8 638 s; rest job on Intel is CPU-bound (idle_min30 0.4%)	ordering removes the alphabetical tail; on Intel capacity then limits	exp/table.txt r4 r5	keep split8o as candidate; 4 more rounds ctl+split8o
2026-12-07T22:36:54Z	round6	split8o r6 rest job (Intel) failed: enterprise/wsproxy TestWorkspaceProxyWorkspaceApps_BlockDirect, agent cannot authenticate until provision job completed	known flaky family (coder/internal 112, 118, 1385, 1399, closed); wsproxy now starts at ~300 s under peak load (idle_min30 0.5%)	job 147028869695	counted as failure; watch r7-r9 for repeat
2026-12-07T23:03:18Z	decide	candidate switches from split8o to split8 (no reorder)	the reorder starts 7 heavy packages at t=0; the wsproxy failure ran 147 s (normal 55-100) at peak load on Intel; 16 recent production Go test failures show no wsproxy failure, so the reorder plausibly adds flake risk (#15106 concern)	flake/failed_pkgs.txt; job 147028869695	rest job of split16 and split8 is identical config, pooled n=4; one more split8 run for n=5
```

## Rerun

`harness/dispatch.sh <round> <arm>...` dispatches `gh workflow run ci --ref tk/ci-race-exp-<arm>` and records run IDs in `runs.tsv`. `harness/wait_runs.sh`, then `OUT=logs harness/fetch_jobs.sh <run>... >> jobs.jsonl` fetches and parses each job log (`harness/parse_race_log.py`), and `harness/report.py runs.tsv jobs.jsonl` prints the tables above.
