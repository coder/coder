---
title: Coder Desktop
description: Configure Coder Desktop on managed devices with mobile device management (MDM) or group policy.
---

Organizations that manage Coder Desktop installs can configure the app with mobile device management (MDM) or group policy.
For how developers install and use Coder Desktop, refer to [Coder Desktop](../../workspaces/workspace-access/desktop/index.md).

## Disable automatic updates

Turn off the built-in updater to manage updates through your own software distribution system.

<div class="tabs">

### macOS

Set the `disableUpdater` preference to `true` with the `defaults` command:

```sh
defaults write com.coder.Coder-Desktop disableUpdater -bool true
```

To enforce this setting across managed devices, deploy an MDM configuration profile that sets this preference.

### Windows

Set the `Updater:Enable` registry value to `0` under `HKEY_LOCAL_MACHINE\SOFTWARE\Coder Desktop\App`:

```ps1
New-Item -Path "HKLM:\SOFTWARE\Coder Desktop\App" -Force
New-ItemProperty -Path "HKLM:\SOFTWARE\Coder Desktop\App" -Name "Updater:Enable" -Value 0 -PropertyType DWord -Force
```

To lock users to a specific update channel, such as `stable`, set the `Updater:ForcedChannel` string value.

> [!NOTE]
> For security, you can only configure updater settings at the machine level (`HKLM`), not per user (`HKCU`).

</div>
