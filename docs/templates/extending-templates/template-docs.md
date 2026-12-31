---
title: Link workspaces to template docs
description: Add a workspace app that opens a section of the template's README or another published Markdown file on the template's Docs page.
---

This guide is for template authors who want developers to reach one section of the template's documentation from their workspace.
Coder shows the template's `README.md` file on the template's **Docs** page, and each heading on that page has its own link.
You add a [`coder_app`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/app) resource that opens one of those links, such as the steps to connect with remote desktop.
You can also publish other Markdown files from the template, each on its own tab of the **Docs** page.

## Add a section to the README

1. In the template's root directory, add a heading to `README.md`, such as `## Remote desktop`.
1. Push the template, then promote the new version to active.

   The **Docs** page shows the README of the template's active version.

Coder builds the link for each heading from the heading's text, the same way GitHub does.
Letters become lowercase, spaces become hyphens, and most punctuation is removed, so `## Remote desktop` links to `#remote-desktop`.
When two headings have the same text, the link for the second heading ends in `-1`, the link for the third ends in `-2`, and so on.
To link from one section of the README to another, use the heading's link, such as `[Remote desktop](#remote-desktop)`.

To copy the exact link for a heading:

1. Open the template, then select **Docs**.
1. Open the table of contents, which is the list icon above the document.
1. Select the heading.

   The page scrolls to the heading, and the browser's address bar shows the URL of the section.

You can also select the link icon next to a heading.
If the icon is hidden, point to the heading or move focus to it.

## Publish other Markdown files

By default, the **Docs** page shows only `README.md`.
To give a topic its own tab, publish the other Markdown files in the template's root directory.
Each published file has its own tab, named after the file, and its own table of contents.

> [!WARNING]
> Publishing shows every `.md` file in the template's root directory to everyone who can view the template.
> Before you publish, move maintainer notes and other internal `.md` files into a subdirectory, or developers can read them.

1. Add `coder_publish_root_markdown: true` to the front matter at the top of `README.md`:

   ```md
   ---
   display_name: Windows
   coder_publish_root_markdown: true
   ---
   ```

   Only the unquoted value `true` publishes the files.
   If `README.md` has no front matter, add the block with only the `coder_publish_root_markdown` line.

1. Add a Markdown file with the `.md` extension to the template's root directory, such as `RDP.md`.
1. Push the template, then promote the new version to active.

The **Docs** page shows `README.md` first, then the other published files, sorted by file name with uppercase letters before lowercase letters.
Coder publishes only files whose names end in a lowercase `.md` extension.
It doesn't publish files with other extensions, such as `.markdown` or `.MD`, files whose names start with a period, or files in subdirectories.
In addition to `README.md`, you can publish up to 32 `.md` files, each up to 1&nbsp;MiB and together up to 4&nbsp;MiB.

Coder rejects the template version when any of these is true:

- A published file is a symbolic link instead of a regular file.
- A published file isn't valid text in the `UTF-8` encoding.
- Two `.md` file names in the root directory differ only in letter case, such as `RDP.md` and `rdp.md`.
- A published file name contains a backslash or a nonprinting character.
- The files exceed the count or size limits.

Coder publishes the files when you create a template version, and the version keeps them.
Versions that you created before you added the setting don't show other files.
To stop publishing, remove the setting, then push and promote a new version.

To link from one published file to another, use a relative link with the file name, such as `[connection steps](RDP.md#connect)` or `[overview](README.md)`.

## Add a link to the workspace

1. If the template doesn't declare the `coder_workspace` data source, add it to the template's Terraform:

   ```tf
   data "coder_workspace" "me" {}
   ```

1. Add a `coder_app` resource that opens the section:

   ```tf
   resource "coder_app" "remote-desktop-docs" {
     agent_id     = coder_agent.main.id
     slug         = "remote-desktop-docs"
     display_name = "Remote desktop guide"
     icon         = "/icon/rdp.svg"
     external     = true
     open_in      = "tab"
     url          = "${data.coder_workspace.me.access_url}/templates/acme/${data.coder_workspace.me.template_name}/docs#remote-desktop"
   }
   ```

1. In `url`, replace `acme` with the name of the organization that owns the template.
1. In `url`, replace `remote-desktop` with the link for your README section.
1. If the section is in a published file, add the `doc` query parameter with the file name before the `#`:

   ```tf
   url = "${data.coder_workspace.me.access_url}/templates/acme/${data.coder_workspace.me.template_name}/docs?doc=RDP.md#connect"
   ```

   If the file name contains spaces or other reserved characters, encode it with Terraform's [`urlencode` function](https://developer.hashicorp.com/terraform/language/functions/urlencode).

1. Push the template, then promote the new version to active.

When a workspace builds, Coder fills in the deployment's access URL and the template's name.
With `external = true`, the dashboard opens the URL in the developer's browser instead of through the workspace.
With `open_in = "tab"`, the **Docs** page opens in a new browser tab.
Without it, the page opens in a window without navigation controls.

## Verify the link

1. If your workspace uses an older template version, update it to the active version.
1. On the workspace page, select **Remote desktop guide**.

The **Docs** page opens in a new tab and scrolls to the **Remote desktop** section.
If you aren't signed in to Coder, Coder opens the same section after you sign in.

## Keep links working across template versions

The link always opens the docs of the template's active version, not the version that the workspace was built from.
If the active version renames or removes the heading, the link opens the **Docs** page at the top.
If the active version doesn't publish the file that `doc` names, the **Docs** page shows `README.md` with the message "Document not found. Showing README.md instead."
After workspaces link to a heading, you should keep the file name and the text of that heading the same in new versions.

## Learn more

- [Coder apps](./index.md#coder-apps)
- [`coder_app` resource](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/app) in the Terraform Registry
- [`coder_workspace` data source](https://registry.terraform.io/providers/coder/coder/latest/docs/data-sources/workspace) in the Terraform Registry
