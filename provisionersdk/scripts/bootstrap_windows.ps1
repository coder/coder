$BOOTSTRAP_LOG_SOURCE_ID = "${BOOTSTRAP_LOG_SOURCE_ID}"
$script:BootstrapLogs = @()
$BASE_URL = "${ACCESS_URL}".TrimEnd("/")

function Write-BootstrapError {
	param([string]$Message)
	Write-Error $Message -ErrorAction Continue
	$script:BootstrapLogs += @{
		level  = "error"
		output = $Message
	}
}

function Send-BootstrapLogs {
	if ("${AUTH_TYPE}" -ne "token" -or [string]::IsNullOrEmpty($env:CODER_AGENT_TOKEN) -or $script:BootstrapLogs.Count -eq 0) {
		return
	}

	$logsUrl = "${BASE_URL}/api/v2/workspaceagents/me/logs"
	$body = @{
		log_source_id = $BOOTSTRAP_LOG_SOURCE_ID
		logs          = @($script:BootstrapLogs)
	} | ConvertTo-Json -Compress -Depth 4

	$headers = @{
		"Coder-Session-Token" = $env:CODER_AGENT_TOKEN
		"Content-Type"        = "application/json"
	}

	for ($attempt = 1; $attempt -le 12; $attempt++) {
		try {
			Invoke-RestMethod -Uri $logsUrl -Method Post -Headers $headers -Body $body -TimeoutSec 10 -ErrorAction Stop | Out-Null
			$script:BootstrapLogs = @()
			return
		} catch {
			$statusCode = 0
			if ($_.Exception.Response) {
				$statusCode = [int]$_.Exception.Response.StatusCode
			}
			if ($statusCode -in @(400, 403, 404, 413)) {
				return
			}
			if ($attempt -lt 12) {
				Start-Sleep -Seconds 5
			}
		}
	}
}

# Sleep for a while in case the underlying provider deletes the resource on error.
trap {
	if ($script:BootstrapLogs.Count -eq 0) {
		$script:BootstrapLogs += @{
			level  = "error"
			output = "Agent bootstrap script failed: $_"
		}
	}
	Write-Error "=== Agent script exited with non-zero code. Sleeping 24h to preserve logs..." -ErrorAction Continue
	Send-BootstrapLogs
	Start-Sleep -Seconds 86400
}

# Attempt to download the coder agent.
# This could fail for a number of reasons, many of which are likely transient.
# So just keep trying!
$reportedDownloadErr = $false
while ($true) {
	try {
		$ProgressPreference = "SilentlyContinue"
		# On Windows, VS Code Remote requires a parent process of the
		# executing shell to be named "sshd", otherwise it fails. See:
		# https://github.com/microsoft/vscode-remote-release/issues/5699
		$BINARY_URL = "${BASE_URL}/bin/coder-windows-${ARCH}.exe"
		Write-Output "$(Get-Date) Fetching coder agent from ${BINARY_URL}"
		Invoke-WebRequest -Uri "${BINARY_URL}" -OutFile $env:TEMP\sshd.exe
		break
	} catch {
		$errMsg = $_.Exception.Message
		Write-Output "$(Get-Date) error: unhandled exception fetching coder agent:"
		Write-Output $_
		if ($errMsg -match "remote name could not be resolved|No such host") {
			Write-Output "Hint: DNS resolution failed for ${BINARY_URL}. Verify DNS settings inside the workspace and ensure the Coder access URL resolves from this network."
		} elseif ($errMsg -match "SSL|TLS|trust relationship") {
			Write-Output "Hint: TLS handshake or certificate verification failed for ${BINARY_URL}. Ensure any custom Coder server CA certificate is trusted inside the workspace."
		} elseif ($errMsg -match "Unable to connect|actively refused|timed out") {
			Write-Output "Hint: Could not connect to ${BINARY_URL}. Check firewall rules, routing, and CODER_ACCESS_URL."
		} elseif (-not $reportedDownloadErr -and $_.Exception.Response) {
			$statusCode = [int]$_.Exception.Response.StatusCode
			if ($statusCode -ge 400) {
				Write-BootstrapError "ERROR [CODER_BOOTSTRAP_DOWNLOAD_HTTP_ERROR]: Server returned HTTP ${statusCode} downloading ${BINARY_URL}. Verify that windows/${ARCH} is supported (https://coder.com/docs/reference/api/initscript) and check reverse proxy configuration."
				Send-BootstrapLogs
				$reportedDownloadErr = $true
			}
		}
		Write-Output "$(Get-Date) trying again in 30 seconds..."
		Start-Sleep -Seconds 30
	}
}

