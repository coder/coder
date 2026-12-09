# Reproduce the PostgreSQL shard initials

## Replay the original measurements

Run this from the directory containing `initials.py` and `recorded.zip` using Python 3.11 or later.

```sh
python3 initials.py recorded.zip
```

`recorded.zip` contains the timing events, Go and PostgreSQL CPU totals combined per worker, and package selections from the original local run. It used 26 workers, each with an independent PostgreSQL 17 server, `GOMAXPROCS=2`, `GOGC=250`, and `-parallel=2`. The test commands used `-count=1`, `-tags=testsmallbatch`, and the package arguments and `-p` values in `worker-plan.json` inside the archive.

The script divides each interval among the active packages and then among their running top-level tests. It uses those shares to split each worker's measured CPU time among its tests. It adds the costs of tests with the same initial, then assigns each initial to the lightest group, starting with the most expensive initial. The output includes the last group. The CI runner uses the complement of the earlier groups as its last shard so new tests, examples, and fuzz seeds also run.

## Collect new timings

Use a disposable Linux runner with Bash, Python 3.11 or later, the Go and Terraform versions from the checkout's `mise.toml`, `psql`, `curl`, `unzip`, `sudo`, and port 5432 free. Run from the root of a Coder checkout that has `.github/scripts/start-postgres.sh`. Set `tuning` to the absolute path of the directory containing `initials.py`.

```bash
tuning=/absolute/path/to/pg-shard-tuning
(
  set -euo pipefail
  RUNNER_TEMP=$(mktemp -d)
  export RUNNER_TEMP
  export GOTMPDIR="$RUNNER_TEMP/go-tmp"
  export PG_WORKERS=1 PG_SOCKETS="$RUNNER_TEMP/pg-sockets"
  export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null
  export CI=true GITHUB_ACTIONS=true CODER_TEST_MEMORY_LIMIT_MIB=6144
  export TS_DEBUG_DISCO=true TS_DEBUG_DERP=true GOMAXPROCS=2 GOGC=250
  export LC_ALL=en_US.UTF-8 LC_CTYPE=en_US.UTF-8
  unset CODER_URL CODER_SESSION_TOKEN CODER_AGENT_TOKEN CODER_AGENT_URL CODER_TEST_PG_SOCKET_DIR
  unset CODER_PG_CONNECTION_URL DB_FROM
  mkdir -p "$GOTMPDIR" "$RUNNER_TEMP/traces"
  cleanup() {
    if [[ -f "$RUNNER_TEMP/postgres/0/postmaster.pid" ]]; then
      "$RUNNER_TEMP/postgres/bin/pg_ctl" -D "$RUNNER_TEMP/postgres/0" -m fast -w stop
    fi
    if mountpoint -q "$RUNNER_TEMP/postgres"; then
      sudo umount "$RUNNER_TEMP/postgres"
    fi
  }
  trap cleanup EXIT
  .github/scripts/start-postgres.sh 17

  for package in coderd cli enterprise/coderd coderd/x/chatd; do
    trace="$RUNNER_TEMP/traces/${package//\//-}.json"
    go test -json -count=1 -tags=testsmallbatch -timeout=25m -p=1 -parallel=2 \
      "./$package" >"$trace"
  done
  python3 "$tuning/initials.py" "$RUNNER_TEMP"/traces/*.json
  trap - EXIT
  cleanup
  printf 'Traces saved in %s\n' "$RUNNER_TEMP/traces"
)
```

This measures each package in a single command. The calculation can use its relative test timings directly because scaling every test cost in a package by the same factor leaves the groups unchanged. Use the replay to recover the checked-in initials exactly. Fresh timings can produce different groups as the tests, runner, and PostgreSQL setup change.
