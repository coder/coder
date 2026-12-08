# Backend

This guide is designed to support both Coder engineers and community contributors in understanding our backend systems and getting started with development.

Coder’s backend powers the core infrastructure behind workspace provisioning, access control, and the overall developer experience. As the backbone of our platform, it plays a critical role in enabling reliable and scalable remote development environments.

The purpose of this guide is to help you:

* Understand how the various backend components fit together.
* Navigate the codebase with confidence and adhere to established best practices.
* Contribute meaningful changes - whether you're fixing bugs, implementing features, or reviewing code.

Need help or have questions? Join the conversation on our [Discord server](https://discord.com/invite/coder) — we’re always happy to support contributors.

## Platform Architecture

To understand how the backend fits into the broader system, we recommend reviewing the following resources:

* [General Concepts](../docs/install/plan/sizing/index.md#general-concepts): Essential concepts and language used to describe how Coder is structured and operated.

* [Architecture](../docs/install/plan/architecture.md): A high-level overview of the infrastructure layout, key services, and how components interact.

These sections provide the necessary context for navigating and contributing to the backend effectively.

## Tech Stack

Coder's backend is built using a collection of robust, modern Go libraries and internal packages. Familiarity with these technologies will help you navigate the codebase and contribute effectively.

### Core Libraries & Frameworks

* [go-chi/chi](https://github.com/go-chi/chi): lightweight HTTP router for building RESTful APIs in Go
* [golang-migrate/migrate](https://github.com/golang-migrate/migrate): manages database schema migrations across environments
* [hashicorp/terraform-config-inspect](https://github.com/hashicorp/terraform-config-inspect): used for parsing and analyzing Terraform configurations
* [coder/pq](https://github.com/coder/pq) *(forked)*: PostgreSQL driver forked to support rotating authentication tokens via `driver.Connector`
* [coder/tailscale](https://github.com/coder/tailscale) *(forked)*: enables secure, peer-to-peer connectivity, forked to apply internal patches pending upstreaming
* [coder/wireguard-go](https://github.com/coder/wireguard-go) *(forked)*: WireGuard networking implementation, forked to fix a data race and adopt the latest gVisor changes
* [coder/ssh](https://github.com/coder/ssh) *(forked)*: customized SSH server based on `gliderlabs/ssh`, forked to include Tailscale-specific patches and avoid complex subpath dependencies
* [coder/bubbletea](https://github.com/coder/bubbletea) *(forked)*: terminal UI framework for CLI apps, forked to remove an `init()` function that interfered with web terminal output

### Coder libraries

* [coder/terraform-provider-coder](https://github.com/coder/terraform-provider-coder): official Terraform provider for managing Coder resources via infrastructure-as-code
* [coder/websocket](https://github.com/coder/websocket): minimal WebSocket library for real-time communication
* [coder/serpent](https://github.com/coder/serpent): CLI framework built on `cobra`, used for large, complex CLIs
* [coder/guts](https://github.com/coder/guts): generates TypeScript types from Go for shared type definitions
* [coder/wgtunnel](https://github.com/coder/wgtunnel): WireGuard tunnel server for secure backend networking

## Repository Structure

The Coder backend is organized into multiple packages and directories, each with a specific purpose. Here's a high-level overview of the most important ones:

* [agent](../agent): core logic of a workspace agent, supports DevContainers, remote SSH, startup/shutdown script execution. Protobuf definitions for DRPC communication with `coderd` are kept in [proto](../agent/proto).
* [cli](../cli): CLI interface for `coder` command built on [coder/serpent](https://github.com/coder/serpent). Input controls are defined in [cliui](../cli/cliui), and [testdata](../cli/testdata) contains golden files for common CLI calls
* [cmd](../cmd): entry points for CLI and services, including `coderd`
* [coderd](../coderd): the main API server implementation with [chi](https://github.com/go-chi/chi) endpoints
  * [audit](../coderd/audit): audit log logic, defines target resources, actions and extra fields
  * [autobuild](../coderd/autobuild): core logic of the workspace autobuild executor, periodically evaluates workspaces for next transition actions
  * [httpmw](../coderd/httpmw): HTTP middlewares mainly used to extract parameters from HTTP requests (e.g. current user, template, workspace, OAuth2 account, etc.) and storing them in the request context
  * [prebuilds](../coderd/prebuilds): common interfaces for prebuild workspaces, feature implementation is in [enterprise/prebuilds](../enterprise/coderd/prebuilds)
  * [provisionerdserver](../coderd/provisionerdserver): DRPC server for [provisionerd](../provisionerd) instances, used to validate and extract Terraform data and resources, and store them in the database.
  * [rbac](../coderd/rbac): RBAC engine for `coderd`, including authz layer, role definitions and custom roles. Built on top of [Open Policy Agent](https://github.com/open-policy-agent/opa) and Rego policies.
  * [telemetry](../coderd/telemetry): records a snapshot with various workspace data for telemetry purposes. Once recorded the reporter sends it to the configured telemetry endpoint.
  * [tracing](../coderd/tracing): extends telemetry with tracing data consistent with [OpenTelemetry specification](https://github.com/open-telemetry/opentelemetry-specification/blob/main/specification/protocol/exporter.md)
  * [workspaceapps](../coderd/workspaceapps): core logic of a secure proxy to expose workspace apps deployed in a workspace
  * [wsbuilder](../coderd/wsbuilder): wrapper for business logic of creating a workspace build. It encapsulates all database operations required to insert a build record in a transaction.
* [database](../coderd/database): schema migrations, query logic, in-memory database, etc.
  * [db2sdk](../coderd/database/db2sdk): translation between database structures and [codersdk](../codersdk) objects used by coderd API.
  * [dbauthz](../coderd/database/dbauthz): AuthZ wrappers for database queries, ideally, every query should verify first if the accessor is eligible to see the query results.
  * [dbfake](../coderd/database/dbfake): helper functions to quickly prepare the initial database state for testing purposes (e.g. create N healthy workspaces and templates), operates on higher level than [dbgen](../coderd/database/dbgen)
  * [dbgen](../coderd/database/dbgen): helper functions to insert raw records to the database store, used for testing purposes
  * [dbmock](../coderd/database/dbmock): a store wrapper for database queries, useful to verify if the function has been called, used for testing purposes
  * [dbpurge](../coderd/database/dbpurge): simple wrapper for periodic database cleanup operations
  * [migrations](../coderd/database/migrations): an ordered list of up/down database migrations, use `./create_migration.sh my_migration_name` to modify the database schema
  * [pubsub](../coderd/database/pubsub): PubSub implementation using PostgreSQL and in-memory drop-in replacement
  * [queries](../coderd/database/queries): contains SQL files with queries, `sqlc` compiles them to [Go functions](../coderd/database/queries.sql.go)
  * [sqlc.yaml](../coderd/database/sqlc.yaml): defines mappings between SQL types and custom Go structures
* [codersdk](../codersdk): user-facing API entities used by CLI and site to communicate with `coderd` endpoints
* [dogfood](../dogfood): build inputs for the images used by Coder's dogfood workspaces. The workspace templates that consume these images live in an internal Coder infrastructure repository.
* [enterprise](../enterprise): enterprise-only features, notice similar file structure to repository root (`audit`, `cli`, `cmd`, `coderd`, etc.)
  * [coderd](../enterprise/coderd)
    * [prebuilds](../enterprise/coderd/prebuilds): core logic of prebuilt workspaces - reconciliation loop
* [provisioner](../provisioner): supported implementation of provisioners, Terraform and "echo" (for testing purposes)
* [provisionerd](../provisionerd): core logic of provisioner runner to interact provisionerd server, depending on a job acquired it calls template import, dry run or a workspace build
* [pty](../pty): terminal emulation for agent shell
* [support](../support): compile a support bundle with diagnostics
* [tailnet](../tailnet): core logic of Tailnet controller to maintain DERP maps, coordinate connections with agents and peers
* [vpn](../vpn): Coder Desktop (VPN) and tunneling components

## Testing

The Coder backend includes a rich suite of unit and end-to-end tests. A variety of helper utilities are used throughout the codebase to make testing easier, more consistent, and closer to real behavior.

### [clitest](../cli/clitest)

* Spawns an in-memory `serpent.Command` instance for unit testing
* Configures an authorized `codersdk` client
* Once a `serpent.Invocation` is created, tests can execute commands as if invoked by a real user

### [ptytest](../pty/ptytest)

* `ptytest` attaches to a `serpent.Invocation` and simulates TTY input/output
* `pty` provides matchers and "write" operations for interacting with pseudo-terminals

### [coderdtest](../coderd/coderdtest)

* Provides shortcuts to spin up an in-memory `coderd` instance
* Can start an embedded provisioner daemon
* Supports multi-user testing via `CreateFirstUser` and `CreateAnotherUser`
* Includes "busy wait" helpers like `AwaitTemplateVersionJobCompleted`
* [oidctest](../coderd/coderdtest/oidctest) can start a fake OIDC provider

### [testutil](../testutil)

* General-purpose testing utilities, including:
  * [chan.go](../testutil/chan.go): helpers for sending/receiving objects from channels (`TrySend`, `RequireReceive`, etc.)
  * [duration.go](../testutil/duration.go): set timeouts for test execution
  * [eventually.go](../testutil/eventually.go): repeatedly poll for a condition using a ticker
  * [port.go](../testutil/port.go): select a free random port
  * [prometheus.go](../testutil/prometheus.go): validate Prometheus metrics with expected values
  * [pty.go](../testutil/pty.go): read output from a terminal until a condition is met
  * [wait_buffer.go](../testutil/wait_buffer.go): thread-safe `io.Writer` that blocks until accumulated output contains a signal (`WaitFor`, `WaitForNth`, `WaitForCond`)

### [dbtestutil](../coderd/database/dbtestutil)

* Allows choosing between real and in-memory database backends for tests
* `WillUsePostgres` is useful for skipping tests in CI environments that don't run Postgres

### [quartz](https://github.com/coder/quartz/tree/main)

* Provides a mockable clock or ticker interface
* Allows manual time advancement
* Useful for testing time-sensitive or timeout-related logic

### PostgreSQL 17 CI timings

The full PG17 job runs `go test` with `-count=1`, the `testsmallbatch` tag, and `./...`.
The Go timer starts after checkout and tool setup. Use the job's start and completion times
when measuring how long contributors wait for this check.

| Hosted comparison | Entire job | Go suite |
| --- | ---: | ---: |
| [16 vCPUs, single database server](https://github.com/coder/coder/actions/runs/47933208084/job/147027076364) | 6m10s | 280.6s |
| [32 vCPUs, single database server](https://github.com/coder/coder/actions/runs/47948676487/job/147080897261) | 3m22s | 133.9s |
| [32 vCPUs, 12 database servers](https://github.com/coder/coder/actions/runs/47950017263/job/147085668611) | 2m48s | 106.8s |
| [32 vCPUs, native PostgreSQL and concurrent checkout](https://github.com/coder/coder/actions/runs/48023753094/job/147331640749) | 2m24s | 106.5s |

All four runs checked 405 packages and reported 38,829 outcomes, including 56 skips.
A local profile counted 6,782 database creates and drops. Those operations take checkpoints
and contend when many packages share one server. CI gives each worker an authenticated
Unix socket to its own PostgreSQL server on the same runner. Each fixture still clones its
own database. Starting long packages early and dividing the largest ones at top-level test
boundaries reduced the time spent waiting for the last package. New tests, examples, and
fuzz seeds are included automatically. [Benchmark results and further experiments](https://github.com/coder/coder/pull/33081)

To measure setup and teardown, take the time from the first runner step to job completion
and subtract the duration reported by gotestsum. This includes checkout, reporting, and
post-job cleanup. The earlier 32-vCPU Docker job spent 46.9 seconds here. CI now fetches
the full checkout, starts checksum-pinned PostgreSQL 17.12 on tmpfs, and prepares the
locked Go, Terraform, and gotestsum tools concurrently. The job checks out every tracked
file and verifies authenticated access to all 12 servers before starting the suite.

With the per-test timing artifact upload enabled, the full job took 136 seconds. Runner
startup accounted for 20 seconds, Go for 104.638 seconds, and setup and teardown for
11.362 seconds. This run and its current main baseline both reported 38,831 test outcomes
across 405 packages, including 56 skips.
[Earlier Docker run](https://github.com/coder/coder/actions/runs/47955514356/job/147104513236),
[main baseline](https://github.com/coder/coder/actions/runs/48024573882/job/147337510753),
and [optimized run](https://github.com/coder/coder/actions/runs/48026185972/job/147339752288).

## Quiz

Try to find answers to these questions before jumping into implementation work — having a solid understanding of how Coder works will save you time and help you contribute effectively.

1. When you create a template, what does that do exactly?
2. When you create a workspace, what exactly happens?
3. How does the agent get the required information to run?
4. How are provisioner jobs run?

## Recipes

### Adding database migrations and fixtures

#### Database migrations

Database migrations are managed with
[`migrate`](https://github.com/golang-migrate/migrate).

To add new migrations, use the following command:

```sh
./coderd/database/migrations/create_migration.sh my name
/home/coder/src/coder/coderd/database/migrations/000070_my_name.up.sql
/home/coder/src/coder/coderd/database/migrations/000070_my_name.down.sql
```

Then write queries into the generated `.up.sql` and `.down.sql` files and commit
them into the repository. The down script should make a best-effort to retain as
much data as possible.

`create_migration.sh` also updates
[`migrations/LATEST`](../coderd/database/migrations/LATEST) to name your new
migration. Commit it with the migration. Every PR that adds a migration changes
that file, so when another migration merges first, GitHub reports your PR as
conflicting instead of letting it merge a duplicate migration number. To fix it,
merge `main` into your branch, and while the `LATEST` conflict is still open,
run `./coderd/database/migrations/fix_migration_numbers.sh`. The script
renumbers your migrations if their numbers are taken, rewrites `LATEST`, and
stages the result, so you don't need to edit the conflict by hand. Then commit.
`make lint` fails if `LATEST` does not name the newest migration or if two
migrations share a number.

If you rebase instead, don't run `fix_migration_numbers.sh` at a rebase stop.
On a branch with more than one migration commit, it can leave two migrations
with the same number or swap their order, and `make lint` does not catch a
swapped order. At each stop, run `./scripts/check_migrations_latest.sh --write`
and `git add coderd/database/migrations/LATEST`, then continue the rebase. When
the rebase finishes, run `fix_migration_numbers.sh` once and commit the result.

Every pair of open PRs that add migrations conflicts on `LATEST`, even when
their numbers don't collide. This includes stacked PRs: once the lower PR
squash-merges, the next PR conflicts. Running `fix_migration_numbers.sh` keeps
numbers that are still free and only rewrites `LATEST`. If the lower PR was
renumbered onto your migration's number, the script fails and lists both
migrations. Rename yours to the next free number with `git mv` and run it again.
When a cherry-pick, backport, or revert conflicts on `LATEST`, resolve it with
`./scripts/check_migrations_latest.sh --write`, which names the newest migration
on the current branch.

Run `make gen` to generate models.

#### Database fixtures (for testing migrations)

There are two types of fixtures that are used to test that migrations don't
break existing Coder deployments:

* Partial fixtures
  [`migrations/testdata/fixtures`](../coderd/database/migrations/testdata/fixtures)
* Full database dumps
  [`migrations/testdata/full_dumps`](../coderd/database/migrations/testdata/full_dumps)

Both types behave like database migrations (they also
[`migrate`](https://github.com/golang-migrate/migrate)). Their behavior mirrors
Coder migrations such that when migration number `000022` is applied, fixture
`000022` is applied afterwards.

Partial fixtures are used to conveniently add data to newly created tables so
that we can ensure that this data is migrated without issue.

Full database dumps are for testing the migration of fully-fledged Coder
deployments. These are usually done for a specific version of Coder and are
often fixed in time. A full database dump may be necessary when testing the
migration of multiple features or complex configurations.

To add a new partial fixture, run the following command:

```sh
./coderd/database/migrations/create_fixture.sh my fixture
/home/coder/src/coder/coderd/database/migrations/testdata/fixtures/000070_my_fixture.up.sql
```

Then add some queries to insert data and commit the file to the repo. See
[`000024_example.up.sql`](../coderd/database/migrations/testdata/fixtures/000024_example.up.sql)
for an example.

To create a full dump, run a fully fledged Coder deployment and use it to
generate data in the database. Then shut down the deployment and take a snapshot
of the database.

```sh
mkdir -p coderd/database/migrations/testdata/full_dumps/v0.12.2 && cd $_
pg_dump "postgres://coder@localhost:..." -a --inserts >000069_dump_v0.12.2.up.sql
```

Make sure sensitive data in the dump is desensitized, for instance names,
emails, OAuth tokens and other secrets. Then commit the dump to the project.

To find out what the latest migration for a version of Coder is, use the
following command:

```sh
git ls-files v0.12.2 -- coderd/database/migrations/*.up.sql
```

This helps in naming the dump (e.g. `000069` above).
