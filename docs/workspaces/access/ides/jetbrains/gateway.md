---
title: JetBrains Gateway
description: Use JetBrains Gateway to open and work in your Coder workspace from a full JetBrains IDE.
state: [deprecated]
---

> [!IMPORTANT]
> Coder support for JetBrains Gateway is deprecated.
> Use [JetBrains Toolbox](./index.md) instead.

JetBrains Gateway is a compact desktop app that lets you work remotely with a JetBrains IDE without downloading one.
To move from Gateway to Toolbox, refer to the JetBrains [Gateway migration guide](https://www.jetbrains.com/help/toolbox-app/jetbrains-gateway-migrations-guide.html).

Gateway can connect to a Coder workspace with the Coder plugin for Gateway or through an SSH connection that you configure yourself.

<a id="how-to-use-the-plugin"></a>

## Connect with the Coder plugin

1. [Install Gateway](https://www.jetbrains.com/help/idea/jetbrains-gateway.html) and open it.
1. Under **Install More Providers**, find the Coder icon and select **Install**.
1. In the **Run the IDE Remotely** section, select **Connect to Coder**.

   ![Gateway Connect to Coder](../../../../images/gateway/plugin-connect-to-coder.png)

1. Enter your Coder deployment's [access URL](../../../../admin/setup/index.md#access-url) and select **Connect**.

   Gateway opens your Coder deployment's `cli-auth` page with a session token.

1. Copy the session token, paste it in the Gateway **Session Token** window, and select **OK**.
1. To create a workspace, select the <kbd>+</kbd> icon.

   Gateway opens the templates page of your Coder deployment in your browser.

1. To start a stopped workspace, select it in the list, then select the green arrow.
1. When the workspace status is **Running**, select **Select IDE and Project**.
1. Select the JetBrains IDE and the project directory, then select **Start IDE and connect**.

Gateway installs the IDE in the workspace under `~/.cache/JetBrains/RemoteDev/dist` and connects to it.

<a id="update-a-coder-plugin-version"></a>

## Update the Coder plugin

1. Select the gear icon at the bottom left of the Gateway home screen, then select **Settings**.
1. Under **Plugins**, open the **Marketplace** tab and enter `Coder`.
1. If a newer release of the plugin is available, select **Update**, then select **OK**.

<a id="configuring-the-gateway-plugin-to-use-internal-certificates"></a>

## Configure the Gateway plugin to use internal certificates

When you attempt to connect to a Coder deployment that uses internally signed certificates, you might receive the following error in Gateway:

```console
Failed to configure connection to https://coder.internal.enterprise/: PKIX path building failed: sun.security.provider.certpath.SunCertPathBuilderException: unable to find valid certification path to requested target
```

To resolve this issue, add Coder's certificate to the Java trust store present on your local machine as well as to the Coder plugin settings.

1. Add the certificate to the Java trust store:

   <div class="tabs">

   ### Linux

   ```txt
   <Gateway installation directory>/jbr/lib/security/cacerts
   ```

   Use the `keytool` utility that ships with Java:

   ```sh
   keytool -import -alias coder -file <certificate> -keystore /path/to/trust/store
   ```

   ### macOS

   ```txt
   <Gateway installation directory>/jbr/lib/security/cacerts
   /Library/Application Support/JetBrains/Toolbox/apps/JetBrainsGateway/ch-0/<app-id>/JetBrains Gateway.app/Contents/jbr/Contents/Home/lib/security/cacerts # Path for Toolbox installation
   ```

   Use the `keytool` included in the JetBrains Gateway installation:

   ```sh
   keytool -import -alias coder -file cacert.pem -keystore /Applications/JetBrains\ Gateway.app/Contents/jbr/Contents/Home/lib/security/cacerts
   ```

   ### Windows

   ```txt
   C:\Program Files (x86)\<Gateway installation directory>\jre\lib\security\cacerts\%USERPROFILE%\AppData\Local\JetBrains\Toolbox\bin\jre\lib\security\cacerts # Path for Toolbox installation
   ```

   Use the `keytool` included in the JetBrains Gateway installation:

   ```ps1
   & 'C:\Program Files\JetBrains\JetBrains Gateway <version>/jbr/bin/keytool.exe' 'C:\Program Files\JetBrains\JetBrains Gateway <version>/jre/lib/security/cacerts' -import -alias coder -file <cert>

   # command for Toolbox installation
   & '%USERPROFILE%\AppData\Local\JetBrains\Toolbox\apps\Gateway\ch-0\<VERSION>\jbr\bin\keytool.exe' '%USERPROFILE%\AppData\Local\JetBrains\Toolbox\bin\jre\lib\security\cacerts' -import -alias coder -file <cert>
   ```

   </div>

1. In JetBrains, go to **Settings** > **Tools** > **Coder**.

1. Paste the path to the certificate authority (CA) certificate in **CA Path**.

<a id="manually-configuring-a-jetbrains-gateway-connection"></a>

## Connect manually over SSH

Use these steps instead of the Coder plugin, which performs them for you.

1. [Install Gateway](https://www.jetbrains.com/help/idea/jetbrains-gateway.html).
1. [Configure SSH with the Coder CLI](../../ssh.md).
1. Open Gateway, and make sure **SSH** is selected under **Remote Development**.
1. Select **New Connection**.
1. In the dialog, select the gear icon to the right of **Connection**.
1. Select <kbd>+</kbd> to add a new SSH connection.
1. For **Host**, enter `<workspace name>.coder`.

   For a workspace with more than one agent, enter `<agent name>.<workspace name>.<owner>.coder` instead.

1. For **Port**, enter `22`.

   Coder ignores the port.

1. For **Username**, enter your workspace username.
1. For **Authentication Type**, select **OpenSSH config and authentication agent**.
1. Make sure **Parse config file ~/.ssh/config** is checked.

   Gateway discovers hosts by parsing `~/.ssh/config`.
   If your workspaces don't appear in the host list, run `coder config-ssh --no-wildcard` to write one `Host` entry for each workspace and its known agents instead of a wildcard block.

1. Select **Test Connection** to check the settings, then select **OK**.

   ![Gateway SSH Configuration](../../../../images/gateway/gateway-create-ssh-configuration.png)

1. Select the connection you added, then select **Check Connection and Continue**.
1. Select the JetBrains IDE and the project directory.

   If the directory doesn't exist yet, connect to the workspace over SSH to create it or check out your code.

1. Select **Download and Start IDE**.

Gateway installs the IDE in the workspace under `~/.cache/JetBrains/RemoteDev/dist` and connects to it.

<a id="using-an-existing-jetbrains-installation-in-the-workspace"></a>

## Use an existing JetBrains installation in the workspace

To make the IDE start faster on first connection, ask your template administrator to [pre-install the JetBrains IDE backend](../../../../templates/extending-templates/apps/jetbrains-preinstall.md) in your template.
