---
title: Web-based editors
description: Open web-based editors such as code-server, Jupyter, and RStudio from your workspace in the browser, with no local install.
---

Web-based editors run inside your workspace and open in a browser tab, so you don't install anything on your computer.
They're useful on locked-down networks, for data science, and for occasional contributors.
Your template decides which ones you see: each one appears as a button on the workspace page.
If an editor on this page is missing from your workspace, ask your template administrator to add it by following [Web IDEs in templates](../../../../templates/extending-templates/apps/web-ides.md).

![Row of IDEs](../../../../images/ide-row.png)

## Choose an editor

<a id="code-server"></a>
<a id="vs-code-web"></a>
<a id="jupyter"></a>
<a id="jupyter-notebook"></a>
<a id="jupyterlab"></a>
<a id="rstudio"></a>
<a id="airflow"></a>
<a id="file-browser"></a>

<div class="cards">

- [code-server](./code-server.md): Access your Coder workspace in the browser with code-server, the VS Code experience over the web.
- [VS Code Web](./vscode-web.md): Open VS Code Web, the browser version of VS Code that Microsoft provides, from your Coder workspace.
- [Jupyter](./jupyter.md): Open Jupyter Notebook or JupyterLab from your Coder workspace in the browser.
- [RStudio](./rstudio.md): Open RStudio Server from your Coder workspace to write and run R code in the browser.
- [Airflow](./airflow.md): Open the Apache Airflow web interface from your Coder workspace to build and monitor data pipelines.
- [File Browser](./file-browser.md): Upload, download, and view files in your Coder workspace from the browser with File Browser.

</div>

<a id="ssh-fallback"></a>

## Open a web editor through port forwarding

To open a web editor on `localhost` instead, forward its port with [`coder port-forward`](../../../../reference/cli/port-forward.md) or [SSH](../../ssh.md).
Some web editors don't support a URL base path, so port forwarding is the only way to open them.
For the steps, refer to [Ports and port forwarding](../../port-forwarding.md).
