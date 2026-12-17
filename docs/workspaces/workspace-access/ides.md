---
title: IDEs
description: Pick a code editor to connect to your Coder workspace, from a desktop app on your computer or an editor in your browser.
---

You can write code in your workspace from the editor you already use.
Your code, tools, and compute stay in the workspace, and the editor opens files and runs commands there.
Desktop editors run on your computer and connect to the workspace over [SSH](./ssh.md), either through a Coder extension that sets up the connection for you or through the SSH configuration that the Coder CLI writes.
Web-based editors run inside the workspace and open in a browser tab, so you don't install anything.

| Editor                                                   | Type                                                                             | Page                                            |
|----------------------------------------------------------|----------------------------------------------------------------------------------|-------------------------------------------------|
| VS Code, Grok Build, Devin Desktop, Antigravity          | Desktop app with the Coder extension                                             | [VS Code-based editors](./ides/vscode-based.md) |
| code-server, VS Code Web, Jupyter, RStudio, File Browser | Browser                                                                          | [Web-based editors](./ides/web-ides.md)         |
| IntelliJ IDEA, PyCharm, GoLand, and other JetBrains IDEs | Desktop app with the Coder provider for JetBrains Toolbox                        | [JetBrains IDEs](./ides/jetbrains/index.md)     |
| Zed                                                      | Desktop app over SSH                                                             | [Zed](./ides/zed.md)                            |
| Emacs                                                    | Desktop app over SSH, with TRAMP (Transparent Remote Access, Multiple Protocols) | [Emacs TRAMP](./ides/emacs-tramp.md)            |

<children></children>
