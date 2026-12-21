<!-- DO NOT EDIT | GENERATED CONTENT -->
# state pull

Pull a Terraform state file from a workspace.

## Usage

```console
coder state pull [flags] <workspace> [file]
```

## Description

```console
Requires permission to update the workspace's template and to connect to the workspace. Template admins who cannot connect can still push state with "coder state push --no-build". The connect requirement covers this download only: template code can still read the state during a build.
```

## Options

### -b, --build

|      |                  |
|------|------------------|
| Type | <code>int</code> |

Specify a workspace build to target by name. Defaults to latest.