# Check if running in a Windows container
if (-not (Get-Command 'Set-MpPreference' -ErrorAction SilentlyContinue)) {
    Write-Output "$(Get-Date) Set-MpPreference not available, skipping..."
} else {
    Set-MpPreference -DisableRealtimeMonitoring $true -ExclusionPath $env:TEMP\sshd.exe
}

$env:CODER_AGENT_AUTH = "${AUTH_TYPE}"
$env:CODER_AGENT_URL = "${ACCESS_URL}"

$output = ""
try {
	$psi = [System.Diagnostics.ProcessStartInfo]::new("$env:TEMP\sshd.exe", '--version')
	$psi.UseShellExecute = $false
	$psi.RedirectStandardOutput = $true
	$psi.RedirectStandardError = $true
	$p = [System.Diagnostics.Process]::Start($psi)
	$output = $p.StandardOutput.ReadToEnd()
	$p.WaitForExit()
} catch {
	$nativeErr = $null
	if ($_.Exception.InnerException -and $null -ne $_.Exception.InnerException.NativeErrorCode) {
		$nativeErr = [int]$_.Exception.InnerException.NativeErrorCode
	} elseif ($null -ne $_.Exception.NativeErrorCode) {
		$nativeErr = [int]$_.Exception.NativeErrorCode
	}
	$hostArch = $env:PROCESSOR_ARCHITECTURE
	if ($nativeErr -in @(193, 216)) {
		Write-BootstrapError "ERROR [CODER_BOOTSTRAP_ARCH_MISMATCH]: Failed to execute downloaded agent binary (Win32 error ${nativeErr}): OS or CPU architecture mismatch (configured windows/${ARCH}, host PROCESSOR_ARCHITECTURE=${hostArch}): $($_.Exception.Message). Verify os and arch on the coder_agent resource in your template (supported platforms: https://coder.com/docs/reference/api/initscript)."
	} elseif ($nativeErr -in @(5, 1260)) {
		Write-BootstrapError "ERROR [CODER_BOOTSTRAP_EXEC_BLOCKED]: Execution of downloaded agent binary was blocked (Win32 error ${nativeErr}): $($_.Exception.Message). Check antivirus, AppLocker, or directory permissions."
	} else {
		Write-BootstrapError "ERROR: Failed to execute downloaded agent binary: $($_.Exception.Message)."
	}
	Throw "failed to execute agent binary"
}

$firstLine = ($output -split "\r?\n" | Where-Object { $_ -ne "" } | Select-Object -First 1)
if ($null -eq $firstLine) {
	$firstLine = ""
} elseif ($firstLine.Length -gt 256) {
	$firstLine = $firstLine.Substring(0, 256)
}
$output = $firstLine

if ($output -notlike "*Coder*") {
  Write-Output "$env:TEMP\sshd.exe --version output: `"$output`""
  Write-BootstrapError "ERROR: Downloaded agent binary returned unexpected version output [CODER_BOOTSTRAP_INVALID_BINARY]: `"$output`". Verify that ${BINARY_URL} points directly to the Coder server and is not intercepted by a proxy."
  Throw "unexpected binary"
}

# Check if we're running inside a Windows container!
$inContainer = $false
if ((Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control' -Name 'ContainerType' -ErrorAction SilentlyContinue) -ne $null) {
    $inContainer = $true
}
if ($inContainer) {
    # If we're in a container, run in a the foreground!
    Start-Process -FilePath $env:TEMP\sshd.exe -ArgumentList "agent" -Wait -NoNewWindow
} else {
    Start-Process -FilePath $env:TEMP\sshd.exe -ArgumentList "agent" -PassThru
}
