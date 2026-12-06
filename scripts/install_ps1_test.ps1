<#
.SYNOPSIS
Tests for install.ps1. Runs in Windows PowerShell 5.1 and PowerShell 7 or newer.

.DESCRIPTION
Without a switch: parse checks, then the offline end-to-end tests against a
fixture release that the test generates.

  -Lint   Run PSScriptAnalyzer with PSScriptAnalyzerSettings.psd1. With
          -InstallAnalyzer the pinned PSScriptAnalyzer version is installed
          for the current user when it is missing.
  -Live   Run the real installer, without any shim, against https://usetrace.si.
          It must either install the latest release or stop with "Windows
          builds are not published for this version yet".

The offline tests serve the fixture through a transport shim: a function named
Invoke-WebRequest shadows the cmdlet for the installer, the way
install_snapshot_test.sh puts a fake curl first on PATH. install.ps1 has no
test switch and no file or plain-HTTP bypass. The shim records a violation
when a request is not HTTPS, goes to an unexpected host, leaves automatic
redirects on or allows a protocol older than TLS 1.2.

The installer only runs on Windows. On other systems the tests set the two
Windows environment variables it reads (OS and PROCESSOR_ARCHITECTURE).
#>
[CmdletBinding()]
param(
    [switch]$Lint,
    [switch]$InstallAnalyzer,
    [switch]$Live
)

Set-StrictMode -Version 2.0
$ErrorActionPreference = 'Stop'

$script:Installer = Join-Path $PSScriptRoot 'install.ps1'
$script:OnWindows = [System.Environment]::OSVersion.Platform -eq [System.PlatformID]::Win32NT
$script:Unpublished = 'Windows builds are not published for this version yet'

if ($Lint) {
    $analyzer = '1.25.0'
    $present = @(Get-Module -ListAvailable -Name PSScriptAnalyzer | Where-Object { "$($_.Version)" -eq $analyzer })
    if ($present.Count -eq 0) {
        if (-not $InstallAnalyzer) {
            Write-Output "PSScriptAnalyzer $analyzer is not installed. Add -InstallAnalyzer, or run: Install-Module PSScriptAnalyzer -RequiredVersion $analyzer -Scope CurrentUser"
            exit 2
        }
        Install-Module -Name PSScriptAnalyzer -RequiredVersion $analyzer -Scope CurrentUser -Force
    }
    Import-Module PSScriptAnalyzer -RequiredVersion $analyzer
    $settings = Join-Path $PSScriptRoot 'PSScriptAnalyzerSettings.psd1'
    $findings = @()
    foreach ($file in @($script:Installer, $PSCommandPath)) {
        $findings += @(Invoke-ScriptAnalyzer -Path $file -Settings $settings)
    }
    foreach ($finding in $findings) {
        Write-Output ('{0}:{1}: {2} {3}: {4}' -f $finding.ScriptName, $finding.Line, $finding.Severity, $finding.RuleName, $finding.Message)
    }
    Write-Output ('PSScriptAnalyzer {0}: {1} finding(s)' -f (Get-Module PSScriptAnalyzer).Version, $findings.Count)
    if ($findings.Count -gt 0) { exit 1 }
    exit 0
}

if ($Live) {
    $directory = Join-Path ([System.IO.Path]::GetTempPath()) ('trace-live-' + [System.IO.Path]::GetRandomFileName())
    $restore = @{}
    foreach ($name in @('OS', 'PROCESSOR_ARCHITECTURE', 'TRACE_VERSION', 'TRACE_INSTALL_DIR', 'TRACE_REQUIRE_COMPANIONS', 'TRACE_RELEASE_BASE_URL')) {
        $restore[$name] = [System.Environment]::GetEnvironmentVariable($name)
    }
    $code = 0
    try {
        foreach ($name in @('TRACE_VERSION', 'TRACE_INSTALL_DIR', 'TRACE_REQUIRE_COMPANIONS', 'TRACE_RELEASE_BASE_URL')) {
            [System.Environment]::SetEnvironmentVariable($name, $null)
        }
        if (-not $script:OnWindows) {
            [System.Environment]::SetEnvironmentVariable('OS', 'Windows_NT')
            [System.Environment]::SetEnvironmentVariable('PROCESSOR_ARCHITECTURE', 'AMD64')
        }
        $failure = $null
        try {
            & $script:Installer -InstallDir $directory
        }
        catch {
            $failure = [string]$_.Exception.Message
        }
        if ($null -eq $failure) {
            foreach ($name in @('trace.exe', 'trc.exe', 'trace-brain.exe', 'trace-graph.exe')) {
                if (-not (Test-Path -LiteralPath (Join-Path $directory $name) -PathType Leaf)) {
                    Write-Output "FAIL live: $name was not installed"
                    $code = 1
                }
            }
            if ($script:OnWindows -and ($code -eq 0)) {
                $reported = & (Join-Path $directory 'trace.exe') version
                if (($LASTEXITCODE -ne 0) -or ("$reported" -notmatch '^trace ')) {
                    Write-Output "FAIL live: trace.exe version printed '$reported' (exit $LASTEXITCODE)"
                    $code = 1
                }
                else {
                    Write-Output "ok   live: installed and ran: $reported"
                }
            }
            elseif ($code -eq 0) {
                Write-Output 'ok   live: installed (the Windows executables are not run on this system)'
            }
        }
        elseif ($failure.Contains($script:Unpublished)) {
            Write-Output "ok   live: the real transport reached the release and reported: $failure"
        }
        else {
            Write-Output "FAIL live: $failure"
            $code = 1
        }
    }
    finally {
        foreach ($name in $restore.Keys) { [System.Environment]::SetEnvironmentVariable($name, $restore[$name]) }
        Remove-Item -LiteralPath $directory -Recurse -Force -ErrorAction SilentlyContinue
    }
    exit $code
}

Add-Type -AssemblyName System.IO.Compression
Add-Type -AssemblyName System.IO.Compression.FileSystem

# What Windows PowerShell raises for an HTTP error: an exception that carries the response.
class FixtureHttpException : System.Exception {
    [object]$Response
    FixtureHttpException([string]$message, [int]$status) : base($message) {
        $this.Response = [pscustomobject]@{ StatusCode = $status }
    }
}

# The shims run while install.ps1 is the running script file, where $script:
# names the installer's own scope. A static member is visible from everywhere.
class Fixture {
    static [hashtable]$Shim
}

$script:Passed = 0
$script:Failed = 0
$script:Sandbox = $null
$script:Shim = $null
$script:RealTemp = [System.IO.Path]::GetTempPath()
$script:Edition = 'Desktop'
if ($PSVersionTable.PSVersion.Major -ge 6) { $script:Edition = 'Core' }
$script:Text = [System.IO.File]::ReadAllText($script:Installer)
# The last line of install.ps1: the only statement outside Install-Trace.
$script:Call = '$(try { Install-Trace @args } catch { throw })'

function Assert-That {
    param([bool]$Condition, [string]$Message)
    if (-not $Condition) { throw "assertion failed: $Message" }
}

function Initialize-Sandbox {
    $root = Join-Path $script:RealTemp ('trace-ps1-test-' + [System.IO.Path]::GetRandomFileName())
    $script:Sandbox = @{
        Root    = $root
        Release = Join-Path $root 'release'
        Temp    = Join-Path $root 'tmp'
        Bin     = Join-Path $root 'bin with spaces'
    }
    [void][System.IO.Directory]::CreateDirectory($script:Sandbox.Release)
    [void][System.IO.Directory]::CreateDirectory($script:Sandbox.Temp)
    $script:Shim = @{
        Root       = $script:Sandbox.Release
        Hosts      = @('usetrace.si')
        Contract   = $script:Edition
        Requests   = New-Object System.Collections.ArrayList
        OutFiles   = New-Object System.Collections.ArrayList
        Violations = New-Object System.Collections.ArrayList
        Sleeps     = New-Object System.Collections.ArrayList
        Script     = @{}
        FailMoveTo = ''
    }
    [Fixture]::Shim = $script:Shim
}

