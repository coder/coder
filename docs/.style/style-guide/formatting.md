---
review-personas: [structure, language]
---

# Formatting

Coder documentation uses bold for UI elements, italics for emphasis, and code font for identifiers.
Code blocks declare a language.
The rules on this page set those defaults.
The page also covers callouts and tabs, lists and tables, and links and images.

For descriptive link text and image alt text, refer to [Accessibility and inclusion](./accessibility-and-inclusion.md).
The accessibility-driven rules live on that page so heading structure, language, link text, and alt text stay together.

## One sentence per line

Write each sentence on its own Markdown source line.
Don't split a sentence across multiple lines, and don't wrap to a fixed column width.

The convention produces cleaner diffs and faster authoring.
A sentence-level edit changes one line, not a paragraph reflow, so reviewers see exactly which sentence moved.
The rule applies the same way for humans and LLMs: end a sentence, start a new line.

What counts as a single line:

- One declarative, interrogative, or imperative sentence ending in a period, question mark, or exclamation point.
- The full text of a single bullet item, numbered list entry, or blockquote line.

What doesn't get its own line:

- Mid-sentence clauses or phrases.
- Source inside fenced code blocks, where the language's own conventions apply.
- Table rows, which are governed by `markdown-table-formatter`.

The examples show Markdown source, not rendered output, because the convention governs how the source lines are laid out.

**Do**:

```md
The Coder agent connects to the workspace, opens a Tailscale tunnel, and forwards SSH and IDE traffic over the tunnel.
```

**Don't** (mid-sentence clause breaks):

```md
The Coder agent connects to the workspace,
opens a Tailscale tunnel,
and forwards SSH and IDE traffic over the tunnel.
```

**Don't** (fixed column wrap):

```md
The Coder agent connects to the workspace, opens a Tailscale
tunnel, and forwards SSH and IDE traffic over the tunnel.
```

Both **Don't** versions make the source harder to scan and cause spurious diffs on small edits.

`markdownlint`'s `MD013` (line length) is already disabled, so the convention is editorial.
Configure editors that auto-wrap on save to leave the source alone.

`Coder.OneSentencePerLine` flags a sentence boundary followed by more text on the same source line.
The rule is enabled per directory in `.vale.ini` rather than repo-wide, because the convention postdates most of the corpus.
A directory joins the allowlist once its pages are converted.

*Vale rule: `Coder.OneSentencePerLine` (warning).*

## Text formatting

The rules in this section cover inline formatting that lives inside a paragraph.

### Bold for UI elements

Use bold for the literal text of UI elements the reader interacts with: buttons, menu items, page titles, field labels, tab names.
Bold tells the reader "this is the thing you select or read."

When the reader navigates across multiple UI elements, join each element with a greater-than sign (`>`) surrounded by spaces.
The separator makes the navigation path scannable and matches the convention in Microsoft and Google developer documentation.

**Do**:

> Select **Templates** > **Settings** > **Schedule**.
>
> Navigate to **Workspaces** > **New workspace**.

**Don't**:

> Navigate to "Templates" > "Settings" and select the Schedule tab.
>
> Navigate to *Templates* > *Settings* and select the *Schedule* tab.
>
> Click **Templates**, then click **Settings**, then click **Schedule**.

*Documentation-only.
No Vale rule.*

### Italics for emphasis only

Reserve italics for genuine emphasis where bold would be too loud.
Do not use italics for UI elements, identifiers, or product names.

**Do**:

> Restarting the workspace deletes ephemeral state.
> Save your work *before* you select **Restart**.

**Don't**:

> Navigate to *Templates* > *Settings*.

*Documentation-only.
No Vale rule.*

### Code font

Use backticks (inline code font) for the following:

