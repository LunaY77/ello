<#
.SYNOPSIS
    Idempotently configure Windows Defender Firewall inbound rules to allow Tailscale traffic to Ello Control Plane.

.DESCRIPTION
    Creates (or updates) inbound TCP firewall rules permitting connections strictly from Tailscale IPv4 CGNAT
    (100.64.0.0/10) and Tailscale IPv6 ULA (fd7a:115c:a1e0::/48) to the configured local Ello port (default 18421).
    Public Internet sources remain blocked. Run from an elevated PowerShell prompt (Administrator).

.PARAMETER Port
    Local TCP port that `ello-server serve` listens on. Defaults to 18421.

.PARAMETER RuleNamePrefix
    Prefix used for Windows Firewall rule names. Defaults to "Ello-ControlPlane-Tailscale".

.PARAMETER Remove
    When specified, removes the Ello Tailscale firewall rules instead of creating/updating them.

.EXAMPLE
    .\allow-tailscale-firewall.ps1

.EXAMPLE
    .\allow-tailscale-firewall.ps1 -Port 18421

.EXAMPLE
    .\allow-tailscale-firewall.ps1 -Remove
#>
[CmdletBinding(SupportsShouldProcess = $true)]
param(
    [Parameter()]
    [ValidateRange(1, 65535)]
    [int]$Port = 18421,

    [Parameter()]
    [ValidateNotNullOrEmpty()]
    [ValidatePattern('^[A-Za-z0-9._-]+$')]
    [string]$RuleNamePrefix = "Ello-ControlPlane-Tailscale",

    [Parameter()]
    [switch]$Remove
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

function Test-IsAdministrator {
    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = New-Object Security.Principal.WindowsPrincipal($identity)
    return $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
}

if (-not $WhatIfPreference -and -not (Test-IsAdministrator)) {
    Write-Error "This script requires an elevated PowerShell session (Run as Administrator)."
    exit 1
}

$rules = @(
    @{
        Name          = "$RuleNamePrefix-IPv4-$Port"
        DisplayName   = "Ello Control Plane (Tailscale IPv4 TCP $Port)"
        Description   = "Allow inbound TCP $Port strictly from Tailscale IPv4 CGNAT (100.64.0.0/10) to ello-server."
        RemoteAddress = @("100.64.0.0/10")
    },
    @{
        Name          = "$RuleNamePrefix-IPv6-$Port"
        DisplayName   = "Ello Control Plane (Tailscale IPv6 TCP $Port)"
        Description   = "Allow inbound TCP $Port strictly from Tailscale IPv6 ULA (fd7a:115c:a1e0::/48) to ello-server."
        RemoteAddress = @("fd7a:115c:a1e0::/48")
    }
)

if ($Remove) {
    foreach ($rule in $rules) {
        $existing = Get-NetFirewallRule -Name $rule.Name -ErrorAction SilentlyContinue
        if ($null -ne $existing) {
            Remove-NetFirewallRule -Name $rule.Name -WhatIf:$WhatIfPreference
            Write-Host "[REMOVED] $($rule.DisplayName)"
        }
        else {
            Write-Host "[SKIP] Rule not found: $($rule.Name)"
        }
    }
    exit 0
}

foreach ($rule in $rules) {
    $existing = Get-NetFirewallRule -Name $rule.Name -ErrorAction SilentlyContinue
    if ($null -ne $existing) {
        Set-NetFirewallRule `
            -Name $rule.Name `
            -NewDisplayName $rule.DisplayName `
            -Description $rule.Description `
            -Direction Inbound `
            -Action Allow `
            -Enabled True `
            -Profile Any `
            -Protocol TCP `
            -LocalPort $Port `
            -RemoteAddress $rule.RemoteAddress `
            -WhatIf:$WhatIfPreference | Out-Null
        Write-Host "[UPDATED] $($rule.DisplayName) <- $($rule.RemoteAddress -join ', ')"
    }
    else {
        New-NetFirewallRule `
            -Name $rule.Name `
            -DisplayName $rule.DisplayName `
            -Description $rule.Description `
            -Direction Inbound `
            -Action Allow `
            -Enabled True `
            -Profile Any `
            -Protocol TCP `
            -LocalPort $Port `
            -RemoteAddress $rule.RemoteAddress `
            -WhatIf:$WhatIfPreference | Out-Null
        Write-Host "[CREATED] $($rule.DisplayName) <- $($rule.RemoteAddress -join ', ')"
    }
}
