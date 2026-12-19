---
review-personas: [accuracy, coverage, audience, structure]
---

# Coder docs content guidelines

> [!NOTE]
> This is the **canonical** guidance for what belongs in the Coder documentation under `docs/` (published to [coder.com/docs](https://coder.com/docs)) and what doesn't.
> It applies to both human contributors and any large language model (LLM)-assisted workflow that touches the docs.
> When this file conflicts with another style or contributing document in the repository, this file governs.

## How to use this guide

When you have a candidate change for the docs, apply these rules in order:

1. Walk the [quick decision checklist](#quick-decision-checklist) to triage the content.
2. If the checklist routes the content away from the docs, find the correct home in the [routing table](#routing-table).
3. If the content does belong in the docs, follow the [guiding principles](#guiding-principles), the [what belongs](#what-belongs-in-the-docs) catalog, and the [structural rules](#structural-rules).
4. If you're still unsure, file a question in the DOCS project in Linear or tag `@vigilante` on a draft PR.

   Do not guess.

## Quick decision checklist

Triage a piece of content fast.
If any answer routes you away from the docs, refer to the [routing table](#routing-table) for the correct destination.

1. Does it describe how the product works or how to use it, from the end user's perspective?
   **Likely docs.**
2. Is it announcing, celebrating, or explaining the motivation behind a feature?
   **Blog**, not docs.
3. Is it a record of what changed in a release (including performance improvements and bug fixes)?
   **Changelog**, not docs.
4. Is it a detailed guide to what to do when the product fails or misbehaves?
   **Support KB (Pylon)**, not docs.

   Common problems and their solutions can stay on the page for the task, and so can troubleshooting topics already in the docs.
5. Is it about contributing to the Coder codebase or writing style?
   **GitHub** (or public Notion), not docs.
6. Is it already documented by a third-party vendor (Terraform, AWS, Azure, GCP, and so on)?
   **Link to their docs**, do not duplicate.
7. Is it relevant only to a past or hypothetical future version?
   **Doesn't belong**.
   Keep docs scoped to the version they describe.

## Guiding principles

### Organize the docs by task

Organize the docs around what the reader is trying to do, the way Stripe's documentation does.
Each page helps the reader accomplish a specific goal.
A how-to guide or a tutorial has an action-phrase title, such as "Configure single sign-on with Okta" rather than "Single sign-on."
Reference and explanation pages, and the [hub pages](./style-guide/audience-and-scope.md#hub-pages-and-category-landing-pages) that route readers to them, can keep noun titles, and generated reference pages keep the names their generators give them.

For how a page's H1 and its sidebar title relate, refer to [Page title and sidebar title](./style-guide/accessibility-and-inclusion.md#page-title-and-sidebar-title).

*Why:* Readers arrive with a goal.
A task title tells them at a glance whether the page helps them reach it.

### Follow the Diátaxis framework

The docs follow the [Diátaxis framework](https://diataxis.fr/).
Every page must be identifiable as one of the following:

- A tutorial.
- A how-to guide.
- A reference document.
- An explanation.

Use Diátaxis to decide a page's purpose, and do not mix those modes within a single page.
A README is the exception.

Diátaxis decides what one page is for.
Do not apply it rigidly to the information architecture: do not restructure a section to fit the framework without first consulting the docs team, as [How to use this guide](#how-to-use-this-guide) describes.

*Why:* Diátaxis gives both writers and readers a predictable structure, and gives the team a vocabulary for detecting when a page has drifted out of its lane.

### Describe the current version, for the end user

Every page must be accurate for the specific product version it applies to, and oriented around what the user sees, types, and gets back.

*Why:* Most users care about direct inputs and outputs ("if I enable setting X, I see Y"), not how Coder is implemented internally.
Version-scoped content is also what makes drift detectable and testable.

### Programmatic content is a testable CI surface

Tutorials and how-to guides that include CLI commands (or chained commands) must state the expected output, so correctness can be verified automatically.

*Why:* If we can run it, we can detect drift.
Untestable claims rot silently.

The same holds for claims about product behavior, such as a default, a limit, a file format, or an ordering.
When no test pins the behavior a page describes, add one in the product, so the build fails before the page becomes false.

### Verify against the code and document exact values

Check docs claims against the actual implementation, not approximations:

- Exact role-based access control (RBAC) action names.
  Example: `template:view_insights`, not "view insights".
- Real thresholds and defaults.
  Example: `green < 150ms, yellow 150-300ms, red ≥300ms`, not "around 150&nbsp;ms".
- Full API paths.
  Example: `/api/v2/insights/templates`, not `/insights/templates`.

*Why:* Precise values are what make accuracy checkable.
"roughly 5&nbsp;minutes" can't drift-fail, but `300s default` can.
Whether an exact value belongs on the page at all is a separate question.
Refer to [Evidence justifies a claim and does not belong in the claim](#evidence-justifies-a-claim-and-does-not-belong-in-the-claim).

### Evidence justifies a claim and does not belong in the claim

Verifying a behavior against the code does not mean publishing the code's vocabulary.
For each identifier, ask: **within the task this page documents, does the reader type it or receive it?**
Then pick the first rung that applies, testing in order:

1. **Typed or received in this page's task:** document the exact value, per [Verify against the code and document exact values](#verify-against-the-code-and-document-exact-values).

   This is the normal case for reference, API, CLI, and configuration content.
2. **Shown in the product, on a surface this page's task involves:** use the words the product shows there, such as a visible status text, form field label, or button name.

   What the screen shows is what the reader can verify against it.
   Confirm the words are rendered as visible text on that surface, not only as accessibility labels.
3. **Neither:** describe the behavior in plain terms of the reader's task, following the [voice and tone rules](./style-guide/voice-and-tone.md).

When a page presents several identifiers as one set, resolve the set at the lowest rung any member reaches, so the page describes them as one set.

Worked example: the chat status enum.
API consumers receive the values, so the API reference lists them exactly (rung 1).
An admin page about auto-archiving describes chat status as the reader sees it in the sidebar, where each status renders as an icon and its text is an accessibility label rather than visible text, so that surface gives rung 2 nothing to quote and the set falls to rung 3: the page says chats that are still working, stopping, or waiting on the user are never archived automatically.
A surface that renders a status as visible text takes rung 2 for that status.

Keep identifiers that fail the test out of the page, and name what you stripped, with its file and symbol, in the PR discussion so the reviewer can check the paraphrase against the source.
Treat that pointer as best-effort, not a durable record: `coder/coder` squash-merges, so a branch commit message does not survive the merge and a review comment does not live in the repository.
A later re-verifier re-derives the source from the code, the same way the author did.

Related rules that draw the same boundary: [Describe the current version, for the end user](#describe-the-current-version-for-the-end-user) for implementation history, [Keep internal-only references out of published docs](./style-guide/word-choice.md#keep-internal-only-references-out-of-published-docs) for internal links and ticket IDs, and the [routing table](#routing-table), which routes whole code-internal topics to engineering docs while this rule covers single identifiers inside an otherwise user-facing claim.

*Why:* Any prose can drift, including a paraphrase.
The ladder minimizes unverifiable drift: an exact value is checkable where the reader receives it, visible product wording is checkable against the screen, and a paraphrase is the fallback, not the default.

### Back recommendations with data

Support a recommendation with data whenever you can.
Measure before you recommend a value.
For example, measure peak memory under realistic load before you set a minimum memory recommendation above it.

For how to word a recommendation, refer to [Write recommendations without "we"](./style-guide/voice-and-tone.md#write-recommendations-without-we).

*Why:* Readers treat a recommendation as a requirement.
A recommendation that rests on a measurement can be measured again when the product changes, and one that rests on a guess can't.

### Documentation lands with the change

A PR that introduces or changes a user-facing feature includes the documentation for it whenever possible, in the same PR, or lands at the same time.
When the feature isn't ready to be documented, the docs can ship after the feature ships.

A feature is **user-facing** once it's visible by default: it appears in `--help` output for a CLI command, in the UI under a section, in a public API listing, or in a public configuration surface.
A backend or API change that's technically possible but not exposed to users by default, including anything guarded by an unsafe experiment flag, doesn't qualify until it's visible.
Refer to [Experiments versus feature stages](#experiments-versus-feature-stages) below for the experiment-vs-stage distinction.

*Why:* Docs written at PR time are written while the behavior is freshest and are verifiable against the diff.
Tying the docs bar to default visibility keeps backend-only plumbing PRs out of the docs queue.

Three corollaries:

1. **Features that introduce or change behavior get documented in the PR that introduces or changes them.**
   Do not merge a behavior change without the matching doc update.

   The exception is a feature that isn't ready to be documented yet.
2. **Features that are not yet confirmed to exist do not get documented.**
   No speculative docs for unmerged or uncommitted work.
3. **Multi-PR launch exception.**

   For a body of work that spans several PRs and is spec'd to launch together by a particular date, you can write docs ahead of those merges, in the present tense, describing the feature as it will exist at launch.
   They must never read as a promise of what's coming.
   No "will support", "in a future release", "coming soon", or roadmap framing.

### Experiments versus feature stages

Coder has two related but distinct concepts.
Do not conflate them:

- **Experiments** are the feature flagging system: the `--experiments` flag on `coder server` and the `CODER_EXPERIMENTS` environment variable.
  An experiment is either *safe* (ready for users to try) or *unsafe* (active development, not designed for users at all).
- **Feature stages** describe how production-ready a feature is: Early Access, Beta, or General Availability.
  Refer to [Feature stages](../reference/feature-stages.md).

Practical impact for docs:

- **Unsafe experiments** don't need docs.
  The feature is in active development, hidden behind a flag the user wouldn't enable on a real deployment, and might be reverted at any time.
- **Safe experiments** get docs only when a maintainer asks for them.
  Then they need at least a single docs page covering how to enable the feature, what it does, and known limitations.
- **Early Access features** need at least a single docs page covering how to enable the feature, what it does, and known limitations.
- **Experiment flags** never appear as a full list.
  Do not write a page or a section that lists every experiment.
- **Beta features** get full docs (how to use, configure, and operate), with the `Beta` label.
- **General availability (GA) features** get full docs across reference, tutorials, and guides as appropriate.

*Why:* Holding unsafe-experiment PRs to the docs bar is noise.
Holding Early Access or Beta PRs to a lower bar is drift.

## What belongs in the docs

Use this catalog with the [quick decision checklist](#quick-decision-checklist) above.
Each entry includes the reason it belongs in the docs.

- **Tutorials that touch programmatic aspects of the product.**
  "If I run this group of CLI commands, what's supposed to happen?" and "How do I do X in the product?", each written so it can become a testable, verifiable continuous integration (CI) surface.

  *Why:* A true tutorial serves the user's study and informs action.
  It teaches the right way to use a command in an approachable, no-risk way that a bare reference page can't.

- **Explanations of features with a direct, noticeable impact on how users interact with the product.**

  *Why:* If a feature changes what the user sees or does, the docs must explain how it's supposed to work.

  *Exception:* Performance improvements belong in the changelog or blog, because they don't change how the user interacts with the product.

- **Coder limitations that block a documented task.**
  The docs focus on what Coder can do.
  Document a Coder limitation when it blocks a task the docs describe, or when enough users run into it.
  The starting threshold is 15 reports, and it drops over time as the docs team's capacity allows.
  State the limitation neutrally, and do not explain why it exists unless a reviewer asks.
  Explain a limitation of an external tool in terms the reader understands.
  Track each Coder limitation in Linear.

  *Why:* A reader who can't finish a documented task needs to know what stops them.
  A neutral statement tells them what to plan around without turning the page into a list of deficiencies.

- **Supported integrations, providers, and APIs.**
  Examples: the Slack integration, GitHub Actions, Bedrock vs. Claude as model providers.

  *Why:* Users need an authoritative answer to "does Coder work with X?", and this is a high-drift area worth actively monitoring.

- **New features that add genuine net-new value.**
  New UI sections, and new CLI commands or flags (for example, key expiration policy for Coder secrets), including expected command flags and output.

  *Why:* Net-new surface area is undocumented by definition.
  Documenting expected flags and output also feeds the testable-CI-surface goal.

- **Configuration surfaces.**
  New environment variables, server flags, and settings must be documented when they ship.

  *Why:* Configuration is product surface area just like the UI and CLI.
  If a setting changes behavior, users need an authoritative description of it.

- **In prose, the options with immediate value.**
  A prose page documents only the configuration options and flags that give the reader immediate value for its task.
  The generated reference lists every option, so a prose page doesn't document every permutation or output format.
  Explain a subcommand that several commands share, such as `list`, once, and link to that explanation.
  When the output of an example feeds `jq` or an agent, prefer JSON output in the example.

  *Why:* A prose page that lists every flag buries the few that the reader needs.

- **Coder's own API endpoints.**
  New or changed endpoints must be documented with full, correct paths.
  Example: `/api/v2/insights/templates`, never `/insights/templates`.

  *Why:* The API is a first-class user surface, and imprecise paths are a drift vector.
  This is distinct from the third-party integrations rule above, which is about compatibility with external services.

- **Breaking changes and migration steps.**
  When a change breaks existing behavior, the docs must cover the migration path for the current version's upgrade.

  *Why:* Migration steps for getting onto the current version are current-version content.
  They describe what a user on this version must do, so they don't violate the version-scoping principle.
  Once a migration path is no longer relevant to the supported upgrade path, it ages out like any other stale content.

- **Tutorials and guides that go beyond an API reference.**
  Tutorials using the CLI (or chained commands) with expected outputs.

  *Why:* Reference docs tell users what exists.
  Guides teach them how to accomplish something with it.

- **Minimal teaching examples of Terraform, with ample links to HashiCorp's docs.**

  *Why:* This is a deliberate exception to the "don't duplicate third-party docs" rule.
  Solutions-team experience shows many customers don't know how to write the Terraform needed to build workspaces that satisfy their business requirements.
  A light sprinkling of Terraform unblocks them.
  The links keep HashiCorp's docs as the source of truth.

- **Screenshots, used wisely, never reflexively.**
  Include a screenshot only when the topic would be confusing without the visual aid.
  The policy is not "no screenshots."
  It is "use screenshots wisely."
  Every screenshot must follow all of these rules:

  1. No protected health information (PHI) or personally identifiable information (PII).
  2. No internal secrets leaked without properly obfuscating the text.
  3. Capture the minimally necessary surface area.
     The more area a screenshot includes, the more likely it becomes out of date.
  4. Alt text is always required, and must properly explain the purpose of the screenshot for accessibility.

  *Why:* Screenshots must be kept up to date and risk going stale if not actively monitored, and users who rely on screen readers or other assistive technology cannot get the same value from screenshots that sighted users can.
  Each screenshot must earn its place, stay small, and carry alt text that conveys its purpose.

  *Note:* This policy supersedes the older "image-driven documentation" guidance (structuring sections around screenshots, inserting placeholders for missing screenshots).
  It might be loosened if automated screenshot generation becomes real (refer to [Open items](#open-items)).

## Structural rules

These govern *how* content enters the docs, for both humans and the doc-check agent.

- **Every new page must be added to the `sidebar.yml` in its folder.**
  Pages not in the sidebar don't appear in navigation and effectively don't exist on [coder.com/docs](https://coder.com/docs).
  Run `make gen/docs-manifest` to rebuild `docs/manifest.json` from the sources.
  Do not edit the JSON directly.
- **Never hand-edit auto-generated content.**
  Files under `docs/reference/cli/` are generated from Go code.
  Changes go in the CLI definitions (typically under `cli/`), then regenerate.
  Generated sections are marked with `<!-- Code generated ... DO NOT EDIT -->`.
- **Feature states are marked in navigation metadata.**
  A page carries the feature's state in its front matter, such as `state: [premium]` or `state: [beta]`, and the manifest build copies it to the page's route.
  Mark Premium, early access, beta, experimental, and deprecated status this way, not in ad hoc prose such as a "(Beta)" label in a sentence or a list item.
  A state on a route applies to the route and all of its descendants, so put it on the page that is highest in the sidebar tree that it applies to.
  Add a state to a descendant only when it differs from what the descendant inherits, such as an early access subfeature inside a Premium feature.
  Do not repeat an ancestor's state on a descendant.
  `make lint/docs-manifest` fails when a route repeats a state an ancestor already sets.
  The sidebar shows the state pill on the ancestor and on descendants whose state differs.
  Every page shows its full state, including inherited states, as a pill under the title.
  Inherited pills render only on a docs site built with the docs-engine change that adds state inheritance.
  For a worked example, refer to [Feature states](https://github.com/coder/coder/blob/main/contributing/documentation.md#feature-states) in the contributor guide.
  Do not add a feature-state suffix to the page title or H1.
- **Deprecated features carry a state and a callout.**
  Add `deprecated` to the `state` front matter of the feature's page, which shows a Deprecated pill.
  Add a callout at the beginning of the page that names the alternative when one exists, as information rather than an instruction:

  ```md
  > [!IMPORTANT]
  > Example feature is deprecated and will be removed in a future release of Coder.
  > [Replacement feature](../admin/example.md) replaces it.
  ```

  This callout is the one place where the docs refer to a future release.
  It states a decision that already exists, not a prediction, so it doesn't break the rule against roadmap framing in [Documentation lands with the change](#documentation-lands-with-the-change).
- **Removed features keep their page in the version that removed them.**
  When a feature is removed, its page stays in the docs version where the removal happened, and that versioned page is the canonical link for the feature.
  Later versions have no page for it.
  The redirect rule for moved pages applies to the removed route: point its redirect at the versioned page.
- **Moving or renaming a page requires link updates and a redirect.**
  If a page changes its position in the directory structure:
  1. Update every link that relies on its existing location.

     Internal links never point to a redirect.
     A link that resolves through a redirect is a link to update.
  2. Add a rule to `docs/redirects.json` in the same PR that moves the page.

     Each rule has a `source` and a `destination`, both routes relative to the docs root with no leading slash, and an optional `permanent` flag that defaults to `true`.
     Write the route as the URL path below `/docs`, without a version and without `.md`.
     A `destination` of `/` is the docs root, and a `destination` can also be an `https` URL that starts with `https://github.com/coder/` or `https://coder.com/`.
     An exact route destination can end in one `#fragment`, such as `workspaces/workspace-access#other-web-ides`.
     A `source` is an exact route or a route ending in `/*`, which matches the route and everything beneath it.
     A `destination` ending in `/*` carries the matched part over from the source.
     For example: `{"source": "about/architecture", "destination": "/"}`.
  3. Keep `make lint/docs-redirects` passing.

     It fails when a route that worked on the base branch neither exists nor redirects.
     The failure prints a rule you can paste into the file.
  4. Keep the redirects to as few rules as possible.

     Never chain redirects.
     When a page that already has redirects moves again, point every rule that targets its old route straight at the new route, and add a rule for the old route itself.
     A rule from `a` to `b` plus a rule from `b` to `c` becomes a rule from `a` to `c` and a rule from `b` to `c`.
     `make lint/docs-redirects` fails on a chain.

     Merge rules that share a destination.
     When a whole section leaves the docs for one page, and no page will live under its prefix again, write one `/*` rule for the prefix instead of a rule for each route.
     Don't fold existing exact rules into a `/*` rule.
     The redirect check remembers only the prefix of a `/*` rule, so a later change that removes or narrows it can break the old routes without a failure.
     When you remove or narrow a `/*` rule, add an exact rule for each route it covered.
     A `source` is one route or one prefix, so rules that share a destination but no prefix stay separate.
     One rule for several sources is an [open item](#open-items).

  The redirect serves readers who arrive from outside the docs, such as a bookmark or a search result, because a redirect beats a 404.

  The website reads `docs/redirects.json` at build time, and a change to the file starts a website rebuild.
  The redirect is therefore live in the build that the merge triggers.
  Each release branch has its own copy of the file, and the unversioned docs are served from the mainline release branch.
  Backport the move and its redirect together so the old URL keeps working there.
  Redirects that predate this file stay where they are and keep working.

  Do not create a `docs/_redirects` file.
  That format isn't processed by [coder.com](https://coder.com).
- **No emdash, endash, or ` -- ` as punctuation.**
  This applies in docs prose, code blocks, comments, and string literals.
  Use commas, parentheses, or periods, or restructure the sentence.
  For numeric ranges in code and tables, a plain hyphen is fine (`0-100`).
  In prose, spell out the joiner (`0 to 100`), as [Numeric ranges](./style-guide/capitalization-and-punctuation.md#numeric-ranges) describes.
  The rule is enforced by `make lint/emdash`.
- **Terminology changes update the glossary.**
  When a change introduces, renames, or deprecates a Coder product or feature name, update the [glossary](../reference/glossary.md) in the same change, the way a user-facing feature lands with its docs:
  1. New name: add an entry with a short definition and a link to the page that covers the term.
  2. Rename: update the entry and record the former name (for example, "previously named ...").

     A reader who searches the old term then still lands in the right place.
  3. Deprecation: mark the term deprecated and name its replacement.

  A term earns an entry when it is a Coder-specific product or feature proper noun, or a word that collides with another Coder meaning (for example, the several senses of "agent").
  Generic lowercase concepts and internal-only identifiers with no user-facing surface do not.
  This is what keeps the glossary from drifting as the product's vocabulary changes.
- **Pages show no dates or authors.**
  Do not add a publication date, an updated date, or an author name or byline to a page.
  A page describes the current version, so a date gives the reader nothing to act on, and both a date and an author go stale with the next edit.
  Git history already records who changed a page and when.
  A date that is part of the content, such as a release date or a deprecation deadline, is still allowed.

## What does not belong in the docs

Use this catalog alongside the [routing table](#routing-table).
Each entry includes the destination and the reason.

- **Contributing guides.**
  Route to GitHub directly, or possibly a public Notion site.

  *Why:* The number of people contributing to the Coder codebase is a small fraction of the number of people using the product.
  This content isn't relevant to end users.

- **Style guides (including the docs style guide).**
  Route to GitHub, alongside the code.

  *Why:* Style rules share the same logic and audience as contribution guidelines, and keeping docs style with the product reduces friction for the CI workflows that will eventually enforce it.

- **Detailed troubleshooting guides.**
  Route to the support knowledge base (Pylon).
  Troubleshooting documentation is primarily owned by Support, with Docs as secondary owner where needed.

  The docs can still cover common problems and their solutions on the page for the task, and troubleshooting topics already in the docs can stay.
  Copy every troubleshooting topic in the docs to the KB as well, as a draft for Support, which decides what the KB publishes.
  A new detailed guide organized by symptom, cause, action, and workaround starts in the KB.
  The troubleshooting section of [Get started](../get-started/index.md) is a one-time exception and stays in the docs.

  *Why:* The docs explain how the product works and how to use it.
  The KB covers what to do when things go wrong.
  Support owns the content they produce.

  *Connection point:* Docs pages should surface relevant Pylon KB articles via an embedded widget, scoped to the section or page.
  This keeps docs and support content separate while still giving users quick answers to troubleshooting questions in context.
  (Implementation under investigation.)

- **Bugs where the desired behavior isn't already documented.**
  Route to changelog.

  *Why:* The docs shouldn't highlight product deficiencies.

  *Exception:* When the behavior is bad, Coder itself agrees it's bad, and the docs don't yet cover what's *supposed* to happen, document the expected behavior and/or best practices for configuring around the problem.

- **Timeless, predictive, or stale content.**
  Only content relevant to the specific version a doc applies to belongs in that doc.

  *Why:* Do not predict the future.
  Do not carry forward material that no longer applies.
  Version-scoped content is what keeps the docs trustworthy and drift-detectable.
  Refer to the multi-PR launch exception in [Documentation lands with the change](#documentation-lands-with-the-change).

- **Feature announcements and launch rationale.**
  Route to blog.

  *Why:* Announcing a feature, or explaining in a casual voice *why* it was launched, is marketing and storytelling.
  Explaining how the feature is *supposed to work* is docs.

- **Deep internals of how the code works.**
  Focus on how the product changes for the end user instead.

  *Why:* Most users don't care how Coder's code is written.
  They care about inputs and outputs.

- **Duplicated third-party documentation** (Terraform, Amazon, Microsoft, Google, other vendors).
  Link to their docs instead.

  *Why:* Vendor docs are the source of truth.
  Ours would immediately start drifting from them.

  *Exception:* Minimal Terraform teaching examples, as described in [What belongs in the docs](#what-belongs-in-the-docs).

## Routing table

When content doesn't belong in the docs, here's where it goes.

| Content type                            | Destination                            | Why                                                                                                                                                  |
|-----------------------------------------|----------------------------------------|------------------------------------------------------------------------------------------------------------------------------------------------------|
| Feature announcements                   | Blog                                   | Docs are version-scoped and factual; announcements are storytelling                                                                                  |
| Launch rationale ("why we built this")  | Blog                                   | Casual, narrative voice belongs on the blog                                                                                                          |
| Performance improvements                | Changelog or blog                      | No change to how the user interacts with the product                                                                                                 |
| Release-by-release changes              | Changelog                              | The changelog is the record of what changed and when                                                                                                 |
| Known bugs or undesired behavior        | Changelog                              | Docs shouldn't highlight deficiencies (refer to the exception in the previous section)                                                               |
| Detailed troubleshooting guides         | Support KB (Pylon)                     | Support is primary owner of failure-mode content (Docs secondary where needed); docs own intended behavior and link to the KB via an embedded widget |
| Contributing guides                     | GitHub (or public Notion)              | Audience is contributors, not end users                                                                                                              |
| Style guides (code and docs)            | GitHub, with the codebase              | Same audience as contributing guides; enables CI enforcement                                                                                         |
| Third-party tool or cloud instructions  | Vendor docs (linked)                   | Vendor docs are the source of truth; ours would drift                                                                                                |
| Code internals or implementation detail | Engineering docs (GitHub), if anywhere | End users care about inputs and outputs, not implementation                                                                                          |

## Open items

These items have been agreed in principle but the mechanics are still under investigation.
Update this section as they land.

- **In-docs troubleshooting copy to the KB.**
  Copies the existing `## Troubleshooting` sections and dedicated troubleshooting pages under `docs/` to the KB through the Pylon API, rewritten for KB voice, as drafts for Support.
  The topics stay in the docs.
  Where a Pylon article exists, link to it from the page body.
  Common problems and their solutions stay on the page for the task, as [What does not belong in the docs](#what-does-not-belong-in-the-docs) describes.
- **Pylon KB widget implementation.**
  The direction is decided (embedded widget surfacing relevant KB articles per page or section).
  The mechanics are still under investigation.
- **Automated screenshot generation.**
  Today, doc-check only analyzes and comments.
  It creates nothing.
  The repo has Playwright e2e infrastructure under `site/e2e/`, so an agent workspace generating screenshots is plausible but unproven.
  If it becomes real, revisit loosening the screenshots policy.
  Until then, the screenshot rules in [What belongs in the docs](#what-belongs-in-the-docs) govern.
- **One redirect rule for several sources.**
  A rule from `a` to `c` plus a rule from `b` to `c` should become one rule with both sources.
  Today a `source` is one route or one prefix.
  The redirect check and the website build that reads `docs/redirects.json` both need to accept several sources first, and then the redirect rule in [Structural rules](#structural-rules) changes to match.
  Until then, follow that rule as written.
- **doc-check redirect suggestions.**
  When doc-check detects a moved or renamed page, it should suggest the exact `docs/redirects.json` entry in a code block, so applying it is at most a copy-paste job.
