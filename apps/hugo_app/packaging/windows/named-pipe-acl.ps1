# HUGO Windows named-pipe ACL enforcement and verification helper (PKG-WINDOWS).
# Enforces owner-only protected DACL matching internal/bot/app/ipc/ipc_windows.go:
#   Pipe: \\.\pipe\hugod
#   SDDL: D:P(A;;GA;;;OW)(A;;GA;;;SY)(A;;GA;;;BA)
#     - OW: Owner Rights (Generic All)
#     - SY: Local System (Generic All)
#     - BA: Builtin Administrators (Generic All)
#     - Protected DACL (P): blocks inherited ACEs; Everyone (WD), Anonymous (AN),
#       Authenticated Users (AU), and Network (NU) are never granted access.
param(
    [string]$PipeName = '\\.\pipe\hugod',
    [string]$ExpectedSddl = 'D:P(A;;GA;;;OW)(A;;GA;;;SY)(A;;GA;;;BA)',
    [switch]$Check,
    [switch]$DryRun
)

$ErrorActionPreference = 'Stop'

$ForbiddenPrincipals = @('WD', 'AN', 'AU', 'NU', 'BG', 'IU')

function Assert-SddlPolicy {
    param(
        [Parameter(Mandatory = $true)][string]$Sddl
    )
    if (-not $Sddl.StartsWith('D:P')) {
        throw "Named-pipe DACL must be protected (D:P), got: $Sddl"
    }
    foreach ($sid in $ForbiddenPrincipals) {
        if ($Sddl -match "\((?:A|OA);[^)]*;;;${sid}\)") {
            throw "Named-pipe DACL grants forbidden principal '$sid': $Sddl"
        }
    }
    foreach ($required in @('OW', 'SY', 'BA')) {
        if ($Sddl -notmatch "\(A;;GA;;;${required}\)") {
            throw "Named-pipe DACL missing required principal '$required': $Sddl"
        }
    }
}

Assert-SddlPolicy -Sddl $ExpectedSddl

if ($DryRun) {
    Write-Output "named_pipe=$PipeName"
    Write-Output "sddl=$ExpectedSddl"
    Write-Output "acl_status=OK_DRY_RUN"
    exit 0
}

if ($Check) {
    if (-not (Test-Path -LiteralPath $PipeName)) {
        throw "Named pipe not found: $PipeName"
    }
    $acl = Get-Acl -LiteralPath $PipeName
    $actualSddl = $acl.GetSecurityDescriptorSddlForm('Access')
    Assert-SddlPolicy -Sddl $actualSddl
    Write-Output "named_pipe=$PipeName"
    Write-Output "sddl=$actualSddl"
    Write-Output "acl_status=OK"
    exit 0
}

# Configure install-time ACL policy metadata for hugod startup verification.
$configDir = Join-Path $env:ProgramData 'HUGO'
if (-not (Test-Path -LiteralPath $configDir)) {
    New-Item -ItemType Directory -Path $configDir -Force | Out-Null
}
$policyFile = Join-Path $configDir 'named-pipe-acl.json'
$payload = @{
    pipeName = $PipeName
    sddl     = $ExpectedSddl
} | ConvertTo-Json -Depth 2
Set-Content -LiteralPath $policyFile -Value $payload -Encoding UTF8
Write-Output "named_pipe=$PipeName"
Write-Output "sddl=$ExpectedSddl"
Write-Output "policy_file=$policyFile"
Write-Output "acl_status=CONFIGURED"