function Invoke-Test {
    param([string]$Name, [scriptblock]$Body)
    Initialize-Sandbox
    try {
        & $Body
        Assert-That ($script:Shim.Violations.Count -eq 0) ("transport rules were broken: " + ($script:Shim.Violations -join '; '))
        $script:Passed++
        Write-Output "ok   $Name"
    }
    catch {
        $script:Failed++
        Write-Output "FAIL ${Name}: $($_.Exception.Message)"
        Write-Output "     $($_.ScriptStackTrace -replace "`r?`n", "`n     ")"
    }
    finally {
        Remove-Item -LiteralPath $script:Sandbox.Root -Recurse -Force -ErrorAction SilentlyContinue
    }
}

function Get-Payload {
    param([string]$Name, [string]$Version)
    return [System.Text.Encoding]::ASCII.GetBytes("MZ fixture $Name $Version`n")
}

function Get-BundleEntry {
    param([string]$Version, [string[]]$Names = @('trace.exe', 'trace-brain.exe', 'trace-graph.exe'))
    $entries = [ordered]@{}
    foreach ($name in $Names) { $entries[$name] = Get-Payload -Name $name -Version $Version }
    return $entries
}

# Writes trace_<version>_windows_<arch>.zip into the fixture release and adds
# its line to checksums.txt. $Checksum: real, wrong, none or twice.
function Add-Release {
    param(
        [string]$Version = '0.0.1',
        [string]$Arch = 'amd64',
        [System.Collections.IDictionary]$Entries,
        [string]$Checksum = 'real',
        [switch]$WithoutArchive
    )
    if ($null -eq $Entries) { $Entries = Get-BundleEntry -Version $Version }
    $name = "trace_${Version}_windows_${Arch}.zip"
    $path = Join-Path $script:Sandbox.Release $name
    if (Test-Path -LiteralPath $path) { Remove-Item -LiteralPath $path -Force }
    $zip = [System.IO.Compression.ZipFile]::Open($path, [System.IO.Compression.ZipArchiveMode]::Create)
    try {
        foreach ($entryName in $Entries.Keys) {
            $stream = $zip.CreateEntry($entryName).Open()
            try {
                $bytes = [byte[]]$Entries[$entryName]
                $stream.Write($bytes, 0, $bytes.Length)
            }
            finally {
                $stream.Dispose()
            }
        }
    }
    finally {
        $zip.Dispose()
    }
    $sum = (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($Checksum -eq 'wrong') { $sum = 'a' * 64 }
    $lines = @()
    if ($Checksum -ne 'none') { $lines += "$sum  $name" }
    if ($Checksum -eq 'twice') { $lines += "$sum  $name" }
    # A real checksums.txt also lists the macOS and Linux archives.
    $lines += ('b' * 64) + "  trace_${Version}_linux_amd64.tar.gz"
    [System.IO.File]::AppendAllText((Join-Path $script:Sandbox.Release 'checksums.txt'), (($lines -join "`n") + "`n"))
    if ($WithoutArchive) { Remove-Item -LiteralPath $path -Force }
}

function Add-Manifest {
    param([string]$Content = '{ "version": "0.0.1", "origin": "https://usetrace.si" }')
    [System.IO.File]::WriteAllText((Join-Path $script:Sandbox.Release 'stack.json'), $Content)
}

function Add-Existing {
    param([string[]]$Names = @('trace.exe', 'trc.exe', 'trace-brain.exe', 'trace-graph.exe'))
    [void][System.IO.Directory]::CreateDirectory($script:Sandbox.Bin)
    foreach ($name in $Names) {
        # Remove first: an installed trc.exe can be a hard link to trace.exe.
        $path = Join-Path $script:Sandbox.Bin $name
        if (Test-Path -LiteralPath $path) { Remove-Item -LiteralPath $path -Force }
        [System.IO.File]::WriteAllText($path, "existing $name")
    }
}

function Assert-Existing {
    param([string[]]$Names = @('trace.exe', 'trc.exe', 'trace-brain.exe', 'trace-graph.exe'))
    foreach ($name in $Names) {
        $path = Join-Path $script:Sandbox.Bin $name
        Assert-That (Test-Path -LiteralPath $path -PathType Leaf) "$name is missing after a failed install"
        Assert-That ([System.IO.File]::ReadAllText($path) -ceq "existing $name") "$name was changed by a failed install"
    }
}

function Assert-Installed {
    param(
        [string]$Version = '0.0.1',
        [string]$Directory = $script:Sandbox.Bin,
        [string[]]$Names = @('trace.exe', 'trc.exe', 'trace-brain.exe', 'trace-graph.exe')
    )
    foreach ($name in $Names) {
        $source = $name
        if ($name -eq 'trc.exe') { $source = 'trace.exe' }
        $path = Join-Path $Directory $name
        Assert-That (Test-Path -LiteralPath $path -PathType Leaf) "$name was not installed"
        $expected = [System.Convert]::ToBase64String((Get-Payload -Name $source -Version $Version))
        $actual = [System.Convert]::ToBase64String([System.IO.File]::ReadAllBytes($path))
        Assert-That ($actual -ceq $expected) "$name does not hold the $Version payload"
    }
}

# Nothing may be left behind: no staging directory next to the binaries and
# nothing in the temporary directory.
function Assert-Clean {
    param([string]$Directory = $script:Sandbox.Bin)
    if (Test-Path -LiteralPath $Directory) {
        $stray = @(Get-ChildItem -LiteralPath $Directory -Force | Where-Object { $_.Name -like '.trace-*' })
        Assert-That ($stray.Count -eq 0) ("left behind next to the binaries: " + (($stray | ForEach-Object { $_.Name }) -join ', '))
    }
    $work = @(Get-ChildItem -LiteralPath $script:Sandbox.Temp -Force)
    Assert-That ($work.Count -eq 0) ("left behind in the temporary directory: " + (($work | ForEach-Object { $_.Name }) -join ', '))
    foreach ($file in $script:Shim.OutFiles) {
        Assert-That ($file.StartsWith($script:Sandbox.Temp, [System.StringComparison]::OrdinalIgnoreCase)) "download written outside the temporary directory: $file"
    }
}

function Get-RequestCount {
    param([string]$Leaf)
    return @($script:Shim.Requests | Where-Object { $_.EndsWith("/$Leaf", [System.StringComparison]::Ordinal) }).Count
}

function Add-Reply {
    param([string]$Leaf, [hashtable[]]$Replies)
    $script:Shim.Script[$Leaf] = New-Object System.Collections.ArrayList
    foreach ($reply in $Replies) { [void]$script:Shim.Script[$Leaf].Add($reply) }
}

function Get-ShimHeader {
    param([hashtable]$Values)
    if ([Fixture]::Shim.Contract -eq 'Desktop') {
        $headers = New-Object 'System.Collections.Generic.Dictionary[string,string]' ([System.StringComparer]::OrdinalIgnoreCase)
        foreach ($key in $Values.Keys) { $headers[$key] = [string]$Values[$key] }
        return $headers
    }
    $headers = New-Object 'System.Collections.Generic.Dictionary[string,System.Collections.Generic.IEnumerable[string]]' ([System.StringComparer]::OrdinalIgnoreCase)
    foreach ($key in $Values.Keys) { $headers[$key] = [string[]]@([string]$Values[$key]) }
    return $headers
}

# The transport shim. It answers from the fixture release by file name, after
# any scripted replies for that name. It mirrors how the real cmdlet reports:
# with redirects off a 3xx comes back as a response plus a non-terminating
# error; PowerShell 7 returns HTTP errors as responses when -SkipHttpErrorCheck
# is set; Windows PowerShell raises them as exceptions carrying the response.
function Invoke-WebRequest {
    [Diagnostics.CodeAnalysis.SuppressMessageAttribute('PSAvoidOverwritingBuiltInCmdlets', '', Justification = 'Deliberate transport shim for the installer under test.')]
    [CmdletBinding()]
    param(
        [Parameter(Mandatory = $true)][uri]$Uri,
        [string]$OutFile,
        [switch]$PassThru,
        [switch]$UseBasicParsing,
        [int]$MaximumRedirection = -1,
        [int]$TimeoutSec,
        [string]$UserAgent,
        [switch]$SkipHttpErrorCheck,
        [string]$SslProtocol,
        [int]$OperationTimeoutSeconds = -1
    )
    $shim = [Fixture]::Shim
    [void]$shim.Requests.Add($Uri.AbsoluteUri)
    [void]$shim.OutFiles.Add($OutFile)
    $problems = @()
    if ($Uri.Scheme -cne 'https') { $problems += "request is not HTTPS: $Uri" }
    if ($shim.Hosts -notcontains $Uri.Host) { $problems += "unexpected host: $Uri" }
    if ($MaximumRedirection -ne 0) { $problems += 'automatic redirects were left on' }
    if (-not $PassThru) { $problems += '-PassThru is missing' }
    if (-not $UseBasicParsing) { $problems += '-UseBasicParsing is missing' }
    if ($TimeoutSec -le 0) { $problems += 'no timeout' }
    if ($OperationTimeoutSeconds -eq 0) { $problems += 'the stalled-transfer timeout is disabled' }
    if ([string]::IsNullOrWhiteSpace($UserAgent)) { $problems += 'no user agent' }
    if ([string]::IsNullOrWhiteSpace($OutFile)) { $problems += 'no output file' }
    if ($PSVersionTable.PSVersion.Major -ge 7) {
        if (-not $SkipHttpErrorCheck) { $problems += '-SkipHttpErrorCheck is missing' }
        $allowed = @("$SslProtocol" -split ',' | ForEach-Object { $_.Trim() } | Where-Object { $_ -ne '' })
        if ($allowed -notcontains 'Tls12') { $problems += 'TLS 1.2 is not allowed' }
        foreach ($protocol in $allowed) {
            if (@('Tls12', 'Tls13') -notcontains $protocol) { $problems += "protocol older than TLS 1.2 allowed: $protocol" }
        }
    }
    else {
        $active = [int][System.Net.ServicePointManager]::SecurityProtocol
        if (($active -band 3072) -eq 0) { $problems += 'TLS 1.2 is not allowed' }
        # 48 is SSL 3.0, 192 is TLS 1.0 and 768 is TLS 1.1.
        if (($active -band (48 -bor 192 -bor 768)) -ne 0) { $problems += 'a protocol older than TLS 1.2 is allowed' }
    }
    if ($problems.Count -gt 0) {
        foreach ($problem in $problems) { [void]$shim.Violations.Add($problem) }
        $record = New-Object System.Management.Automation.ErrorRecord (New-Object System.InvalidOperationException ($problems -join '; ')), 'FixtureViolation', ([System.Management.Automation.ErrorCategory]::InvalidOperation), $Uri
        $PSCmdlet.ThrowTerminatingError($record)
    }

    $leaf = [System.IO.Path]::GetFileName($Uri.AbsolutePath)
    $reply = @{ Status = 200 }
    if ($shim.Script.ContainsKey($leaf) -and ($shim.Script[$leaf].Count -gt 0)) {
        $reply = $shim.Script[$leaf][0]
        $shim.Script[$leaf].RemoveAt(0)
    }
    $source = Join-Path $shim.Root $leaf
    if (($reply.Status -eq 200) -and (-not (Test-Path -LiteralPath $source -PathType Leaf))) { $reply = @{ Status = 404 } }

    if ($reply.Status -eq 0) {
        $record = New-Object System.Management.Automation.ErrorRecord (New-Object System.InvalidOperationException 'fixture: connection failed'), 'FixtureTransport', ([System.Management.Automation.ErrorCategory]::ConnectionError), $Uri
        $PSCmdlet.ThrowTerminatingError($record)
    }
    if (($reply.Status -ge 400) -and (($shim.Contract -eq 'Desktop') -or (-not $SkipHttpErrorCheck))) {
        $exception = New-Object FixtureHttpException "fixture: HTTP $($reply.Status)", $reply.Status
        $record = New-Object System.Management.Automation.ErrorRecord $exception, 'WebCmdletWebResponseException', ([System.Management.Automation.ErrorCategory]::InvalidOperation), $Uri
        $PSCmdlet.ThrowTerminatingError($record)
    }
    if ($reply.Status -eq 200) {
        Copy-Item -LiteralPath $source -Destination $OutFile -Force
        Write-Output ([pscustomobject]@{ StatusCode = 200; Headers = (Get-ShimHeader -Values @{ 'Content-Type' = 'application/octet-stream' }) })
        return
    }
    [System.IO.File]::WriteAllText($OutFile, "fixture body for HTTP $($reply.Status)")
    $values = @{}
    if ($reply.ContainsKey('Location')) {
        $headerName = 'Location'
        if ($reply.ContainsKey('HeaderName')) { $headerName = $reply.HeaderName }
        $values[$headerName] = $reply.Location
    }
    Write-Output ([pscustomobject]@{ StatusCode = [int]$reply.Status; Headers = (Get-ShimHeader -Values $values) })
    if (($reply.Status -ge 300) -and ($reply.Status -lt 400)) {
        $record = New-Object System.Management.Automation.ErrorRecord (New-Object System.InvalidOperationException 'The maximum redirection count has been exceeded.'), 'MaximumRedirectExceeded', ([System.Management.Automation.ErrorCategory]::InvalidOperation), $Uri
        $PSCmdlet.WriteError($record)
    }
}

# Retries wait one second in production; the tests only count the waits.
function Start-Sleep {
    [Diagnostics.CodeAnalysis.SuppressMessageAttribute('PSAvoidOverwritingBuiltInCmdlets', '', Justification = 'Deliberate shim: the tests count retry waits instead of sleeping.')]
    [Diagnostics.CodeAnalysis.SuppressMessageAttribute('PSUseShouldProcessForStateChangingFunctions', '', Justification = 'The shim changes nothing; it records the requested wait.')]
    [CmdletBinding()]
    param([int]$Seconds)
    [void][Fixture]::Shim.Sleeps.Add($Seconds)
}

# Passes through to the real cmdlet, except that it can fail the move of one
# staged file into place to exercise the rollback.
function Move-Item {
    [Diagnostics.CodeAnalysis.SuppressMessageAttribute('PSAvoidOverwritingBuiltInCmdlets', '', Justification = 'Deliberate shim: injects one failure while files are switched.')]
    [CmdletBinding()]
    param([string]$LiteralPath, [string]$Destination)
    $failing = [Fixture]::Shim.FailMoveTo
    if (($failing -ne '') -and ([System.IO.Path]::GetFileName($Destination) -eq $failing) -and ($LiteralPath -like '*.trace-install-*')) {
        $record = New-Object System.Management.Automation.ErrorRecord (New-Object System.IO.IOException 'fixture: the file could not be moved'), 'FixtureMove', ([System.Management.Automation.ErrorCategory]::WriteError), $Destination
        $PSCmdlet.ThrowTerminatingError($record)
    }
    Microsoft.PowerShell.Management\Move-Item -LiteralPath $LiteralPath -Destination $Destination
}

# Runs the installer in this process, so that it resolves the shims above.
# Mode file runs the script file, block runs its text as a script block with
# arguments, and pipe sends the text to Invoke-Expression like "irm | iex".
function Invoke-Installer {
    [Diagnostics.CodeAnalysis.SuppressMessageAttribute('PSAvoidUsingInvokeExpression', '', Justification = 'Reproduces piping the installer to Invoke-Expression.')]
    param(
        [hashtable]$Arguments = @{},
        [hashtable]$Environment = @{},
        [string]$Mode = 'file',
        [string]$Text = $script:Text
    )
    $settings = @{
        OS                       = 'Windows_NT'
        PROCESSOR_ARCHITECTURE   = 'AMD64'
        PROCESSOR_ARCHITEW6432   = $null
        TMP                      = $script:Sandbox.Temp
        TEMP                     = $script:Sandbox.Temp
        TMPDIR                   = $script:Sandbox.Temp
        TRACE_VERSION            = $null
        TRACE_INSTALL_DIR        = $script:Sandbox.Bin
        TRACE_REQUIRE_COMPANIONS = $null
        TRACE_RELEASE_BASE_URL   = $null
    }
    foreach ($name in $Environment.Keys) { $settings[$name] = $Environment[$name] }
    $restore = @{}
    foreach ($name in $settings.Keys) { $restore[$name] = [System.Environment]::GetEnvironmentVariable($name) }
    $result = @{ Error = $null; Output = '' }
    $lines = New-Object System.Collections.ArrayList
    try {
        foreach ($name in $settings.Keys) { [System.Environment]::SetEnvironmentVariable($name, $settings[$name]) }
        try {
            # A script without a parameter block takes switches only in their
            # bare form, so they are written out instead of splatted.
            $named = @{}
            foreach ($name in $Arguments.Keys) {
                if ($Arguments[$name] -isnot [bool]) { $named[$name] = $Arguments[$name] }
            }
            $help = $Arguments.ContainsKey('Help') -and $Arguments['Help']
            $addToPath = $Arguments.ContainsKey('AddToPath') -and $Arguments['AddToPath']
            $target = $script:Installer
            if ($Mode -eq 'block') { $target = [scriptblock]::Create($Text) }
            if ($Mode -eq 'pipe') {
                $Text | Invoke-Expression 6>&1 3>&1 | ForEach-Object { [void]$lines.Add("$_") }
            }
            elseif ($help) {
                & $target @named -Help 6>&1 3>&1 | ForEach-Object { [void]$lines.Add("$_") }
            }
            elseif ($addToPath) {
                & $target @named -AddToPath 6>&1 3>&1 | ForEach-Object { [void]$lines.Add("$_") }
            }
            else {
                & $target @named 6>&1 3>&1 | ForEach-Object { [void]$lines.Add("$_") }
            }
        }
        catch {
            $result.Error = [string]$_.Exception.Message
        }
    }
    finally {
        foreach ($name in $restore.Keys) { [System.Environment]::SetEnvironmentVariable($name, $restore[$name]) }
    }
    $result.Output = $lines -join "`n"
    return $result
}

# Runs the installer in a new PowerShell process of the running edition and
# returns its exit code and output. The shims do not exist there, so this is
# only for runs that end before the first download; the mirror address refuses
# connections in case one does not.
function Invoke-InstallerProcess {
    param([string]$Tail)
    $start = New-Object System.Diagnostics.ProcessStartInfo
    $start.FileName = [System.Diagnostics.Process]::GetCurrentProcess().MainModule.FileName
    $start.Arguments = "-NoLogo -NoProfile -NonInteractive -ExecutionPolicy Bypass -OutputFormat Text $Tail"
    $start.UseShellExecute = $false
    $start.CreateNoWindow = $true
    $start.RedirectStandardOutput = $true
    $start.RedirectStandardError = $true
    $settings = @{
        OS                       = 'Windows_NT'
        PROCESSOR_ARCHITECTURE   = 'AMD64'
        TMP                      = $script:Sandbox.Temp
        TEMP                     = $script:Sandbox.Temp
        TMPDIR                   = $script:Sandbox.Temp
        TRACE_INSTALL_DIR        = $script:Sandbox.Bin
        TRACE_RELEASE_BASE_URL   = 'https://127.0.0.1:1/trace-installer-test'
    }
    foreach ($name in $settings.Keys) { $start.EnvironmentVariables[$name] = $settings[$name] }
    foreach ($name in @('PROCESSOR_ARCHITEW6432', 'TRACE_VERSION', 'TRACE_REQUIRE_COMPANIONS')) {
        if ($start.EnvironmentVariables.ContainsKey($name)) { $start.EnvironmentVariables.Remove($name) }
    }
    $process = New-Object System.Diagnostics.Process
    $process.StartInfo = $start
    try {
        [void]$process.Start()
        # Read one stream in the background so that neither pipe can fill up.
        $errors = $process.StandardError.ReadToEndAsync()
        $output = $process.StandardOutput.ReadToEnd()
        if (-not $process.WaitForExit(120000)) {
            $process.Kill()
            throw 'assertion failed: the installer process did not end within two minutes'
        }
        return @{ ExitCode = $process.ExitCode; Output = ($output + $errors.Result) }
    }
    finally {
        $process.Dispose()
    }
}

function Assert-Failure {
    param($Result, [string]$Pattern)
    Assert-That ($null -ne $Result.Error) "the installer succeeded but was expected to fail with: $Pattern"
    Assert-That ($Result.Error.StartsWith('Trace installer: ', [System.StringComparison]::Ordinal)) "unclear error: $($Result.Error)"
    Assert-That ($Result.Error -match $Pattern) "error '$($Result.Error)' does not match '$Pattern'"
}

function Assert-Success {
    param($Result)
    Assert-That ($null -eq $Result.Error) "the installer failed: $($Result.Error)"
}

# ---------------------------------------------------------------------------

Invoke-Test 'the script parses, is ASCII and ends with the call to its main function' {
    $tokens = $null
    $errors = $null
    [void][System.Management.Automation.Language.Parser]::ParseFile($script:Installer, [ref]$tokens, [ref]$errors)
    Assert-That (@($errors).Count -eq 0) ("parse errors: " + (@($errors) -join '; '))
    foreach ($byte in [System.IO.File]::ReadAllBytes($script:Installer)) {
        if ($byte -gt 127) { throw 'assertion failed: install.ps1 contains a byte outside ASCII' }
    }
    $last = @($script:Text -split "`r?`n" | Where-Object { $_.Trim() -ne '' })[-1]
    Assert-That ($last -ceq $script:Call) "the last line is '$last'"
}

Invoke-Test 'latest release: installs the full bundle and the trc alias' {
    Add-Manifest
    Add-Release
    $result = Invoke-Installer
    Assert-Success $result
    Assert-Installed
    Assert-Clean
    Assert-That ($script:Shim.Requests[0] -ceq 'https://usetrace.si/stack.json') "first request was $($script:Shim.Requests[0])"
    Assert-That ($script:Shim.Requests -contains 'https://usetrace.si/downloads/v0.0.1/checksums.txt') 'checksums.txt was not requested from the release directory'
    Assert-That ($script:Shim.Requests -contains 'https://usetrace.si/downloads/v0.0.1/trace_0.0.1_windows_amd64.zip') 'the amd64 archive was not requested'
    Assert-That ($result.Output -match 'SHA-256 checksum verified') 'no checksum confirmation'
    Assert-That ($result.Output -match 'Installed Trace v0\.0\.1 and trc in ') 'no completion message'
    Assert-That ($result.Output -match 'Installed Brain and Graph companions') 'no companion message'
    Assert-That ($result.Output -match '-AddToPath') 'no hint about PATH'
}

Invoke-Test 'explicit versions with and without the v prefix select the same release' {
    Add-Release -Version '0.0.1'
    foreach ($version in @('0.0.1', 'v0.0.1')) {
        $script:Shim.Requests.Clear()
        Assert-Success (Invoke-Installer -Arguments @{ Version = $version })
        Assert-Installed
        Assert-That ((Get-RequestCount 'stack.json') -eq 0) 'the manifest was read although a version was given'
        Assert-That ($script:Shim.Requests -contains 'https://usetrace.si/downloads/v0.0.1/trace_0.0.1_windows_amd64.zip') "wrong archive for $version"
    }
    Assert-Clean
}

Invoke-Test 'TRACE_VERSION and TRACE_INSTALL_DIR give the defaults; parameters win' {
    Add-Release -Version '0.0.1'
    Add-Release -Version '0.0.2'
    $other = Join-Path $script:Sandbox.Root 'other'
    Assert-Success (Invoke-Installer -Environment @{ TRACE_VERSION = 'v0.0.1' })
    Assert-Installed -Version '0.0.1'
    Assert-Success (Invoke-Installer -Arguments @{ Version = '0.0.2'; InstallDir = $other } -Environment @{ TRACE_VERSION = 'v0.0.1' })
    Assert-Installed -Version '0.0.2' -Directory $other
    Assert-Installed -Version '0.0.1'
    Assert-Clean
    Assert-Clean -Directory $other
}

Invoke-Test 'architecture: ARM64 and a 32-bit shell on a 64-bit machine' {
    Add-Release -Arch 'arm64'
    Assert-Success (Invoke-Installer -Arguments @{ Version = '0.0.1' } -Environment @{ PROCESSOR_ARCHITECTURE = 'ARM64' })
    Assert-That ($script:Shim.Requests -contains 'https://usetrace.si/downloads/v0.0.1/trace_0.0.1_windows_arm64.zip') 'the arm64 archive was not requested'
    Assert-Installed
    $script:Shim.Requests.Clear()
    Assert-Success (Invoke-Installer -Arguments @{ Version = '0.0.1' } -Environment @{ PROCESSOR_ARCHITECTURE = 'x86'; PROCESSOR_ARCHITEW6432 = 'ARM64' })
    Assert-That ($script:Shim.Requests -contains 'https://usetrace.si/downloads/v0.0.1/trace_0.0.1_windows_arm64.zip') 'PROCESSOR_ARCHITEW6432 was ignored'
    $script:Shim.Requests.Clear()
    $result = Invoke-Installer -Arguments @{ Version = '0.0.1' } -Environment @{ PROCESSOR_ARCHITECTURE = 'x86' }
    Assert-Failure $result 'unsupported architecture: x86'
    Assert-That ($script:Shim.Requests.Count -eq 0) 'a download was attempted for an unsupported architecture'
}

Invoke-Test 'upgrade: replaces an existing bundle and leaves nothing behind' {
    Add-Release
    Add-Existing
    Assert-Success (Invoke-Installer -Arguments @{ Version = '0.0.1' })
    Assert-Installed
    Assert-Clean
}

Invoke-Test 'checksum mismatch leaves the existing bundle untouched' {
    Add-Release -Checksum 'wrong'
    Add-Existing
    $result = Invoke-Installer -Arguments @{ Version = '0.0.1' }
    Assert-Failure $result 'checksum mismatch; your existing installation was not changed'
    Assert-Existing
    Assert-Clean
}

Invoke-Test 'ambiguous or malformed checksum lines are rejected' {
    Add-Release -Checksum 'twice'
    Add-Existing
    Assert-Failure (Invoke-Installer -Arguments @{ Version = '0.0.1' }) 'missing, invalid, or ambiguous release checksum'
    Assert-Existing
    [System.IO.File]::WriteAllText((Join-Path $script:Sandbox.Release 'checksums.txt'), "nothex  trace_0.0.1_windows_amd64.zip`n")
    Assert-Failure (Invoke-Installer -Arguments @{ Version = '0.0.1' }) 'missing, invalid, or ambiguous release checksum'
    Assert-Existing
    Assert-Clean
}

Invoke-Test 'missing Windows asset: no line in checksums.txt' {
    Add-Release -Checksum 'none'
    Add-Existing
    $result = Invoke-Installer -Arguments @{ Version = '0.0.1' }
    Assert-Failure $result ([regex]::Escape($script:Unpublished))
    Assert-That ((Get-RequestCount 'trace_0.0.1_windows_amd64.zip') -eq 0) 'the archive was requested without a checksum'
    Assert-Existing
    Assert-Clean
}

Invoke-Test 'missing Windows asset: listed in checksums.txt but not served' {
    Add-Release -WithoutArchive
    Add-Existing
    Assert-Failure (Invoke-Installer -Arguments @{ Version = '0.0.1' }) ([regex]::Escape($script:Unpublished))
    Assert-Existing
    Assert-Clean
}

Invoke-Test 'missing release: checksums.txt is not served' {
    Add-Existing
    Assert-Failure (Invoke-Installer -Arguments @{ Version = '0.0.9' }) 'release v0\.0\.9 was not found'
    Assert-Existing
    Assert-Clean
}

Invoke-Test 'HTTP errors arriving as exceptions (Windows PowerShell) are understood' {
    $script:Shim.Contract = 'Desktop'
    Add-Existing
    Assert-Failure (Invoke-Installer -Arguments @{ Version = '0.0.9' }) 'release v0\.0\.9 was not found'
    Add-Release -WithoutArchive
    Assert-Failure (Invoke-Installer -Arguments @{ Version = '0.0.1' }) ([regex]::Escape($script:Unpublished))
    Add-Reply 'checksums.txt' @(@{ Status = 403 })
    Assert-Failure (Invoke-Installer -Arguments @{ Version = '0.0.1' }) 'could not download release checksums \(HTTP 403\)'
    Assert-Existing
    Assert-Clean
}

Invoke-Test 'invalid versions are rejected before any request' {
    Add-Manifest
    Add-Release
    $invalid = @('1', '1.0', 'v1', 'latest', '0.0.1+build', '0.0.1 ', ' 0.0.1', "0.0.1`n", "0.0.1`nx", '0.0.1;x', '0.0.1/..', '../0.0.1',
        'V0.0.1', 'vv0.0.1', '0.0.1-', '0.0.1_1', '1.0.x', '-0.0.1', '0.0.1-rc 1', '0.0.1-rc/1', '0.0.1$(x)', 'a.b.c')
    foreach ($version in $invalid) {
        $result = Invoke-Installer -Arguments @{ Version = $version }
        Assert-Failure $result 'invalid release version \(expected v0\.0\.1 or a semantic prerelease\)'
    }
    Assert-That ($script:Shim.Requests.Count -eq 0) 'a request was made for an invalid version'
    Assert-That (-not (Test-Path -LiteralPath $script:Sandbox.Bin)) 'the install directory was created for an invalid version'
}

Invoke-Test 'prerelease and suffixed versions of the install.sh grammar are accepted' {
    foreach ($version in @('0.0.2-beta.4', 'v2.3.4-rc.1', '0.0.1-SNAPSHOT-abc1234', '10.20.30', '1.2.3.4')) {
        $number = $version.TrimStart('v')
        Add-Release -Version $number
        $script:Shim.Requests.Clear()
        Assert-Success (Invoke-Installer -Arguments @{ Version = $version })
        Assert-That ($script:Shim.Requests -contains "https://usetrace.si/downloads/v$number/trace_${number}_windows_amd64.zip") "wrong archive for $version"
        Assert-Installed -Version $number
    }
}

Invoke-Test 'a manifest without a usable version is rejected' {
    foreach ($content in @('{ "origin": "https://usetrace.si" }', '{ "version": 7 }', '{ "version": "" }', 'not json', '{ "version": "1.0" }', '[]')) {
        Add-Manifest -Content $content
        $result = Invoke-Installer
        Assert-Failure $result '(coordinated release manifest|invalid release version)'
    }
    Add-Manifest -Content ('{ "version": "0.0.1", "padding": "' + ('x' * 70000) + '" }')
    Assert-Failure (Invoke-Installer) 'could not read the coordinated release manifest'
    Remove-Item -LiteralPath (Join-Path $script:Sandbox.Release 'stack.json')
    Assert-Failure (Invoke-Installer) 'could not read the coordinated release manifest \(HTTP 404\)'
    Assert-That (-not (Test-Path -LiteralPath $script:Sandbox.Bin)) 'the install directory was created without a release'
}

Invoke-Test 'archive without companions fails before installing; TRACE_REQUIRE_COMPANIONS=0 installs trace and trc only' {
    Add-Release -Entries (Get-BundleEntry -Version '0.0.1' -Names @('trace.exe'))
    Add-Existing
    $result = Invoke-Installer -Arguments @{ Version = '0.0.1' }
    Assert-Failure $result 'bundle is missing trace-brain\.exe; existing Trace was not changed'
    Assert-Existing
    Assert-Clean
    $result = Invoke-Installer -Arguments @{ Version = '0.0.1' } -Environment @{ TRACE_REQUIRE_COMPANIONS = '0' }
    Assert-Success $result
    Assert-Installed -Names @('trace.exe', 'trc.exe')
    Assert-Existing -Names @('trace-brain.exe', 'trace-graph.exe')
    Assert-That ($result.Output -notmatch 'companions') 'companions were reported although they were not installed'
    Assert-Clean
    Assert-Failure (Invoke-Installer -Arguments @{ Version = '0.0.1' } -Environment @{ TRACE_REQUIRE_COMPANIONS = 'yes' }) 'TRACE_REQUIRE_COMPANIONS must be 0 or 1'
}

Invoke-Test 'archive members must be real executables at the archive root' {
    Add-Existing
    $cases = @(
        @{ Entries = [ordered]@{ 'bin/trace.exe' = (Get-Payload 'trace.exe' '0.0.1') }; Pattern = 'does not contain a regular Trace executable' },
        @{ Entries = [ordered]@{ 'trace.exe' = [System.Text.Encoding]::ASCII.GetBytes('<html>not a program</html>') }; Pattern = 'does not contain a regular Trace executable' },
        @{ Entries = [ordered]@{ 'trace.exe' = [byte[]]@() }; Pattern = 'does not contain a regular Trace executable' },
        @{ Entries = [ordered]@{ 'trace.exe' = (Get-Payload 'trace.exe' '0.0.1'); 'trace-brain.exe' = [System.Text.Encoding]::ASCII.GetBytes('#!/bin/sh'); 'trace-graph.exe' = (Get-Payload 'trace-graph.exe' '0.0.1') }; Pattern = 'bundle contains an invalid trace-brain\.exe' },
        @{ Entries = [ordered]@{ 'Trace.exe' = (Get-Payload 'trace.exe' '0.0.1') }; Pattern = 'does not contain a regular Trace executable' }
    )
    foreach ($case in $cases) {
        Remove-Item -LiteralPath (Join-Path $script:Sandbox.Release 'checksums.txt') -ErrorAction SilentlyContinue
        Add-Release -Entries $case.Entries
        Assert-Failure (Invoke-Installer -Arguments @{ Version = '0.0.1' }) $case.Pattern
        Assert-Existing
        Assert-Clean
    }
    Remove-Item -LiteralPath (Join-Path $script:Sandbox.Release 'checksums.txt')
    $path = Join-Path $script:Sandbox.Release 'trace_0.0.1_windows_amd64.zip'
    [System.IO.File]::WriteAllText($path, 'this is not a zip archive')
    $sum = (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash
    [System.IO.File]::WriteAllText((Join-Path $script:Sandbox.Release 'checksums.txt'), "$sum  trace_0.0.1_windows_amd64.zip`n")
    Assert-Failure (Invoke-Installer -Arguments @{ Version = '0.0.1' }) 'could not open the release archive'
    Assert-Existing
    Assert-Clean
}

Invoke-Test 'a failure while files are switched puts the previous bundle back' {
    Add-Release
    Add-Existing
    foreach ($name in @('trace.exe', 'trc.exe', 'trace-brain.exe', 'trace-graph.exe')) {
        $script:Shim.FailMoveTo = $name
        $result = Invoke-Installer -Arguments @{ Version = '0.0.1' }
        Assert-That ($null -ne $result.Error) "the installer succeeded although $name could not be moved"
        Assert-That ($result.Error -match 'could not be moved') "unexpected error: $($result.Error)"
        Assert-That ($result.Output -match 'the previous files were put back') 'the rollback was not reported'
        Assert-Existing
        Assert-Clean
    }
    $script:Shim.FailMoveTo = ''
    Assert-Success (Invoke-Installer -Arguments @{ Version = '0.0.1' })
    Assert-Installed
}

Invoke-Test 'a failed first install leaves no partial files' {
    Add-Release
    $script:Shim.FailMoveTo = 'trace-graph.exe'
    $result = Invoke-Installer -Arguments @{ Version = '0.0.1' }
    Assert-That ($null -ne $result.Error) 'the installer succeeded although a file could not be moved'
    $left = @(Get-ChildItem -LiteralPath $script:Sandbox.Bin -Force)
    Assert-That ($left.Count -eq 0) ("left after a failed first install: " + (($left | ForEach-Object { $_.Name }) -join ', '))
    Assert-Clean
}

Invoke-Test 'a directory in the way of an executable is refused' {
    Add-Release
    Add-Existing -Names @('trace.exe', 'trc.exe', 'trace-brain.exe')
    [void][System.IO.Directory]::CreateDirectory((Join-Path $script:Sandbox.Bin 'trace-graph.exe'))
    Assert-Failure (Invoke-Installer -Arguments @{ Version = '0.0.1' }) 'trace-graph\.exe is a directory; choose another install location'
    Assert-Existing -Names @('trace.exe', 'trc.exe', 'trace-brain.exe')
    Assert-Clean
}

Invoke-Test 'downloads are HTTPS only: mirror URL' {
    Add-Release
    foreach ($url in @('http://usetrace.si/downloads/v0.0.1', 'file:///tmp/release', 'ftp://usetrace.si/x', 'HTTPS://usetrace.si/x', 'usetrace.si/downloads', 'https://', '//usetrace.si/x')) {
        $result = Invoke-Installer -Arguments @{ Version = '0.0.1' } -Environment @{ TRACE_RELEASE_BASE_URL = $url }
        Assert-Failure $result 'release download URL must use HTTPS'
    }
    Assert-That ($script:Shim.Requests.Count -eq 0) 'a request was made for a mirror that is not HTTPS'
    Assert-That (-not (Test-Path -LiteralPath $script:Sandbox.Bin)) 'the install directory was created for a rejected mirror'
}

Invoke-Test 'an HTTPS mirror is used for both downloads' {
    Add-Release
    $script:Shim.Hosts = @('snapshot.invalid')
    Assert-Success (Invoke-Installer -Arguments @{ Version = '0.0.1' } -Environment @{ TRACE_RELEASE_BASE_URL = 'https://snapshot.invalid/mirror/v0.0.1/' })
    Assert-That (($script:Shim.Requests -join ' ') -ceq 'https://snapshot.invalid/mirror/v0.0.1/checksums.txt https://snapshot.invalid/mirror/v0.0.1/trace_0.0.1_windows_amd64.zip') ("requests: " + ($script:Shim.Requests -join ' '))
    Assert-Installed
    Assert-Clean
}

Invoke-Test 'downloads are HTTPS only: redirects' {
    foreach ($contract in @('Core', 'Desktop')) {
        Initialize-Sandbox
        $script:Shim.Contract = $contract
        Add-Release
        Add-Existing
        Add-Reply 'checksums.txt' @(@{ Status = 302; Location = 'http://usetrace.si/downloads/v0.0.1/checksums.txt' })
        Assert-Failure (Invoke-Installer -Arguments @{ Version = '0.0.1' }) 'refusing a redirect to a URL that is not HTTPS'
        Assert-That ($script:Shim.Requests.Count -eq 1) "the redirect to plain HTTP was followed ($contract)"
        Assert-That ($script:Shim.Sleeps.Count -eq 0) 'a refused redirect was retried'
        Assert-Existing
        Assert-Clean

        $script:Shim.Requests.Clear()
        $script:Shim.Hosts = @('usetrace.si', 'mirror.invalid')
        Add-Reply 'checksums.txt' @(@{ Status = 301; Location = 'https://mirror.invalid/a/checksums.txt' }, @{ Status = 307; Location = '/b/checksums.txt'; HeaderName = 'location' })
        Add-Reply 'trace_0.0.1_windows_amd64.zip' @(@{ Status = 308; Location = 'https://mirror.invalid/c/trace_0.0.1_windows_amd64.zip' })
        Assert-Success (Invoke-Installer -Arguments @{ Version = '0.0.1' })
        Assert-That ($script:Shim.Requests -contains 'https://mirror.invalid/b/checksums.txt') "a relative redirect was not resolved ($contract)"
        Assert-That ($script:Shim.Requests -contains 'https://mirror.invalid/c/trace_0.0.1_windows_amd64.zip') "an HTTPS redirect was not followed ($contract)"
        Assert-Installed
        Assert-Clean

        $script:Shim.Requests.Clear()
        $loop = @()
        foreach ($step in 1..40) { $loop += @{ Status = 302; Location = 'https://usetrace.si/downloads/v0.0.1/checksums.txt' } }
        Add-Reply 'checksums.txt' $loop
        Assert-Failure (Invoke-Installer -Arguments @{ Version = '0.0.1' }) 'too many redirects'
        Assert-That ($script:Shim.Requests.Count -eq 11) "expected 11 requests in a redirect loop, saw $($script:Shim.Requests.Count)"
        Add-Reply 'checksums.txt' @(@{ Status = 302 })
        Assert-Failure (Invoke-Installer -Arguments @{ Version = '0.0.1' }) 'redirect without a location'
        Remove-Item -LiteralPath $script:Sandbox.Root -Recurse -Force -ErrorAction SilentlyContinue
    }
    Initialize-Sandbox
}

Invoke-Test 'transient failures are retried a bounded number of times' {
    foreach ($contract in @('Core', 'Desktop')) {
        Initialize-Sandbox
        $script:Shim.Contract = $contract
        Add-Release
        Add-Existing
        Add-Reply 'checksums.txt' @(@{ Status = 503 }, @{ Status = 0 })
        Add-Reply 'trace_0.0.1_windows_amd64.zip' @(@{ Status = 429 })
        Assert-Success (Invoke-Installer -Arguments @{ Version = '0.0.1' })
        Assert-That ((Get-RequestCount 'checksums.txt') -eq 3) "checksums.txt was requested $(Get-RequestCount 'checksums.txt') times ($contract)"
        Assert-That ((Get-RequestCount 'trace_0.0.1_windows_amd64.zip') -eq 2) 'the archive was not retried once'
        Assert-That ($script:Shim.Sleeps.Count -eq 3) "expected 3 waits, saw $($script:Shim.Sleeps.Count)"
        Assert-Installed

        Add-Existing
        $script:Shim.Requests.Clear()
        $script:Shim.Sleeps.Clear()
        Add-Reply 'trace_0.0.1_windows_amd64.zip' @(@{ Status = 500 }, @{ Status = 502 }, @{ Status = 504 }, @{ Status = 500 })
        Assert-Failure (Invoke-Installer -Arguments @{ Version = '0.0.1' }) 'release download failed \(HTTP 504\); your existing installation was not changed'
        Assert-That ((Get-RequestCount 'trace_0.0.1_windows_amd64.zip') -eq 3) 'the archive was not requested exactly three times'
        Assert-That ($script:Shim.Sleeps.Count -eq 2) 'the retries did not wait twice'
        Assert-Existing

        $script:Shim.Requests.Clear()
        $script:Shim.Script.Clear()
        Add-Reply 'checksums.txt' @(@{ Status = 0 }, @{ Status = 0 }, @{ Status = 0 })
        Assert-Failure (Invoke-Installer -Arguments @{ Version = '0.0.1' }) 'could not download release checksums \(fixture: connection failed\)'
        Assert-That ($script:Shim.Requests.Count -eq 3) 'a connection failure was not tried three times'
        $script:Shim.Requests.Clear()
        $script:Shim.Script.Clear()
        Add-Reply 'checksums.txt' @(@{ Status = 403 })
        Assert-Failure (Invoke-Installer -Arguments @{ Version = '0.0.1' }) 'could not download release checksums \(HTTP 403\)'
        Assert-That ($script:Shim.Requests.Count -eq 1) 'a permanent HTTP error was retried'
        Assert-Existing
        Assert-Clean
        Remove-Item -LiteralPath $script:Sandbox.Root -Recurse -Force -ErrorAction SilentlyContinue
    }
    Initialize-Sandbox
}

Invoke-Test 'the Windows PowerShell TLS setting is restored' {
    Add-Release
    $before = [System.Net.ServicePointManager]::SecurityProtocol
    Assert-Success (Invoke-Installer -Arguments @{ Version = '0.0.1' })
    Assert-That ([System.Net.ServicePointManager]::SecurityProtocol -eq $before) 'the process-wide TLS setting changed'
    Add-Reply 'checksums.txt' @(@{ Status = 403 })
    Assert-Failure (Invoke-Installer -Arguments @{ Version = '0.0.1' }) 'could not download release checksums'
    Assert-That ([System.Net.ServicePointManager]::SecurityProtocol -eq $before) 'the process-wide TLS setting changed after a failure'
}

Invoke-Test 'install directories: relative paths, spaces and brackets' {
    Add-Release
    $odd = Join-Path $script:Sandbox.Root 'Trace bin [x64] & co'
    Assert-Success (Invoke-Installer -Arguments @{ Version = '0.0.1'; InstallDir = $odd })
    Assert-Installed -Directory $odd
    Assert-Clean -Directory $odd
    Assert-Success (Invoke-Installer -Arguments @{ Version = '0.0.1'; InstallDir = $odd })
    Assert-Installed -Directory $odd
    Assert-Clean -Directory $odd
    Push-Location -LiteralPath $script:Sandbox.Root
    try {
        Assert-Success (Invoke-Installer -Arguments @{ Version = '0.0.1'; InstallDir = 'relative/bin' })
    }
    finally {
        Pop-Location
    }
    Assert-Installed -Directory (Join-Path (Join-Path $script:Sandbox.Root 'relative') 'bin')
}

Invoke-Test 'the default directory is under LOCALAPPDATA' {
    Add-Release
    $local = Join-Path $script:Sandbox.Root 'LocalAppData'
    Assert-Success (Invoke-Installer -Arguments @{ Version = '0.0.1' } -Environment @{ TRACE_INSTALL_DIR = $null; LOCALAPPDATA = $local })
    Assert-Installed -Directory (Join-Path (Join-Path (Join-Path $local 'Programs') 'Trace') 'bin')
    $result = Invoke-Installer -Arguments @{ Version = '0.0.1' } -Environment @{ TRACE_INSTALL_DIR = $null; LOCALAPPDATA = $null }
    Assert-Failure $result 'LOCALAPPDATA is not set; pass -InstallDir'
}

Invoke-Test 'leftovers of earlier runs are removed once they are old' {
    Add-Release
    Add-Existing
    $old = Join-Path $script:Sandbox.Bin '.trace-old-earlier'
    $killed = Join-Path $script:Sandbox.Bin '.trace-install-earlier'
    $recent = Join-Path $script:Sandbox.Bin '.trace-old-recent'
    $unrelated = Join-Path $script:Sandbox.Bin '.trace-keep'
    foreach ($directory in @($old, $killed, $recent, $unrelated)) {
        [void][System.IO.Directory]::CreateDirectory($directory)
        [System.IO.File]::WriteAllText((Join-Path $directory 'trace.exe'), 'left over')
    }
    foreach ($directory in @($old, $killed, $unrelated)) { (Get-Item -LiteralPath $directory -Force).LastWriteTime = (Get-Date).AddHours(-2) }
    Assert-Success (Invoke-Installer -Arguments @{ Version = '0.0.1' })
    Assert-Installed
    Assert-That (-not (Test-Path -LiteralPath $old)) 'an old leftover of a replaced bundle was kept'
    Assert-That (-not (Test-Path -LiteralPath $killed)) 'an old staging directory was kept'
    Assert-That (Test-Path -LiteralPath $recent) 'a recent directory of another run was removed'
    Assert-That (Test-Path -LiteralPath $unrelated) 'a directory that the installer does not own was removed'
}

Invoke-Test 'PATH is not modified and nothing is installed by -Help' {
    Add-Release
    $before = [System.Environment]::GetEnvironmentVariable('PATH')
    $result = Invoke-Installer -Arguments @{ Help = $true }
    Assert-Success $result
    Assert-That ($result.Output -match 'Usage: install\.ps1 \[-Version VERSION\] \[-InstallDir DIRECTORY\] \[-AddToPath\]') 'usage was not printed'
    Assert-That ($script:Shim.Requests.Count -eq 0) '-Help made a request'
    Assert-That (-not (Test-Path -LiteralPath $script:Sandbox.Bin)) '-Help installed something'
    Assert-Success (Invoke-Installer -Arguments @{ Version = '0.0.1' })
    Assert-That ([System.Environment]::GetEnvironmentVariable('PATH') -ceq $before) 'PATH of the process changed without -AddToPath'
}

Invoke-Test '-AddToPath refuses a directory that cannot be one PATH entry' {
    Add-Release
    $result = Invoke-Installer -Arguments @{ Version = '0.0.1'; AddToPath = $true; InstallDir = (Join-Path $script:Sandbox.Root 'a;b') }
    Assert-Failure $result 'cannot add a directory whose name contains a semicolon'
    Assert-That ($script:Shim.Requests.Count -eq 0) 'a request was made before the PATH entry was rejected'
    Assert-That (-not (Test-Path -LiteralPath (Join-Path $script:Sandbox.Root 'a;b'))) 'the refused directory was created'
}

Invoke-Test 'unknown and positional arguments are rejected' {
    Add-Release
    $result = Invoke-Installer -Arguments @{ Versoin = '0.0.1' }
    Assert-That ($null -ne $result.Error) 'an unknown parameter was accepted'
    $positional = $script:Text.TrimEnd().Replace($script:Call, '$(try { Install-Trace 0.0.1 } catch { throw })')
    Assert-That ($positional -cne $script:Text.TrimEnd()) 'the call was not rewritten for the positional case'
    $result = Invoke-Installer -Mode 'block' -Text $positional
    Assert-That ($null -ne $result.Error) 'a positional argument was accepted'
    Assert-That ($script:Shim.Requests.Count -eq 0) 'a request was made for rejected arguments'
}

# The tests above run under this file's $ErrorActionPreference = 'Stop', which
# makes every error terminating. A caller's shell does not, so these start the
# installer the way a CI step or a Dockerfile does and read the exit code.
Invoke-Test 'run as a script file: argument mistakes and failures end with a non-zero exit code' {
    $file = '"' + $script:Installer + '"'
    $quoted = "'" + $script:Installer.Replace("'", "''") + "'"
    $cases = @(
        @{ Name = 'misspelled parameter'; Tail = "-File $file -Versoin 0.0.1"; Fails = $true; Says = 'Versoin' },
        @{ Name = 'parameter without its value'; Tail = "-File $file -Version"; Fails = $true; Says = 'Version' },
        @{ Name = 'stray positional value'; Tail = "-File $file stray"; Fails = $true; Says = 'stray' },
        @{ Name = 'misspelled parameter through -Command'; Tail = "-Command `"& $quoted -Versoin 0.0.1`""; Fails = $true; Says = 'Versoin' },
        @{ Name = 'invalid version'; Tail = "-File $file -Version bogus"; Fails = $true; Says = 'Trace installer: invalid release version' },
        @{ Name = '-Help'; Tail = "-File $file -Help"; Fails = $false; Says = 'Usage: install.ps1' }
    )
    foreach ($case in $cases) {
        $run = Invoke-InstallerProcess -Tail $case.Tail
        if ($case.Fails) {
            Assert-That ($run.ExitCode -ne 0) "$($case.Name): the exit code was 0. Output: $($run.Output)"
        }
        else {
            Assert-That ($run.ExitCode -eq 0) "$($case.Name): the exit code was $($run.ExitCode). Output: $($run.Output)"
        }
        Assert-That ($run.Output.Contains($case.Says)) "$($case.Name): the output does not mention '$($case.Says)': $($run.Output)"
        Assert-That (-not (Test-Path -LiteralPath $script:Sandbox.Bin)) "$($case.Name): the install directory was created"
    }
}

Invoke-Test 'piped to Invoke-Expression: installs from the environment and sets no variables' {
    Add-Release
    $Version = 'caller value'
    $InstallDir = 'caller value'
    $result = Invoke-Installer -Mode 'pipe' -Environment @{ TRACE_VERSION = 'v0.0.1' }
    Assert-Success $result
    Assert-Installed
    Assert-Clean
    Assert-That (($Version -ceq 'caller value') -and ($InstallDir -ceq 'caller value')) 'variables of the caller were overwritten'
    Remove-Item -LiteralPath $script:Sandbox.Bin -Recurse -Force
    $other = Join-Path $script:Sandbox.Root 'block'
    Assert-Success (Invoke-Installer -Mode 'block' -Arguments @{ Version = 'v0.0.1'; InstallDir = $other })
    Assert-Installed -Directory $other
}

Invoke-Test 'a truncated download does nothing' {
    Add-Manifest
    Add-Release
    $lines = @($script:Text -split "`n")
    while ($lines[-1].Trim() -eq '') { $lines = $lines[0..($lines.Count - 2)] }
    Assert-That ($lines[-1].Trim() -ceq $script:Call) 'the last line is not the call'
    # Every cut at a line boundary before the last line.
    for ($count = 0; $count -lt $lines.Count; $count++) {
        $text = ($lines[0..([Math]::Max($count - 1, 0))] -join "`n") + "`n"
        if ($count -eq 0) { $text = '' }
        $null = Invoke-Installer -Mode 'pipe' -Text $text
        if (($script:Shim.Requests.Count -ne 0) -or (Test-Path -LiteralPath $script:Sandbox.Bin)) {
            throw "assertion failed: the first $count lines alone made a request or created the install directory"
        }
    }
    # Every cut inside the last line is rejected before anything runs; only
    # the whole line installs.
    $head = ($lines[0..($lines.Count - 2)] -join "`n") + "`n"
    $call = $lines[-1].Trim()
    for ($length = 1; $length -lt $call.Length; $length++) {
        $script:Shim.Requests.Clear()
        $cut = $call.Substring(0, $length)
        $result = Invoke-Installer -Mode 'pipe' -Text ($head + $cut)
        Assert-That ($null -ne $result.Error) "the call cut to '$cut' ran without an error"
        if (($script:Shim.Requests.Count -ne 0) -or (Test-Path -LiteralPath $script:Sandbox.Bin)) {
            throw "assertion failed: the call cut to '$cut' started to install"
        }
        if ($length -gt 1) {
            $parse = $null
            [void][System.Management.Automation.Language.Parser]::ParseInput($cut, [ref]$null, [ref]$parse)
            Assert-That (@($parse).Count -gt 0) "the call cut to '$cut' parses, so it could run a command"
        }
    }
    Assert-Success (Invoke-Installer -Mode 'pipe' -Text ($head + $call))
    Assert-Installed
    Assert-Clean
}

if ($script:OnWindows) {
    Invoke-Test 'Windows: the installer needs no faked environment and the trc hard link works' {
        Add-Release -Arch 'amd64'
        Add-Release -Arch 'arm64'
        $result = Invoke-Installer -Arguments @{ Version = '0.0.1' } -Environment @{ OS = $env:OS; PROCESSOR_ARCHITECTURE = $env:PROCESSOR_ARCHITECTURE; PROCESSOR_ARCHITEW6432 = $env:PROCESSOR_ARCHITEW6432 }
        Assert-Success $result
        Assert-Installed
        Assert-Clean
    }

    Invoke-Test 'Windows: the user PATH in the registry is only changed by -AddToPath' {
        Add-Release
        $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment')
        $before = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
        $key.Close()
        Assert-Success (Invoke-Installer -Arguments @{ Version = '0.0.1' })
        $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment')
        $after = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
        $key.Close()
        Assert-That ($after -ceq $before) 'the user PATH changed without -AddToPath'

        # Changing the real user PATH is only done where the caller asked for it (CI).
        if ($env:TRACE_INSTALLER_TEST_USER_PATH -eq '1') {
            $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
            $kind = [Microsoft.Win32.RegistryValueKind]::ExpandString
            $present = @($key.GetValueNames()) -contains 'Path'
            if ($present) { $kind = $key.GetValueKind('Path') }
            $processPath = $env:Path
            try {
                $result = Invoke-Installer -Arguments @{ Version = '0.0.1'; AddToPath = $true }
                Assert-Success $result
                Assert-That ($result.Output -match 'to your user PATH') 'the PATH change was not reported'
                $changed = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
                $expected = $script:Sandbox.Bin
                if ($before -ne '') { $expected = $before.TrimEnd(';') + ';' + $script:Sandbox.Bin }
                Assert-That ($changed -ceq $expected) "user PATH is '$changed', expected '$expected'"
                Assert-That ($key.GetValueKind('Path') -eq $kind) 'the registry type of the user PATH changed'
                Assert-That ($env:Path -ceq $processPath) 'PATH of the running shell was changed'
                Assert-That ($result.Output -match 'For this session, run:') 'no hint for the running shell'
                $result = Invoke-Installer -Arguments @{ Version = '0.0.1'; AddToPath = $true }
                Assert-Success $result
                Assert-That ($result.Output -match 'is already on your user PATH') 'a second -AddToPath did not notice the entry'
                Assert-That ([string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames) -ceq $expected) 'the entry was added twice'
            }
            finally {
                if ($present) { $key.SetValue('Path', $before, $kind) } else { $key.DeleteValue('Path', $false) }
                $key.Close()
                $env:Path = $processPath
            }
        }
    }
}
else {
    Invoke-Test 'other systems: the installer refuses to run and points to install.sh' {
        Add-Release
        $result = Invoke-Installer -Arguments @{ Version = '0.0.1' } -Environment @{ OS = $null }
        Assert-Failure $result 'supports Windows only; on macOS and Linux run: curl -fsSL https://usetrace\.si/install\.sh \| sh'
        Assert-That ($script:Shim.Requests.Count -eq 0) 'a request was made on an unsupported system'
    }
}

Write-Output ''
Write-Output ("install.ps1 tests on PowerShell {0} ({1}): {2} passed, {3} failed" -f $PSVersionTable.PSVersion, $script:Edition, $script:Passed, $script:Failed)
if ($script:Failed -gt 0) { exit 1 }
exit 0
