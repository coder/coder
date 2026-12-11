---
title: Releases
description: Learn about Coder's release channels, versioning, and schedule so you can plan upgrades.
icon_path: ./images/icons/star.svg
---

Coder releases are cut directly from the `main` branch of the [coder/coder repo](https://github.com/coder/coder).
For a full list of releases, you can visit [coder/coder's Releases](https://github.com/coder/coder/releases).
Alternatively, if you just want the latest CLI, you can visit the [Coder Downloads page](https://coder.com/downloads).

This page explains details about our release versioning scheme, schedules, terminology, and support periods.

We recommend enterprise customers test the compatibility of new releases with their infrastructure on a staging environment before upgrading a production deployment.

## Release versioning

Coder releases follow a semantic versioning scheme.
Each release takes the format `vX.Y.Z`:

- `X` is the major version. The current major version of Coder is `2`.
- `Y` is the minor version.
  The docs will also refer to the minor version as the combined `vX.Y`.
- `Z` is the specific release, also referred to as the hotfix or patch release for a given minor version.

The Coder Team handles releasing minor versions differently from releasing patches.
This section includes details on each.

### Minor versions

Generally, the Coder Team publishes new minor versions on the first Tuesday of every month.
The release of a new minor version is always patch release `0` (for example, `vX.Y.0`).
The date of a `.0` release for a given minor version is the same as a minor version's *release date*.

#### January releases

Minor versions on the first Tuesday of January are **not** guaranteed to occur, due to limited availability of the Coder Team during the December holiday season.
However, an ad-hoc release might still occur.
Do not rely on the availability of a January minor release.
If needed, reach out to Coder Support or your account team directly to determine if one will be occurring closer to the release date.

### Patch releases

The Coder Team ships bug fixes and security patches between minor releases as patch releases, such as `v2.38.5`.
Patch releases don't follow a fixed schedule.
That being said, each minor version, on average, has a new patch release about once a week.

A patch release becomes unsupported when a newer patch release on the same minor version is published.
This means that you should apply the latest patch release to your Coder deployment to get the latest bug fixes and security patches.
The Coder Support Team may ask you during troubleshooting to apply the latest patch release as a troubleshooting step.

To request a patch release for an issue that affects your deployment, [contact Coder support](../support/index.md) with your Coder version, the impact, and any deadline.
To test a fix before it's released, use the `preview` image described in [Release schedule](#release-schedule).

Fixes are backported to the release branches that are eligible for them:

| Release channel          | Backported fixes                        |
|--------------------------|-----------------------------------------|
| Mainline                 | Bug fixes and security patches          |
| Stable                   | Bug fixes and security patches          |
| Security Support         | Security patches and CVE fixes          |
| Extended Support Release | Critical bug fixes and security patches |

The Coder Team decides which releases receive a bug fix based on its severity and how likely users on each release are to encounter the bug.
A fix might ship only in mainline and stable, in which case the supported path for older releases is to upgrade to a supported release.

Fixes that require a database schema change aren't backported.
They ship in the next minor release.

## Release channels

Coder ships in four primary release channels:

- **Mainline**
- **Stable**
- **Security Support**
- **Extended Support Release**

Coder also publishes release candidates (RCs), which are builds for testing a release before it's published.
RCs are separate from the four primary channels.
For details, refer to [Release candidates](#release-candidates).

The Coder Team launches each new minor version as mainline at release time and promotes it to stable after one month.
The security support version receives patches only for security issues or Common Vulnerabilities and Exposures (CVEs).

### Mainline releases

The bleeding edge version of Coder.
This is also whichever version has the latest `.0` release.
Mainline releases:

- Are intended for customers with a staging environment.
- Gives earliest access to new features.
- Might include minor bugs.
- Will include all bug fixes and security patches.

### Stable releases

The minor version before the mainline version.
If the mainline version is `Y`, then the stable version is `Y - 1`.
Stable releases:

- Are the safest upgrade/installation path.
- Might not include the latest features.
- Will include all bug fixes and security patches.

### Security Support

The minor version before the stable version.
If the mainline version is `Y`, then the security support version is `Y - 2`.
Security releases:

- Might not include the latest features.
- Do not receive bug fixes except for in-product security vulnerabilities and CVEs.
- Are not recommended for new deployments.
- Will reach support end of life (EOL) after one month, unless it is an [Extended Support Release](#extended-support-release).

For more information on feature rollout, visit the [feature stages documentation](./feature-stages.md).

### Extended Support Release

Two releases each year are designated as Extended Support Releases (ESRs).
Each ESR is supported for 12&nbsp;months from the date of its `.0` release.
ESRs:

- Are designed for organizations that prioritize long-term stability.
- Receive only critical bug fixes and security patches.
- Are ideal for regulated environments or large deployments with strict upgrade cycles.

ESR versions will be updated with critical bug fixes and security patches that are available to paying customers.
This extended support model provides predictable, long-term maintenance for organizations that require enhanced stability.
Because ESR forgoes new features in favor of maintenance and stability, it is best suited for teams with strict upgrade constraints.
The latest ESR version is [Coder 2.40](https://github.com/coder/coder/releases/tag/v2.40.0).

For more information, visit the [Coder ESR announcement](https://coder.com/blog/esr) or the [2.34 to 2.40 ESR Upgrade Guide](../install/operate/upgrade/esr-2.34-2.40-upgrade.md).

### Release candidates

A release candidate (RC) is a build that the Coder Team publishes for testing before a release.
An RC of the release `vX.Y.Z` is named `vX.Y.Z-rc.N`.

A release can have more than one RC.
The names of the files on an RC's prerelease show how the release is built.

Some RCs have files that are named with the release version, such as `coder_X.Y.Z_linux_amd64.tar.gz` on `vX.Y.Z-rc.N`.
To publish the release, the Coder Team publishes the highest-numbered of these RCs again under the release version.
The release is the same build as that RC.
The first line of the `coder version` output is the same for that RC and for the release.
The line shows the release version and doesn't name the RC, as in this example:

```txt
Coder v2.41.0+4f1c2ab Tue Jan  5 17:02:11 UTC 2027
```

The characters after the `+` are the first seven characters of the commit that the build came from.
To find the RC that a build came from, look for that commit next to the RCs on the [coder/coder releases page](https://github.com/coder/coder/releases).
More than one RC can have the same commit.

Other RCs have files that are named with the RC version, such as `coder_X.Y.Z-rc.N_linux_amd64.tar.gz`.
The release that follows one of these RCs is a separate build.
The `coder version` output of the RC shows `vX.Y.Z-rc.N`.

RCs:

- Are not guaranteed to be stable or free of bugs.
- Are not intended for production use.

The Coder Team publishes each RC as a prerelease on the [coder/coder releases page](https://github.com/coder/coder/releases).
A release that has no RC on that page was published without one.

## Install stable

Download the latest stable or mainline release from the [Coder downloads page](https://coder.com/downloads).
To install a specific version, use the [coder/coder releases page on GitHub](https://github.com/coder/coder/releases).

You can also use the `install.sh` script with the `--stable` flag to install the latest stable release:

```sh
curl -fsSL https://coder.com/install.sh | sh -s -- --stable
```

You can find best practices for installing Coder in the [Install](../install/index.md) section.

## Install a release candidate

To install the RC `vX.Y.Z-rc.N`, use its version in place of a release version:

| Install method  | Use                               |
|-----------------|-----------------------------------|
| Install script  | `--version X.Y.Z-rc.N`            |
| Container image | `ghcr.io/coder/coder:vX.Y.Z-rc.N` |
| Helm chart      | `--version X.Y.Z-rc.N`            |

RCs aren't available from Homebrew or winget.

The following command installs an RC with the `install.sh` script:

```sh
curl -fsSL https://coder.com/install.sh | sh -s -- --version X.Y.Z-rc.N
```

The Helm charts of an RC are published to `https://helm.coder.com/v2` and to `oci://ghcr.io/coder/chart`.
To install an RC with Helm, use `--version X.Y.Z-rc.N` with the `helm install` or `helm upgrade` command from [Install Coder on Kubernetes](../install/server/kubernetes/index.md).

The files on an RC's prerelease are named with the release version, such as `coder_X.Y.Z_linux_amd64.tar.gz` on `vX.Y.Z-rc.N`, or with the RC version, such as `coder_X.Y.Z-rc.N_linux_amd64.tar.gz`.
The `install.sh` script works with both names.
To verify an RC before you install it, refer to [Verify Coder releases](../admin/security/verify-releases.md).

## Release schedule
<!-- Autogenerated release calendar from scripts/update-release-calendar.sh -->
<!-- RELEASE_CALENDAR_START -->
| Release name                                                                                    | Release Date       | Status                   | Latest Release                                                   |
|-------------------------------------------------------------------------------------------------|--------------------|--------------------------|------------------------------------------------------------------|
| [2.29](https://coder.com/changelog/coder-2-29)                                                  | December 02, 2025  | Not Supported            | [v2.29.29](https://github.com/coder/coder/releases/tag/v2.29.29) |
| [2.34](https://coder.com/changelog/coder-2-34)                                                  | June 02, 2026      | Extended Support Release | [v2.34.21](https://github.com/coder/coder/releases/tag/v2.34.21) |
| [2.36](https://coder.com/changelog/coder-2-36)                                                  | August 04, 2026    | Not Supported            | [v2.36.12](https://github.com/coder/coder/releases/tag/v2.36.12) |
| [2.37](https://coder.com/changelog/coder-2-37)                                                  | September 01, 2026 | Not Supported            | [v2.37.14](https://github.com/coder/coder/releases/tag/v2.37.14) |
| [2.38](https://coder.com/changelog/broader-model-access-and-tighter-governance-controls-in-238) | October 06, 2026   | Security Support         | [v2.38.10](https://github.com/coder/coder/releases/tag/v2.38.10) |
| [2.39](https://coder.com/changelog/project-level-memory-for-coder-agents-in-239)                | November 03, 2026  | Stable                   | [v2.39.4](https://github.com/coder/coder/releases/tag/v2.39.4)   |
| [2.40](https://coder.com/changelog/coder-2-40)                                                  | December 01, 2026  | Mainline (ESR)           | [v2.40.0](https://github.com/coder/coder/releases/tag/v2.40.0)   |
| 2.41                                                                                            |                    | Not Released             | N/A                                                              |
<!-- RELEASE_CALENDAR_END -->

> [!TIP]
> We publish a [`preview`](https://github.com/coder/coder/pkgs/container/coder-preview) image `ghcr.io/coder/coder-preview` on each commit to the `main` branch.
> You can use this to test under-development features and bug fixes that have not yet been released to [`mainline`](#mainline-releases) or [`stable`](#stable-releases).
>
> The `preview` image is not intended for production use.
