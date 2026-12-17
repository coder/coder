---
title: Scale testing
description: How Coder scale-tests Agent Relay, and the results of recent tests.
---

> [!NOTE]
> Agent Relay requires a [Premium license](https://coder.com/pricing#compare-plans).

We scale-test Agent Relay to answer two questions:

- What happens when many sessions arrive at the same moment?
- What does Agent Relay need to keep many sessions running?

This page shows the results of recent tests and explains how we run them.
The results are for reference only.
They are not sizing guidelines for your deployment.

A session is one task that a developer gives to a coding agent, such as Claude Code, and that runs in a Coder workspace.
A pool maps one pool of the provider to one Coder organization and one template.
A handoff is the work Agent Relay does for one new session: it takes the session from the provider and gets a workspace for it.
For how Agent Relay works, refer to [Agent Relay](./index.md#key-concepts).

## Recent scale tests

Each row is the largest load of that kind that Agent Relay handled in our tests.
We did not look for the most that it can handle.

<!-- scale-results:start -->

| Agent Relay version    | Last tested | Test                      | Sessions | Pools | Relay CPU limit | Relay memory limit | Peak CPU used   | Peak memory used | Last session taken after | Result                           |
|------------------------|-------------|---------------------------|----------|-------|-----------------|--------------------|-----------------|------------------|--------------------------|----------------------------------|
| `v0.17.0-266-g2abd884` | Dec 7, 2026 | Sessions arriving at once | 1,000    | 1     | 2&nbsp;cores    | 1&nbsp;GiB         | 0.12&nbsp;cores | 53&nbsp;MiB      | 7&nbsp;min               | Every session got its workspace  |
| `v0.17.0-266-g2abd884` | Dec 7, 2026 | Sessions already running  | 1,000    | 1     | 2&nbsp;cores    | 1&nbsp;GiB         | 0.09&nbsp;cores | 42&nbsp;MiB      | no new sessions          | Every workspace was kept running |

<!-- scale-results:end -->

> [!NOTE]
> Coder and the provider are simulated in these tests.
> No real workspace is built, and no request reaches the provider.
> Refer to [What the tests do not cover](#what-the-tests-do-not-cover).

## How we test

The test runs the Agent Relay binary of the version in the table.
It runs in its own container, with its own CPU and memory limits, so we can report what it used.

Agent Relay sits between two services, and the test replaces both:

- **A simulated Coder API.**
  It answers the requests that Agent Relay sends, such as creating a workspace and reading a build.
  A build is a timer, so no workspace is built and no infrastructure is provisioned.
- **A simulated Claude Code API.**
  It hands out sessions when Agent Relay polls for them.
  No provider is called.

The simulated services answer from memory and record every request they receive.
Because Agent Relay pulls its work from the provider, the test creates load by adding sessions to the simulated provider's queue.
The records of the simulated services tell us when each session was offered, taken, and given a workspace.

Agent Relay itself is not changed for the test.

### Kinds of test

| Test                      | What it simulates                                                              | What it shows                                                                     |
|---------------------------|--------------------------------------------------------------------------------|-----------------------------------------------------------------------------------|
| Sessions arriving at once | Many developers or an automation start sessions in the same moment.            | How long the last session waits before Agent Relay takes it, and what that costs. |
| Sessions already running  | Many sessions are in progress and no new ones arrive, as during a working day. | What Agent Relay needs to watch running sessions and keep their workspaces alive. |

### A healthy deployment

The simulated services answer with delays that we chose to resemble a healthy deployment.
We did not measure them on a real deployment.
[Test environment](#test-environment) lists them.
No request is failed on purpose.

## Test environment

Each version was tested in the environment under it.

<!-- scale-environment:start -->

### Agent Relay `v0.17.0-266-g2abd884`

The tests ran in a Coder workspace with 17 CPUs and 17.6 GiB of memory.

- Agent Relay: 1 instance, CPU limit 2&nbsp;cores, memory limit 1&nbsp;GiB.
- Pools: 1 Claude Code.
- Simulated services and load generator: CPU limit 4&nbsp;cores, memory limit 4&nbsp;GiB.
- Simulated Coder API: half of its answers took under 50&nbsp;ms, and 95% took under 200&nbsp;ms.
- Simulated Claude Code API: half of its answers took under 100&nbsp;ms, and 95% took under 300&nbsp;ms.
- Simulated workspace build: 1&nbsp;min&nbsp;6&nbsp;s from the request to a ready workspace.

<!-- scale-environment:end -->

## What the results mean

### Agent Relay uses few resources

The table shows the most CPU and memory that Agent Relay used during each test, beside what it was allowed.
Agent Relay spends little time of its own on a session.
Most of the time of a handoff is spent waiting for the provider and for Coder.

### Your Coder deployment sets how fast a pool starts sessions

A pool takes one session at a time.
For each one, Agent Relay waits for the provider and for the Coder API before it takes the next.
So the time those services take sets how quickly a pool works through a large number of new sessions.

What this means for you:

- If many sessions start at once on one pool, every session gets a workspace, but the last ones wait.
- A faster Coder API shortens that wait.
  Giving Agent Relay more CPU or memory does not.
- Sessions that are already running are not affected.

## How success is judged

A test is successful when:

- Agent Relay failed no session.
- Agent Relay did not crash or restart.
- Agent Relay logged no errors.

A test is shown on this page only when its numbers could be trusted.
We check this for every run, and a run that fails the check is not reported.

## What the tests do not cover

- **Real workspaces.**
  Build times depend on your templates, provisioners, and infrastructure.
- **Real network conditions.**
  The simulated services run on the same machine as Agent Relay, without TLS.
- **Provider rate limits.**
  The simulated provider never slows or rejects Agent Relay.
- **More than one pool.**
- **Grok Build.**
  Only Claude Code is tested so far.
- **More than one Agent Relay instance.**

To learn how your own deployment performs, [monitor Agent Relay](./monitoring/index.md) while it serves real sessions.

## Next steps

- [Set up Agent Relay](./setup.md)
- [Monitor Agent Relay](./monitoring/index.md)
- [Scale testing for Coder](../install/validate/scale-testing.md)
