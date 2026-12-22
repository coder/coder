---
review-personas: [language, structure, audience]
---

# Accessibility and inclusion

The Coder documentation aims for [WCAG 2.1](https://www.w3.org/TR/WCAG21/) Level AA conformance as a minimum, with Level AAA conformance wherever it doesn't sacrifice clarity.
The rules on this page support that target.
They cover heading structure, inclusive language, link text, and images.
They also cover plain English for international readers, page descriptions, and reading level.

> [!NOTE]
> Color contrast and other rendered-output accessibility concerns belong to the docs site theme, not to prose conventions.
> The Coder docs team tracks color-contrast conformance separately.

## Do not assume the reader's abilities

Never assume what the reader can do: their sight, their mobility, how comfortable they are with a technology, or how hard a procedure is for them.
The rules on this page and the following rules apply the principle to specific cases:

- [Directional language](#directional-language), for readers who don't see the page layout.
- [Input-device-agnostic language](#input-device-agnostic-language), for readers who don't use a mouse.
- [Alt text for images](#alt-text-for-images), for readers who don't see images.
- [Don't assume simplicity or difficulty](./word-choice.md#dont-assume-simplicity-or-difficulty), for comfort and difficulty.

When no specific rule covers a case, apply the principle directly.

*Documentation-only.
No Vale rule.*

## Heading structure and placement

Each page has exactly one H1.
The H1 is the page title and appears once at the beginning of the page.
Subsequent headings descend by one level at a time.
A page goes H1, then H2, then H3.
A page doesn't jump from H2 to H4.
Raw HTML headings, such as the `<h3>` headings in the generated API reference, sit in the same outline and follow the same rule.
Every heading has text.
An empty heading still appears in the outline a screen reader offers, as an entry with no name.

Each heading is followed by at least one paragraph (or other content block) before the next heading.
A bare H2 followed immediately by an H3 with no prose in between reads as a broken document outline, and SEO crawlers flag the pattern as a potential site error.
If a parent heading doesn't yet have introductory content, write a short paragraph that frames what the section covers before the subheadings.

The rule is a [WCAG 2.1 Level A](https://www.w3.org/TR/WCAG21/#info-and-relationships) requirement: assistive technology relies on heading levels to convey document structure.
Skipping a level breaks the outline.

**Do**:

```md
# Configure your workspace

This page describes the configuration options exposed on a Coder workspace.
The following sections cover SSH access and environment variables.

## Set up SSH access

SSH access uses the agent that runs inside your workspace.
The following sections cover 2 client setups.

### Connect through JetBrains Toolbox

Install the Coder plugin in JetBrains Toolbox, then connect to your workspace by name.

### Connect through VS Code Remote SSH

The Coder VS Code extension wraps the standard Remote SSH client and configures it automatically.

## Configure environment variables

Environment variables persist across workspace restarts.
Define them in the template or in the workspace's parameters.
```

**Don't**:

```md
# Configure your workspace

# Configure your environment

#### Connect through JetBrains Toolbox

Install the Coder plugin in JetBrains Toolbox, then connect to your workspace by name.
```

The second H1 creates two competing page titles.
The H1 to H4 jump skips H2 and H3.
Even if the levels were correct, the first H1 has no paragraph before the next heading, which also fails the rule.

*Enforced by `markdownlint` rules `MD001` (heading-increment) and `MD025` (single-h1), and by `Coder.HeadingOrder` and `Coder.EmptyHeading`.
The "content between headings" rule is documentation-only.*

## Descriptive headings

An H2 or H3 names the topic of its section.
The "On this page" list and a screen reader's heading navigation present each heading out of context, so a heading such as `Overview` or `General` gives the reader nothing to choose by.
Name the topic instead: `How STUN works in Coder`, not `Overview`.

Avoid an H2 or H3 whose whole text is `Overview`, `Details`, `Introduction`, `More`, `Notes`, `Miscellaneous`, `Other`, `General`, `Info`, `Information`, `Summary`, or `Background`.
A heading that adds a noun passes, such as `Other clouds`.

The rule is a [WCAG 2.2 Level AA](https://www.w3.org/TR/WCAG22/#headings-and-labels) requirement: headings and labels describe topic or purpose.
When you rename a heading that other pages link to, keep the old anchor with an explicit ID such as `{#overview}`.

**Do**:

```md
## How STUN works in Coder
```

**Don't**:

```md
## Overview
```

*Enforced by `Coder.VagueHeading` (`warning`).
The check covers H2 and H3 headings that match the list, not whether a longer heading is descriptive.*

## Inclusive pronouns

Use the singular `they` when the subject's gender is unknown or irrelevant.
Avoid `he or she`, `(s)he`, and similar constructions.

**Do**:

> When a user opens a workspace, they connect to the agent over a Tailscale tunnel.

**Don't**:

> When a user opens a workspace, he or she connects to the agent over a Tailscale tunnel.

*Enforced by `Google.Gender` (planned) and `Google.GenderBias` (planned); third-party rules aren't loaded by default.*

## Inclusive-language substitutions

Use the industry-standard inclusive substitutions for terms that have transitioned across the broader developer-tooling ecosystem.

| Do                                                    | Don't                                         |
|-------------------------------------------------------|-----------------------------------------------|
| allowlist                                             | whitelist                                     |
| blocklist, denylist                                   | blacklist                                     |
| primary, main                                         | master (for the primary branch or controller) |
| primary, hub, reference                               | master (general usage)                        |
| replica, secondary                                    | slave                                         |
| placeholder, sample, mock                             | dummy                                         |
| smoke testing, confidence testing, acceptance testing | sanity check, sanity test                     |
| legacy, pre-existing, exempt                          | grandfathered, grandfather clause             |
| on-path attacker, machine-in-the-middle (MITM)        | man-in-the-middle                             |

Use "on-path attacker" for the attack.
When a feature intercepts traffic on purpose, such as the AI Gateway Proxy's MITM mode, expand MITM as "machine-in-the-middle."

For information on why "grandfathered" is on the list, visit [the Wikipedia page on the history of the grandfather clause](https://en.wikipedia.org/wiki/Grandfather_clause).

*Enforced by `Coder.InclusiveLanguage` (`warning`), with additional coverage from the curated `alex.*` lexicon (planned; `.vale.ini` loads no third-party style).
The rule leaves bare `master` to reviewers, because the word has many legitimate technical uses, such as `master key` and Git branch names.
It flags `master branch` and `master controller` only, and it skips the Agent Firewall CLI reference, whose flag text comes from an upstream dependency.*

## Inclusive LGBTQ terms

When the prose needs to describe sex, gender, or sexual orientation, use current terms.
Outdated terms are inaccurate, and some are slurs.
The Coder docs rarely need these terms, but sample data, persona examples, and form-field descriptions sometimes do.

| Do                                               | Don't                                             |
|--------------------------------------------------|---------------------------------------------------|
| assigned female at birth, assigned male at birth | biologically female, born a man, genetically male |
| intersex, intersex person                        | hermaphrodite                                     |
| gay, lesbian, gay person                         | homosexual (as a noun)                            |
| pronouns                                         | gender pronouns, preferred pronouns               |
| transgender person                               | transgendered, a transgender                      |

**Do**:

> The form has an optional field for the user's pronouns.

**Don't**:

> The form has an optional field for the user's preferred gender pronouns.

*Enforced by `Coder.LGBTQ` (`warning`), adapted from the curated alex lexicon.
The rule flags `a transgender` only when a verb or conjunction follows it, so `a transgender person` stays clean.*

## Descriptive link text

Link text describes what the reader gets at the destination.
Generic phrases like "click here" and "this link" tell the reader nothing if they scan the link out of context.
Screen readers announce link text out of context too, which is the [WCAG 2.1 Level A](https://www.w3.org/TR/WCAG21/#link-purpose-in-context) requirement the rule supports.

Every link has text.
A link with none, such as `[](url)`, an empty `<a href>`, or a link whose only content is an image with empty alt text, is announced as its URL or not at all.

**Do**:

> Refer to the [Coder CLI reference](../../reference/cli/index.md) for the full command list.

**Don't**:

> Refer to the Coder CLI reference [here](../../reference/cli/index.md).
>
> [Click here](../../reference/cli/index.md) for the full command list.

*Enforced by `Coder.LinkName` for links with no text, and by `Coder.LinkText` (planned) for generic phrases.*

## Alt text for images

Every image declares descriptive alt text.
The alt text describes what the image shows or what purpose it serves.
It isn't a caption.
Captions follow the image in a `<small>` tag.

Aim for 1 or 2 sentences that convey the same information a sighted reader would extract from the image.
Lead with the subject, not "An image of" or "A screenshot showing."

```md
![Template Insights dashboard with weekly active users and connection latency charts](../../images/admin/templates/template-insights.png)

<small>The Template Insights dashboard with active-user and connection-latency widgets.</small>
```

For diagrams that alt text can't summarize, provide a longer description in the body of the page and reference it from the alt text.

*Enforced by `markdownlint` rule `MD045` for the alt-text-required requirement.*

## Decorative images

Mark images that carry no information beyond visual decoration with empty alt text.
Empty alt text tells the screen reader to skip the image rather than announce a meaningless filename.

```md
<img src="../../images/decorative/divider.png" alt="">
```

Use a raw `<img>` with `alt=""` for a decorative image, not the Markdown `![](…)` form.
The docs HTML check rejects `role`, `tabindex`, `lang`, and `aria-*` attributes, so `alt=""` is the only way to mark an image as decorative.
markdownlint rejects a Markdown image with empty alt text, because it can't tell a decorative image from one whose alt text is missing.

Decorative images are rare in the Coder docs.
Most images shown to a reader are screenshots or diagrams that convey information, and those images need descriptive alt text.
If you aren't sure, write descriptive alt text.

*Documentation-only.
No Vale rule.*

## Directional language

Screen-reader users navigate documents linearly and don't experience the visual layout.
Phrases like "see below," "above the table," or "the menu on the left" lose meaning when the reader can't see where elements sit on the page.
Sighted readers also benefit from semantic references when the page gets restructured or they jump in through an anchor link.

Refer to content by section heading, by document order (`the previous section`, `the following section`), or by anchor link.
Refer to UI elements by their label, not by their position on the screen.

**Do**:

> Refer to the [Latin abbreviations rule](#latin-abbreviations) for the comma convention.
>
> Add a `<small>` caption after the image.
>
> Open the **Workspaces** sidebar to switch templates.

**Don't**:

> Refer to the table below for the comma convention.
>
> Add a `<small>` caption underneath the image.
>
> Open the menu on the left to switch templates.

Common replacements:

| Avoid                        | Prefer                                                            |
|------------------------------|-------------------------------------------------------------------|
| see below                    | refer to the following section, refer to the `[Section](#anchor)` |
| see above                    | refer to the previous section, as described earlier               |
| top of the page              | beginning of the page                                             |
| bottom of the page           | end of the page                                                   |
| the menu on the left         | the **Sidebar** menu                                              |
| the right side of the screen | the **Details** panel                                             |
| scroll down                  | scroll to the `[Section](#anchor)`, scroll to the end             |

The rule covers prose.
Idiomatic stack metaphors like "built on top of Terraform" and phrasal verbs like "set up," "back up," "log in," and "shut down" aren't directional and stay as-is.

*Documentation-only.
No Vale rule.*

## Input-device-agnostic language

Coder docs reach readers who use mice, trackpads, touchscreens, keyboards, and assistive technologies such as screen readers and switch devices.
Don't assume the reader's input device when describing a UI interaction.

"Select" is the default verb for choosing or activating a UI control, instead of "click," "tap," or "press" (refer to [Select, not click](./word-choice.md#select-not-click)).
When a more specific verb names the interaction more precisely, use it instead, as long as it doesn't name a device: "open," "expand," "run," and "choose" are all device-agnostic.
"Click," "tap," "swipe," and "press [key]" name a device and belong only where the content is specifically about that device.

**Do**:

> Select the workspace to open its details page.
>
> Open the **Templates** tab, then expand **Advanced** to see the resource limits.

**Don't**:

> Tap the workspace to open its details page.
>
> Click the **Templates** tab, then click **Advanced** to expand it.

Exception: content that documents an input method by name describes that method directly, because the method itself is what the reader needs to know.
This covers references to a specific mouse button (a right-click context menu), a keyboard shortcut list, a touch-gesture reference, or third-party software that specifically records mouse clicks and keystrokes as part of what it does.

*Documentation-only.
No Vale rule for the general principle; `Coder.SelectClick` (refer to [Select, not click](./word-choice.md#select-not-click)) enforces the "click" case specifically, since it's the word this policy is violated with most often.*

## Plain English for international readers

Keep prose accessible to readers whose first language isn't English.
Two patterns add friction for non-native speakers without adding meaning, so the guide bans them:

### Avoid idioms and figurative language

Idioms (`under the weather`, `ballpark figure`, `get the ball rolling`, `at the eleventh hour`) and figurative language (`unleash`, `supercharge`, `dive in`, `out of the box`) rely on cultural context that doesn't translate.
They add no precision.
Replace them with the literal meaning.

**Do**:

> The estimated startup time is between 30 and 60 seconds.
>
> Run `coder login` to begin.
>
> Coder ships with a default template.

**Don't**:

> The ballpark figure for startup time is 30 to 60 seconds.
>
> Run `coder login` to get the ball rolling.
>
> Coder ships with a default template out of the box.

The rule covers developer idiom too.
"Spin up a workspace" becomes "create a workspace," "tear down the deployment" becomes "delete the deployment," "stand up a cluster" becomes "deploy a cluster," and "from scratch" becomes "from the beginning."
The figurative forms are so common in developer conversation that they no longer register as figurative, but they translate as badly as any other idiom.

*Enforced by `Coder.Idioms` at `suggestion` severity, for the idioms this section names.
No list of idioms is complete, so reviewers still check for the ones the rule misses.*

### Latin abbreviations

Put an example or a clarification in parentheses.
Inside the parentheses, write `for example` or `e.g.`, and `that is` or `i.e.`.
The English forms are preferred, because they are easier to read and to translate, and screen readers announce them as words instead of letters.
The abbreviations fit best in tables and other places where space is limited.

Both the English form and the abbreviation are accepted, so reviewers don't request changes for `e.g.` or `i.e.` alone.
When a line changes for another reason, reviewers suggest the English form and the parentheses.

The following Latin abbreviations are the only ones allowed in Coder docs:

| Abbreviation | Meaning                                        | Notes                                                                      |
|--------------|------------------------------------------------|----------------------------------------------------------------------------|
| `e.g.`       | for example                                    | Followed by a comma, inside parentheses.                                   |
| `i.e.`       | that is                                        | Followed by a comma, inside parentheses.                                   |
| `etc.`       | and so on                                      | Closes a list. The Oxford comma applies before it: `apples, oranges, etc.` |
| `vs.`        | versus, against, as opposed to, in contrast to | No comma. Example: `coder server vs. coder agent`.                         |
| `et al.`     | and others                                     | Citation contexts only. Follow the citation style's punctuation rules.     |

**Put `e.g.`, `i.e.`, and their English forms in parentheses.**
The parentheses make the sentence structure obvious and avoid a cascade of commas around the example.
The same applies to the English forms: `for example` and `that is` introducing a fragment go inside parentheses too.

**Do**:

> Many compute platforms work (for example, AWS, GCP, or a self-managed Kubernetes cluster).
>
> Many compute platforms work (e.g., AWS, GCP, or a self-managed Kubernetes cluster).
>
> The agent exits when the workspace stops (that is, when the build deletes its resources).
>
> The agent exits when the workspace stops (i.e., when the build deletes its resources).

**Don't**:

> Many compute platforms work, e.g., AWS, GCP, or a self-managed Kubernetes cluster.
>
> Many compute platforms work, for example AWS, GCP, or a self-managed Kubernetes cluster.
>
> The agent exits when the workspace stops, i.e., when the build deletes its resources.

The **Don't** versions are grammatical, but the comma cascade makes them read like run-on sentences.
A complete sentence that starts with `For example,` needs no parentheses:

> Some templates need a persistent volume.
> For example, a template that stores a database on the workspace disk needs one.

**One period when `etc.` ends a sentence.**
The period in `etc.` doubles as the sentence-ending period.

**Do**:

> The provisioner installs apples, oranges, etc.

**Don't**:

> The provisioner installs apples, oranges, etc..

When `etc.` ends a parenthetical at the end of a sentence, keep both periods.
The abbreviation's period closes `etc.`, the closing parenthesis follows, and the sentence-ending period falls outside the parenthesis.

**Do**:

> The provisioner handles produce (apples, oranges, etc.).

The same rule applies if `e.g.` or `i.e.` ever sits at the end of a sentence, though that placement is unusual.

**Citation form for `et al.`**
In an author-date citation, place a comma between the author phrase and the year, and keep the abbreviation's period.

**Do**:

> The protocol is described by Smith et al., 2020.
>
> The protocol is described by Smith et al. (2020).

**Less common Latin abbreviations aren't allowed.**
Latin abbreviations beyond the five in the table, such as `a priori`, `q.v.`, `viz.`, `n.b.`, `cf.`, and `ibid.`, are unfamiliar to non-specialist readers and invite misuse.
Replace them with plain English.

**Don't**:

> The default configuration is acceptable a priori.
>
> Refer to the deployment guide, q.v. for benchmarks.

<details>
<summary>Why these specific abbreviations are allowed</summary>

Major plain-language guides such as the [Google developer documentation style guide](https://developers.google.com/style/abbreviations), the [Microsoft Writing Style Guide](https://learn.microsoft.com/en-us/style-guide/abbreviations/), the [18F Content Guide](https://content-guide.18f.gov/our-style/inclusive-language/), and the [Plain Language Action and Information Network (PLAIN) federal guidance](https://www.plainlanguage.gov/guidelines/words/use-simple-words-phrases/) recommend English equivalents for all Latin abbreviations.
The argument is that the abbreviations are unfamiliar to many readers and frequently misused (`i.e.` confused with `e.g.`).

The Coder docs follow the spirit of that guidance for less common Latin and prefer the English forms in prose, but they still accept `e.g.`, `i.e.`, `etc.`, `vs.`, and `et al.`
These five are near-universal in industry technical writing.
Banning them burdens writers without a matching gain for readers familiar with the conventions of the genre.

</details>

*Enforced by `Coder.LatinAbbreviations` at `suggestion` level, for `e.g.`, `i.e.`, and `etc.` only.
The rule suggests the English form and never blocks either form.
It checks paragraphs, list items, headings, and blockquotes, and skips table cells and code.*

## Expand abbreviations on first use

Spell out an abbreviation the first time it appears on a page, followed by the abbreviation in parentheses: "Model Context Protocol (MCP)."
After that, use the abbreviation on its own.
Each page needs its own expansion, because readers arrive on a page from search or a link and don't read the docs in order.

The rule supports [WCAG 2.2 Level AAA](https://www.w3.org/TR/WCAG22/#abbreviations) Success Criterion 3.1.4 (Abbreviations), which asks for a way to find the expanded form of an abbreviation.
It also helps readers whose first language isn't English, and readers who know the concept but not its abbreviation.

**Do**:

> Register a Model Context Protocol (MCP) server for your organization.
> Each MCP server provides additional tools to the agent.

**Don't**:

> Register an MCP server for your organization.
> Each MCP server provides additional tools to the agent.

Write the expansion in lowercase unless it's a proper noun, such as a product, protocol, or standard name: "large language model (LLM)" but "OpenID Connect (OIDC)."
For a plural, add `s` to both forms: "large language models (LLMs)."

When the first use is a UI label in bold, keep the label exactly as the UI shows it and put the expansion elsewhere in the same paragraph or list item.

**Do**:

> Paste the path to the certificate authority (CA) certificate in **CA Path**.

**Don't**:

> Paste the path to the certificate in **certificate authority (CA) Path**.

A few abbreviations are familiar enough to every reader of the Coder docs that they don't need an expansion, such as API, CLI, URL, SSH, JSON, and UUID.
The `Coder.AbbreviationFirstUse` rule keeps that list, with the reason for each entry.
Extend the list only for an abbreviation that every reader of the docs already knows, not for one that a page's expected audience knows.
A Coder networking or identity term that the [glossary](../../reference/glossary.md) defines, such as DERP or OIDC, can also join the list, because the glossary gives readers one place to look it up.

The rule skips headings, code, link URLs, and pages generated from source code.
An abbreviation in a page title still needs its expansion in the body of the page.

*Enforced by `Coder.AbbreviationFirstUse` (`warning`).*

## Page title and sidebar title

A page's H1 and its sidebar title serve different jobs and may diverge.

- The **H1** is the page's grammatical declaration of what the page does.
  It works as the only line of text when the page is opened in isolation (Markdown source, RSS feed, mobile view that hides the sidebar, or a permalink shared in chat).
  Refer to [Declare audience and scope up front](./audience-and-scope.md#declare-audience-and-scope-up-front) for how the H1 names the outcome.
- The **sidebar title** is a navigation label.
  It fits the limited horizontal space of the sidebar and reads fast when the reader is scanning a tree of dozens of pages.
  The Coder docs site reads the sidebar title from the `title` field of the page's route in the `sidebar.yml` files under [`docs/`](../../sidebar.yml).

The two must each stand alone, but they don't need to be identical.
Breadcrumb depth already supplies one layer of context.
The sidebar title can drop redundancy that the parent breadcrumbs already imply.

Worked example.
A page reachable through **Administration** > **Authentication** > **Google** has parent breadcrumbs that already say "Administration" and "Authentication."
The sidebar title can be `Google` alone, and the H1 can be `Configure Google authentication with Coder`.
Both labels stand alone in their own context.

When the H1 and the sidebar title coincide (common for short-titled pages), that's fine.
When they diverge, the divergence is intentional and serves the reader.
The same pattern is common in mature docs sites.
AWS, Microsoft Learn, and GitHub Docs all pair task-focused H1s with shorter noun-focused sidebar titles.

Sibling sidebar titles, the entries under the same parent, share one grammatical shape.
Use all nouns, such as `Rancher`, `OpenShift`, and `Air-gapped K3s`, or all tasks, not a mix.
A reader scanning the tree compares siblings, and a mixed list reads as unrelated pages.

**Do**:

| Sidebar title | H1                                             |
|---------------|------------------------------------------------|
| Google        | Configure Google authentication with Coder     |
| Helm chart    | Deploy Coder on Kubernetes with the Helm chart |
| OIDC          | Configure single sign-on with OIDC             |

**Don't**:

| Sidebar title                              | H1                                             |
|--------------------------------------------|------------------------------------------------|
| Configure Google authentication with Coder | Configure Google authentication with Coder     |
| Click here for Helm install                | Deploy Coder on Kubernetes with the Helm chart |
| Page                                       | Configure single sign-on with OIDC             |

The first **Don't** row uses the full H1 as the sidebar title.
The sidebar title is redundant with the parent breadcrumbs and crowds the navigation tree.
The second row has a sidebar title that doesn't stand alone.
The third row has a sidebar title that tells the reader nothing.

*Documentation-only.
No Vale rule.*

## Page descriptions

Each page declares a description that appears in search engine results, in social-media previews, and in screen-reader page summaries.
Each page declares its description in its YAML front matter, the block at the top of the Markdown file.
The build copies that description into [`docs/manifest.json`](../../manifest.json), which the site reads.
The `sidebar.yml` in the page's folder, such as [`docs/sidebar.yml`](../../sidebar.yml) at the root, maps the page to its `title` and `path`, and does not set a description:

```markdown
---
title: Configure your workspace
description: Configure SSH access, environment variables, and autostart for a Coder workspace.
---
```

A good description:

- States what the page covers in one sentence.
- Stays under roughly 160 characters so search engines don't truncate it.
- Avoids marketing language and superlatives.
- Reads as a complete sentence.
- Ends with a period.

**Do**:

```markdown
---
description: Configure SSH access, environment variables, and autostart for a Coder workspace.
---
```

**Don't**:

```markdown
---
description: Workspace configuration
---
```

```markdown
---
description: The best, fastest, most reliable way to configure everything you need to know about Coder workspaces.
---
```

The short description tells the reader nothing.
The marketing description doesn't survive truncation and adds no information.

If a page doesn't yet have a description in its front matter, add one in the same PR that touches the page.

*Enforced by `scripts/docsmanifestgen` (`make lint/docs-manifest`) for the trailing period only.
No Vale rule.*

## Reading level

Aim for a Flesch-Kincaid grade level of 8 to 10 in body prose.
The target supports comprehension for non-native English readers, ESL audiences, and anyone skimming under time pressure.
The reading-level rule decomposes into prose rules covered elsewhere in this guide:

- [Short sentences and paragraphs](./voice-and-tone.md#keep-sentences-and-paragraphs-short).
  Aim for 25 words or fewer.
- [Active voice by default](./voice-and-tone.md#active-voice-by-default).
- [Present tense by default](./voice-and-tone.md#present-tense-by-default).
- Common words.
  Define jargon on first use.
- [Plain English for international readers](#plain-english-for-international-readers).
- [Plain language for product actions](./word-choice.md#stop-not-kill-turn-off-not-disable).
- [No weasel words](./word-choice.md#avoid-weasel-words).

A reading-level rule is part of [WCAG 2.1 Level AAA](https://www.w3.org/TR/WCAG21/#reading-level) Success Criterion 3.1.5.
The criterion is satisfied either by writing at the lower-secondary reading level or by providing an alternative version.
Coder docs write at the target reading level directly.

Editors that surface a grade-level score (Hemingway, Vale's `Readability.FleschKincaid`) are a useful spot check.
The grade level isn't a hard ceiling.
A reference page that requires technical vocabulary will read higher than a tutorial, and that's correct.

*Documentation-only.
No Vale rule wired.*

## Color contrast

The docs site theme controls color contrast, not the prose written on each page.
Tracked separately from this guide.
The target is WCAG 2.1 Level AA for normal text (contrast ratio 4.5:1) and Level AA for large text (3:1), with AAA (7:1 normal, 4.5:1 large) as the further target.

*Out of scope for this guide.
Tracked by the docs site theme.*

## Learn more

- [Style guide landing page](./README.md)
- [Voice and tone](./voice-and-tone.md)
- [Word choice](./word-choice.md)
- [Formatting](./formatting.md)