- User input.
- Command names and flag names.
- Filenames, file paths, and directory names.
- Environment variables.
- HTTP verbs and status codes.
- Configuration keys.
- Code identifiers (function names, struct names, package names).
- Placeholder variables.
- Literal text the product displays that the reader matches, such as an error message or a status message.
  Bold stays the format for UI elements the reader acts on, such as buttons and menu items (refer to [Bold for UI elements](#bold-for-ui-elements)).

**Do**:

> Run `coder login --token <token>` to authenticate.
> Set `CODER_URL` in your environment first.
>
> The server returns `404 Not Found` when the workspace doesn't exist.
>
> If the build fails with `Please try again later`, wait and run the build again.

**Don't**:

> Run "coder login --token \<token\>" to authenticate.
> Set CODER_URL in your environment first.
>
> The server returns 404 when the workspace doesn't exist.
>
> If the build fails with "Please try again later", wait and run the build again.

*Documentation-only.
No Vale rule.*

## Block elements

The rules in this section cover block-level structures that stand on their own line or own region.

### Code blocks with language fences

Every fenced code block declares a language.
Use the most specific language tag available:

- `sh` for a shell command or a shell script.
  Use `sh` when the block is input the reader types or a script they save, and the block doesn't also show output.
- `console` for an interactive session that shows the typed command and its output together.
  Prefix each typed line with `$`.
- `ps1` for Windows command-line blocks.
  PowerShell is the default Windows shell in the Coder docs.
  `pwsh` and `powershell` are not the canonical tag.
  Use `ps1`.
  `ps1` is Shiki's PowerShell alias.
  It's also GitHub's `.ps1` file extension, which GitHub's Markdown renderer falls back to when a fence label isn't a recognized language name.
  `ps` isn't registered either way and won't highlight on GitHub today.
- `tf` for Terraform and HCL.
  `terraform` and `hcl` are not the canonical tag.
  Use `tf`.
  Shiki ships `terraform` and `hcl` as two distinct grammars.
  `tf` aliases the more specific `terraform` grammar (not `hcl`) and matches what nearly every Coder docs code block contains.
- `yaml` for YAML.
  `yml` is not the canonical tag.
  Use `yaml`.
- `go` for Go.
- `json` for JSON.
  `jsonc` is a distinct Shiki grammar for JSON that permits comments.
  Use it only for blocks that contain comments.
  Otherwise use `json`.
- `dotenv` for `.env`-style `KEY=VALUE` blocks.
- `txt` for command output shown on its own, and for any block with no syntax to highlight.
  `text`, `output`, `none`, and `url` are not the canonical tag.
  Use `txt`.
- `dockerfile` for Dockerfiles, lowercase.
  `Dockerfile` (capitalized) is not a valid tag.
- `md` for Markdown, including Markdown shown as a fenced example inside another Markdown file.
  `markdown` is not the canonical tag.
  Use `md`.
- `tsx` for TypeScript, including plain (non-JSX) TypeScript.
  `ts` and `typescript` are not the canonical tag.
  Use `tsx`.
  `tsx` mis-tokenizes the legacy angle-bracket type-assertion syntax (`<Type>value`), which is invalid in real `.tsx` files anyway.
  Write casts as `value as Type` instead.
  That form is unambiguous under both grammars and is already the idiomatic style.

`bash` and `shell` are aliases of `sh`.
Use `sh` so the corpus stays consistent.

A command with no output shown is `sh`, not `console`.
To show a command together with its output, either use one `console` block with `$` before the typed line, or split the command into an `sh` block and the output into a `txt` block.

The auto-generated Coder CLI reference under `docs/reference/cli/` labels its command-usage blocks `console`.
That output is generated.
Do not copy the pattern into hand-written pages.

The docs site highlights code with [Speed-Highlight](https://github.com/speed-highlight/core), which detects the language from the code content, not from the fence label.
The fence label still drives highlighting on GitHub and in code editors, and `markdownlint` rule `MD040` requires one, so always declare the most specific language.
A future docs renderer may adopt [Shiki](https://shiki.style), which fails the build on a fence label it doesn't recognize as a language or alias, so use only tags Shiki supports.
For content with no sensible language tag, fall back to `txt`.
A fence label needing a grammar Shiki doesn't bundle (for example `promql` or `caddyfile`) stays as-is.
Register it as a custom grammar when the site adopts Shiki, rather than degrading it to `txt`.

**Do**:

````markdown
```sh
coder templates push -d ~/coder-quickstart -y quickstart
```

```console
$ coder templates list
NAME        LAST UPDATED
quickstart  2 minutes ago
```
````

**Don't**:

````markdown
```
coder login --token <token>
```

```console
coder templates push -d ~/coder-quickstart -y quickstart
```
````

The first **Don't** omits the language.
The second labels a bare command `console` but shows no output, so `sh` is correct.

*Enforced by `markdownlint` rule `MD040` for the missing-language case.*

### Copy-pasteable code samples

A reader copies a code sample and runs it.
Every sample runs as written once the reader replaces the placeholders that the page names.

- Put a command the reader runs in an `sh` block, and its output in a separate `txt` block, so the copied text holds only the command.
- On an API endpoint page, give a near-complete snippet: the method, the full path, the authentication header, and a request body that the endpoint accepts.
- In a configuration edit, show only the keys the reader changes, with the parent keys that place them.
- Write a value that depends on the reader's deployment, such as the access URL, as a clear placeholder, for example `https://coder.example.com`.
  Only docs shown inside the Coder product may fill in values from the reader's own deployment, and those docs don't exist yet.

**Do**:

````md
```sh
curl https://coder.example.com/api/v2/users/me \
  -H "Coder-Session-Token: $CODER_SESSION_TOKEN"
```

```yaml
coder:
  env:
    - name: CODER_TELEMETRY_ENABLE
      value: "false"
```
````

**Don't**:

````md
```sh
curl /users/me
```
````

The **Don't** example leaves out the host, the `/api/v2` prefix, and the authentication header, so the copied command fails.
A configuration edit that pastes the whole Helm values file has the same problem in reverse: the reader can't tell which key changed.

*Documentation-only.
No Vale rule.*

### Commands that pipe a download into a shell

When a command downloads a script and pipes it into a shell, pass curl `-fsSL`.
Without `-f`, curl writes the body of an HTTP error response to stdout, and the shell runs that error page as a script.
With `-f`, curl exits non-zero and writes nothing, so a failed download fails closed.

**Do**:

```sh
curl -fsSL https://coder.com/install.sh | sh
```

**Don't**:

```sh
curl -L https://coder.com/install.sh | sh
```

*Documentation-only.
No Vale rule.*

### Input and output side by side

When a page explains how an input produces an output, show both, one after the other: the input first, then the output it produces.
The reader can compare their own result with the page, the way the Jsonnet and Sass documentation pair each example with its result.

**Do**:

````md
```sh
coder list --output json | jq -r '.[].name'
```

```txt
dev
docs-preview
```
````

**Don't**:

````md
```sh
coder list --output json | jq -r '.[].name'
```

This prints the name of each workspace.
````

*Documentation-only.
No Vale rule.*

### Callouts

Use the GitHub callout syntax for asides.
Use them sparingly.
Prose should carry the message.

| Callout          | Use for                                                                                                                                             |
|------------------|-----------------------------------------------------------------------------------------------------------------------------------------------------|
| `> [!NOTE]`      | Supplementary context the reader benefits from but doesn't need to act on before proceeding                                                         |
| `> [!TIP]`       | An optional optimization, shortcut, or related feature                                                                                              |
| `> [!IMPORTANT]` | Information the reader must know before they start, such as a required role or access level. Never an action: required actions go in numbered steps |
| `> [!WARNING]`   | An action with a serious side effect (data loss, downtime, security exposure) that the reader must read before doing                                |
| `> [!CAUTION]`   | A severe or irreversible consequence; reserve for cases where `WARNING` isn't strong enough                                                         |

No callout carries a required action.
Refer to [Callouts inform, steps instruct](./procedural-writing.md#callouts-inform-steps-instruct).

*Documentation-only.
No Vale rule: Vale can't tell whether a callout carries a required action, so reviewers check this rule.*

### Tabs for parallel content

Use tabs when the reader picks one path that applies to their situation: installation methods on different operating systems, platform-specific commands, or API client SDKs in different languages.
Do not use tabs to hide information the reader needs regardless of choice.

The docs site renders a `<div class="tabs">` wrapper as a tabbed interface.
The first heading inside the wrapper sets the tab level.
Each heading at that level becomes a tab label, and everything from that heading to the next one at the same level (or to the closing `</div>`) becomes the tab panel.
For which level to use, refer to [Tab headings sit one level below their section](#tab-headings-sit-one-level-below-their-section).

**Do**:

````markdown
<div class="tabs">

### macOS

```sh
brew install coder/coder/coder
```

### Linux

```sh
curl -fsSL https://coder.com/install.sh | sh
```

### Windows

```ps1
winget install Coder.Coder
```

</div>
````

Leave a blank line after the opening `<div>` and before the closing `</div>` so the Markdown processor parses the inner content as Markdown rather than HTML.

*Documentation-only.
No Vale rule.*

### Tabs for every way to do a task

When a page asks the reader to do something, give a tab for each way to do it, in this order: Dashboard, CLI, and REST API.
Readers who prefer one interface then find it on every page.
Leave out a tab only when that surface can't do the task, and confirm that in the code before you leave it out.

The docs site keeps tab sets with the same labels in sync across pages, so use these labels exactly.
`coder exp api` is experimental today.
When it becomes generally available, every REST API tab also gets the matching `coder api` command.

*Documentation-only.
No Vale rule.*

### Tabs for deployment settings

Document a deployment setting with three tabs, in this order: Environment variable, CLI flag, and YAML.
The order runs from the most common way to set it to the least common.
Use these labels exactly on every page, so the tab sets stay in sync across pages.
When a page documents two settings, give each setting its own section and its own tab set.

*Documentation-only.
No Vale rule.*

### Tabs for workspace operating systems

Do not assume that a workspace runs Linux.
For a command that runs inside a workspace, use a tab for each operating system, ordered by how common it is in workspaces: Linux, Windows, and macOS.
Include only the operating systems where the step applies.

*Documentation-only.
No Vale rule.*

### Tab headings sit one level below their section

A tab set's headings are one level below the heading of the section that holds it: H3 tabs in an H2 section, and H4 tabs in an H3 section.
When one section holds two tab sets, give each tab set its own H3 sub-heading, with H4 headings for its tabs.
Otherwise the repeated tab labels, such as Dashboard, CLI, and REST API, are sibling headings with the same text, and markdownlint's `MD024` (`siblings_only`) fails.

**Do**:

```markdown
## Manage API tokens

### Create a token

<div class="tabs">

#### Dashboard

#### CLI

</div>

### Delete a token

<div class="tabs">

#### Dashboard

#### CLI

</div>
```

*Documentation-only.
markdownlint `MD024` catches repeated sibling headings, not the heading level of a tab set.*

### Cards for lists of destinations

When a page lists destinations for the reader to choose from, put the list in a `<div class="cards">` wrapper.
This applies to group pages, landing pages, hubs, and "Common tasks" sections.
Do not use a `<children>` tag, a table of links, a bare list of links, or a series of sections that each say "This content moved to" another page.

The docs site renders each item of the list as a card.
Start each item with the link, then add a colon and one sentence that says what the reader can do there.

**Do**:

```markdown
<div class="cards">

- [SSH](./ssh.md): Open a shell from your terminal or any SSH client with the Coder CLI.
- [Web terminal](./web-terminal.md): Open a shell in your browser, with nothing to install.

</div>
```

**Don't**:

```markdown
## SSH

This content moved to [SSH](./ssh.md).

## Web terminal

This content moved to [Web terminal](./web-terminal.md).
```

When cards replace sections, keep each old section's anchor as a raw `<a id="..."></a>` tag, so old deep links still land on the page.

*Documentation-only.
No Vale rule.*

### Pointer-only sections become Learn more links

A section whose only content is a pointer to another page, such as "Refer to X," becomes a bullet in the page's Learn more list.
Keep the old section's anchor as a raw `<a id="..."></a>` tag, so old deep links still land on the page.

*Documentation-only.
No Vale rule.*

### Lists

If a sentence enumerates more than 5 items, rewrite it as a bulleted list.
A prose list of 6 or more items is hard to scan.
A bulleted list scans faster and takes less effort to maintain.

Unordered lists are for items that have no required order.
Ordered lists are for sequential steps the reader follows in order.
Steps in an ordered list start with an imperative verb.

Punctuation on list items follows the structure of each item:

- **Complete sentences**: end with a period.
- **Phrases that complete the lead-in clause from the preceding paragraph**: end with a period when the combined paragraph plus item reads as a sentence.
- **Single-word or short-phrase labels**: no terminal punctuation.

Do not mix the styles inside one list.
If one item is a complete sentence, rewrite the rest so every item is a complete sentence.

**Do**:

```md
1. Run `coder login` to authenticate.
2. Create the workspace template.
3. Build the workspace from the template.
```

```md
The provisioner supports:

- AWS
- Azure
- Google Cloud
```

```md
The agent reconnect logic uses the following timeouts:

- Initial reconnect: 1 second.
- Backoff factor: 2.
- Maximum delay: 30 seconds.
```

**Don't**:

```md
1. The user runs `coder login` to authenticate
2. Creating the workspace template comes next.
3. Then the workspace gets built from the template
```

```md
The provisioner supports:

- AWS.
- Azure
- Google Cloud.
```

The first **Don't** mixes punctuation styles and uses non-imperative leads.
The second mixes punctuation inside one list and uses periods on single-word labels.

For a "Learn more" list of links, treat each item as a label: no terminal period, and no leading "And" or "Or."
When such a list needs a lead-in, end the lead-in with a colon on a clause that stands on its own, rather than dangling the colon off a sentence the bullets then finish.

**Do**:

```md
You have two options:

- Install the tool with `apt-get` in the template's startup script.
- Bake the tool into the workspace image.
```

```md
## Learn more

- [Extending templates](./extending-templates.md)
- [Terraform modules](https://developer.hashicorp.com/terraform/language/modules)
```

**Don't**:

```md
Install it where it persists across rebuilds:

- Add it to the template's startup script with `apt-get`.
- Or bake it into the workspace image.
```

The **Don't** dangles the colon off a sentence and starts a bullet with "Or."

*Documentation-only.
No Vale rule.*

### Tables

Use tables to compare options, list parameters, or show permissions.
Keep tables simple.
Avoid nested formatting and avoid tables that would read better as prose.

Keep tables narrow enough that they fit the readable text column without horizontal scrolling.
If a column needs more than a short phrase, rewrite the cell into the page body or break the table into two narrower tables.
A table that forces columns so narrow that words split across lines reads worse than the equivalent prose.

If a table needs many columns to capture the data, reconsider whether a table is the right structure.
A definition list or a sequence of subsections may serve the reader better.

Give every header cell text that names its column or row, including the top-left corner cell of a matrix.
A screen reader announces an empty header cell as a column or row with no name, and a cell holding only `&nbsp;` or `<br>` is still empty.
For a matrix corner, name what the row headers hold, such as `Permission`.

*Enforced by `scripts/docshtmlcheck` (`empty-table-header`) for header cells with no text.
The rest of the section is documentation-only.*

### Links

Use Markdown link syntax (`[text](url)`).
Prefer relative paths within the docs (`../reference/cli/index.md`) over absolute URLs (`https://coder.com/docs/reference/cli`), so the link survives a future move of the docs site.

Links to non-docs locations in the Coder codebase (source files, CI workflows, tests) also use relative paths.
The docs site renderer resolves those paths to the canonical GitHub URLs automatically.
A relative link to [`scripts/develop.sh`](../../../scripts/develop.sh) reads correctly on GitHub when browsing the repo and on the docs site when reading the published page.

Anchor links to a specific section use the GitHub-flavored slug: lowercase the heading, replace spaces with hyphens, and drop punctuation (`./word-choice.md#refer-to-or-visit-not-see-or-check-out`).

External URLs use the full `https://` form.
Do not strip the protocol.

For the link-text rule that screen readers and reading-out-of-context demand, refer to [Descriptive link text](./accessibility-and-inclusion.md#descriptive-link-text).

*Documentation-only.
No Vale rule for the syntax conventions.*

### Images

Place image assets under the matching subdirectory of `docs/images/`.
Use lowercase filenames with hyphens between words (`template-insights-dashboard.png`).
Reference the asset with a relative path from the Markdown source.

Captions follow the image in a `<small>` tag.

```md
![Template Insights dashboard with weekly active users and connection latency charts](../../images/admin/templates/template-insights.png)

<small>The Template Insights dashboard with active-user and connection-latency widgets.</small>
```

For alt text and decorative-image conventions, refer to [Alt text for images](./accessibility-and-inclusion.md#alt-text-for-images) and [Decorative images](./accessibility-and-inclusion.md#decorative-images).

*Documentation-only for asset path conventions.
Alt-text requirement enforced by `markdownlint` rule `MD045`.*

### Screenshots sparingly

Use screenshots only when a sighted reader would be confused without the visual aid.
Prefer a worked example, a code block, or a precise written instruction over a screenshot.

> If a picture is worth a thousand words, then a good example is worth at least twice that amount.
>
> Adapted from Lorna Jane Mitchell's [Short tech writing style guide for developers](https://lornajane.net/posts/2024/short-tech-writing-style-guide-for-developers).

Screenshots carry an ongoing maintenance burden.
The product UI changes, strings get renamed, themes get retuned, and a screenshot that was accurate at merge time goes stale without warning.
Readers who encounter a stale screenshot lose confidence in the page, and a reader using a screen reader can't use the screenshot at all.
The writer who adds a screenshot owns the cost of replacing it every time the captured surface changes.

When a screenshot is the right answer:

- Capture the minimum surface area.
  Crop to the smallest region that resolves the confusion the page is addressing.
- Provide alt text that conveys the purpose of the screenshot, per [Alt text for images](./accessibility-and-inclusion.md#alt-text-for-images).
- Pair the screenshot with the written instruction.
  The written instruction is authoritative.
  The screenshot is a check on the reader's understanding, not a replacement for the words.

**Do**:

> Open the workspace settings page.
> Set **Autostart** to **Weekdays at 9 AM** and select **Save**.

**Don't**:

> ![Workspace settings page with Autostart set to Weekdays at 9 AM](../../images/workspaces/autostart.png)
>
> Configure autostart as shown in the screenshot.

The authoritative screenshot policy, including the obfuscation, PHI, and PII rules, lives in [`content-guidelines.md`](../content-guidelines.md).

*Documentation-only.
Enforcement is editorial.*

## Learn more

- [Style guide landing page](./README.md)
- [Accessibility and inclusion](./accessibility-and-inclusion.md)
- [Capitalization and punctuation](./capitalization-and-punctuation.md)
