---
title: Link workspaces to template docs
description: Add a workspace app that opens a section of the template's README on the template's Docs page.
---

This guide is for template authors who want developers to reach one section of the template's documentation from their workspace.
Coder shows the template's `README.md` file on the template's **Docs** page, and each heading on that page has its own link.
You add a [`coder_app`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/app) resource that opens one of those links, such as the steps to connect with remote desktop.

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

The link always opens the README of the template's active version, not the version that the workspace was built from.
If the active version renames or removes the heading, the link opens the **Docs** page at the top.
After workspaces link to a heading, you should keep the text of that heading the same in new versions.

## Learn more

- [Coder apps](./index.md#coder-apps)
- [`coder_app` resource](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/app) in the Terraform Registry
- [`coder_workspace` data source](https://registry.terraform.io/providers/coder/coder/latest/docs/data-sources/workspace) in the Terraform Registry
