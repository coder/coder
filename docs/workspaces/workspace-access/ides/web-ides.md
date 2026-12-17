---
title: Web-based editors
description: Open web-based editors such as code-server, Jupyter, and RStudio from your workspace in the browser, with no local install.
---

Web-based editors run inside your workspace and open in a browser tab, so you don't install anything on your computer.
They're useful on locked-down networks, for data science, and for occasional contributors.
Your template decides which ones you see: each one appears as a button on the workspace page.
If an editor on this page is missing from your workspace, ask your template administrator to add it by following [Web IDEs in templates](../../../templates/extending-templates/web-ides.md).

![Row of IDEs](../../../images/ide-row.png)

## code-server

[code-server](https://github.com/coder/code-server) is the Coder-supported way to run VS Code in the browser.
For how it differs from VS Code Web, refer to [code-server](./web-ides/code-server.md).

## VS Code Web

VS Code Web is Microsoft's official product for using VS Code in the browser.
A template administrator can add it by following [VS Code Web](../../../templates/extending-templates/web-ides.md#vs-code-web).

![VS Code Web in Coder](../../../images/vscode-web.gif)

## Jupyter Notebook

Jupyter Notebook is a web-based interactive computing platform.
A template administrator can add it by following [Jupyter Notebook](../../../templates/extending-templates/web-ides.md#jupyter-notebook).

![Jupyter Notebook in Coder](../../../images/jupyter-notebook.png)

## JupyterLab

JupyterLab is a web-based environment for notebooks, code, and data.
A template administrator can add it by following [JupyterLab](../../../templates/extending-templates/web-ides.md#jupyterlab).

![JupyterLab in Coder](../../../images/jupyter.png)

## RStudio

RStudio is an IDE for the R programming language.
A template administrator can add it by following [RStudio](../../../templates/extending-templates/web-ides.md#rstudio).

![RStudio in Coder](../../../images/rstudio-port-forward.png)

## Airflow

Apache Airflow is an open-source workflow management platform for data engineering pipelines.
A template administrator can add it by following [Airflow](../../../templates/extending-templates/web-ides.md#airflow).

![Airflow in Coder](../../../images/airflow-port-forward.png)

## File browser

File Browser is a web-based file manager that you can use to upload, download, and view files in your workspace.
A template administrator can add it by following [File Browser](../../../templates/extending-templates/web-ides.md#file-browser).

![File Browser](../../../images/file-browser.png)

<a id="ssh-fallback"></a>

## Open a web editor through port forwarding

To open a web editor on `localhost` instead, forward its port with [`coder port-forward`](../../../reference/cli/port-forward.md) or [SSH](../ssh.md).
Some web editors don't support a URL base path, so port forwarding is the only way to open them.
For the steps, refer to [Ports and port forwarding](../port-forwarding.md).
