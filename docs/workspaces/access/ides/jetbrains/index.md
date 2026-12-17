---
title: JetBrains IDEs
description: Connect JetBrains IDEs to your Coder workspace with the Coder provider for JetBrains Toolbox.
---

You can work in your Coder workspace from a JetBrains IDE, such as IntelliJ IDEA or PyCharm, through [JetBrains Toolbox](https://www.jetbrains.com/toolbox-app/).
The Coder provider for Toolbox signs in to your Coder deployment, lists your workspaces, and opens an IDE that runs in the workspace.
Toolbox is the recommended way to connect a JetBrains IDE to Coder.

To use AI Gateway with JetBrains agents, refer to the [JetBrains client setup](../../../../ai-governance/connect/clients/jetbrains.md).

## Supported IDEs

You can use these JetBrains IDEs for remote development in a Coder workspace:

- IntelliJ IDEA
- CLion
- GoLand
- PyCharm
- Rider
- RubyMine
- WebStorm
- PhpStorm
- RustRover

Remote development works with paid and non-commercial licenses of JetBrains IDEs.

## Install the Coder provider for Toolbox

These instructions use Coder plugin version 0.9.5 or later, which requires JetBrains Toolbox version 3.9.0 or later.
For more about Toolbox providers, refer to the [JetBrains documentation](https://www.jetbrains.com/help/toolbox-app/manage-providers.html#shx3a8_18).

1. Install [JetBrains Toolbox](https://www.jetbrains.com/toolbox-app/) version 3.9.0 or later.
1. Open the Toolbox App.
1. From the switcher drop-down, select **Manage Providers**.
1. In the **Providers** window, select the **Coder** provider.
1. Select **Install**, or update an existing installation to version 0.9.5 or later.

![Install the Coder provider in JetBrains Toolbox](../../../../images/user-guides/jetbrains/toolbox/install.png)

<a id="connect"></a>

## Connect to a workspace

1. In the Toolbox App, select **Coder**.
1. Enter your Coder deployment URL and select **Sign In**.

   ![JetBrains Toolbox Coder provider URL](../../../../images/user-guides/jetbrains/toolbox/login-url.png)

1. Enter a session token and select **Connect**.

   ![JetBrains Toolbox Coder provider token](../../../../images/user-guides/jetbrains/toolbox/login-token.png)

Toolbox lists your workspaces, and you can open and work on projects in them.

![JetBrains Toolbox Coder Workspaces](../../../../images/user-guides/jetbrains/toolbox/workspaces.png)

## Use URI parameters

To connect directly or create a bookmark, use a custom Uniform Resource Identifier (URI) link with parameters:

```sh
jetbrains://gateway/com.coder.toolbox?url=https://coder.example.com&token=<auth-token>&workspace=my-workspace
```

Required parameters:

- `url`: Your Coder deployment URL.
- `token`: Your Coder session token.
- `workspace`: The name of your workspace.

Optional parameters:

- `agent_id`: The ID of the agent, required only if the workspace has more than one agent.
- `folder`: The project folder to open.
- `ide_product_code`: The IDE product code, for example `IU` for IntelliJ IDEA Ultimate.
- `ide_build_number`: The build number of the JetBrains IDE.

For more details, refer to the [coder-jetbrains-toolbox repository](https://github.com/coder/coder-jetbrains-toolbox#connect-to-a-coder-workspace-via-jetbrains-toolbox-uri).

## Configure internal certificates

If your Coder deployment uses internal certificates, configure them in the Coder provider settings in Toolbox:

1. In the Toolbox App, select **Coder**.
1. Select the (⋮) next to the username in the top right corner.
1. Select **Settings**.
1. Enter the path to your certificate authority (CA) certificate in the **CA Path** field.

   ![JetBrains Toolbox Coder Provider certificate path](../../../../images/user-guides/jetbrains/toolbox/certificate.png)

## Troubleshooting

If you can't connect to your workspace through JetBrains Toolbox, turn on debug logging and capture the logs.

<a id="enable-debug-logging"></a>

### Turn on debug logging

1. Open Toolbox.
1. Go to **Toolbox App Menu (hexagonal menu icon)** > **Settings** > **Advanced**.
1. In **Log level**, select `DEBUG`.
1. Select the back button at the top.
1. Retry the operation that failed.

### Capture debug logs

1. Go to **Toolbox App Menu** > **About** > **Show log files**.
1. Attach the `jetbrains-toolbox.log` file to your support ticket.

### Collect a workspace support bundle

After you sign in, the Coder page in Toolbox lists environments, each representing a workspace and agent pair.
To collect a diagnostic archive for a workspace, select **Collect logs** from the environment's action menu on that page or in the individual environment view.
With Coder plugin version 0.9.5 or later, the archive also includes a nested `coder-support.zip` with Coder deployment, workspace, and agent diagnostics, plus local CLI SSH logs when available.
For the requirements, procedure, and archive contents, refer to [JetBrains Toolbox](../../../../support/support-bundle.md#jetbrains-toolbox) in the support bundle docs.

> [!NOTE]
> The general **Settings** > **About** > **Collect logs and diagnostic data** action doesn't generate a Coder support bundle.

With Coder plugin version 0.9.4 or earlier, capture the Toolbox logs as described above and [generate a Coder support bundle with the CLI](../../../../support/support-bundle.md#generate-with-the-cli).
Upgrading Toolbox alone doesn't add bundle collection to those plugin versions.

If you still have trouble, [create a GitHub issue](https://github.com/coder/coder/issues) or ask in the [Coder Discord](https://discord.gg/coder).

## JetBrains Gateway

Coder support for JetBrains Gateway is deprecated.
If you still use it, refer to [JetBrains Gateway](./gateway.md), and plan your [migration to Toolbox](https://www.jetbrains.com/help/toolbox-app/jetbrains-gateway-migrations-guide.html).

<a id="additional-resources"></a>

## Learn more

- [JetBrains Toolbox documentation](https://www.jetbrains.com/help/toolbox-app)
- [Coder JetBrains Toolbox plugin on GitHub](https://github.com/coder/coder-jetbrains-toolbox)
