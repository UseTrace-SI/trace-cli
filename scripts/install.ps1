<#
.SYNOPSIS
Installs the Trace CLI on Windows.

.DESCRIPTION
Trace release installer for Windows PowerShell 5.1 and PowerShell 7 or newer.
It is the Windows counterpart of install.sh and keeps the same guarantees.

Archive contract. For a release vX.Y.Z the installer reads, below
https://usetrace.si/downloads/vX.Y.Z (or TRACE_RELEASE_BASE_URL):

  trace_X.Y.Z_windows_amd64.zip
  trace_X.Y.Z_windows_arm64.zip
  checksums.txt   one "<sha256>  <file name>" line for each archive

Each zip holds trace.exe, trace-brain.exe and trace-graph.exe at its root.
When the Windows archive of a release is missing, the installer stops with
"Windows builds are not published for this version yet".

Parameters:

  -Version VERSION     Release to install, for example v0.0.1. Default:
                       TRACE_VERSION, or the latest release.
  -InstallDir PATH     Directory for the executables. Default:
                       TRACE_INSTALL_DIR, or %LOCALAPPDATA%\Programs\Trace\bin.
  -AddToPath           Also add that directory to the PATH of the current user.
  -Help                Show usage and exit.

TRACE_REQUIRE_COMPANIONS=0 installs only trace.exe and trc.exe. By default the
Brain and Graph companions (trace-brain.exe, trace-graph.exe) are required.
TRACE_RELEASE_BASE_URL selects an HTTPS mirror of the release directory.

Guarantees:

  - HTTPS only, for every request and every redirect, with TLS 1.2 or newer,
    a bounded number of attempts and timeouts.
  - The archive must match its SHA-256 line in checksums.txt and contain the
    required executables before anything is installed.
  - New files are staged next to the installation and switched in by rename.
    If any step fails, the previous installation is put back.
  - No administrator rights. PATH is changed only with -AddToPath, and then
    only the PATH of the current user.

All logic is inside Install-Trace, which the last line calls, so a download
that was cut short defines nothing runnable and changes nothing. The script
has no parameter block of its own: when it is piped to Invoke-Expression it
sets no variables in the calling session. Parameters given to the script file
are passed on to Install-Trace.

Exit code. Run as a file (powershell -File install.ps1 ...), the installer
ends with a non-zero exit code for every failure, including a misspelled
parameter, a parameter without its value and a stray positional value.

.EXAMPLE
.\install.ps1 -Version v0.0.1

.EXAMPLE
.\install.ps1 -InstallDir D:\Tools\Trace -AddToPath

.EXAMPLE
$env:TRACE_VERSION = 'v0.0.1'; Get-Content -Raw .\install.ps1 | Invoke-Expression
#>


function Install-Trace {
    [CmdletBinding(PositionalBinding = $false)]
    param(
        [string]$Version,
        [string]$InstallDir,
        [switch]$AddToPath,
        [switch]$Help
    )

    Set-StrictMode -Version 2.0
    $ErrorActionPreference = 'Stop'
    # The progress display makes Windows PowerShell downloads many times slower.
    $ProgressPreference = 'SilentlyContinue'

    function Write-Status {
        param([string]$Message)
        Write-Information -MessageData $Message -InformationAction Continue
    }

    if ($Help) {
        Write-Status @'
Install the Trace CLI for Windows (x64 and ARM64).

Usage: install.ps1 [-Version VERSION] [-InstallDir DIRECTORY] [-AddToPath]

  -Version VERSION       Install a specific release, e.g. v0.0.1 (default: latest)
  -InstallDir PATH       Binary directory (default: %LOCALAPPDATA%\Programs\Trace\bin)
  -AddToPath             Add the binary directory to the PATH of the current user
  -Help                  Show this help

Environment: TRACE_VERSION and TRACE_INSTALL_DIR provide the same defaults.
TRACE_REQUIRE_COMPANIONS=1 (the default) also installs the Brain and Graph
companions (trace-brain.exe, trace-graph.exe) and stops without changing an
existing installation if either is missing; 0 installs only trace.exe and trc.exe.
TRACE_RELEASE_BASE_URL selects an HTTPS mirror of the release directory.
No administrator rights are needed. PATH is not modified without -AddToPath.
'@
        return
    }

    $shell = $PSVersionTable.PSVersion
    if (($shell.Major -lt 5) -or (($shell.Major -eq 5) -and ($shell.Minor -lt 1)) -or ($shell.Major -eq 6)) {
        throw 'Trace installer: Windows PowerShell 5.1 or PowerShell 7 or newer is required'
    }

    if (($env:OS -ne 'Windows_NT') -and ([System.Environment]::OSVersion.Platform -ne [System.PlatformID]::Win32NT)) {
        throw 'Trace installer: this installer supports Windows only; on macOS and Linux run: curl -fsSL https://usetrace.si/install.sh | sh'
    }
    # A 32-bit shell on 64-bit Windows reports the real machine in PROCESSOR_ARCHITEW6432.
    $machine = $env:PROCESSOR_ARCHITEW6432
    if ([string]::IsNullOrWhiteSpace($machine)) { $machine = $env:PROCESSOR_ARCHITECTURE }
    $arch = ''
    switch ("$machine".Trim().ToUpperInvariant()) {
        'AMD64' { $arch = 'amd64' }
        'ARM64' { $arch = 'arm64' }
    }
    if ($arch -eq '') {
        throw "Trace installer: unsupported architecture: $machine (64-bit x64 and ARM64 Windows are supported)"
    }

    $tag = $Version
    if ([string]::IsNullOrWhiteSpace($tag)) { $tag = $env:TRACE_VERSION }
    $companions = $env:TRACE_REQUIRE_COMPANIONS
    if ([string]::IsNullOrEmpty($companions)) { $companions = '1' }
    if (($companions -cne '0') -and ($companions -cne '1')) {
        throw 'Trace installer: TRACE_REQUIRE_COMPANIONS must be 0 or 1'
    }
    $bundleRequired = ($companions -ceq '1')

    $target = $InstallDir
    if ([string]::IsNullOrWhiteSpace($target)) { $target = $env:TRACE_INSTALL_DIR }
    if ([string]::IsNullOrWhiteSpace($target)) {
        if ([string]::IsNullOrWhiteSpace($env:LOCALAPPDATA)) {
            throw 'Trace installer: LOCALAPPDATA is not set; pass -InstallDir'
        }
        $target = Join-Path (Join-Path (Join-Path $env:LOCALAPPDATA 'Programs') 'Trace') 'bin'
    }
    $target = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($target)
    if (-not [System.IO.Path]::IsPathRooted($target)) {
        throw "Trace installer: install directory must be a file system path: $target"
    }
    if ($AddToPath -and $target.Contains(';')) {
        throw 'Trace installer: -AddToPath cannot add a directory whose name contains a semicolon'
    }

    # Same grammar as install.sh. \z instead of $ so a trailing newline is rejected.
    $versionPattern = '\Av[0-9]+\.[0-9]+\.[0-9]+([.-][A-Za-z0-9.-]+)?\z'
    $invalidVersion = 'Trace installer: invalid release version (expected v0.0.1 or a semantic prerelease)'
    if (-not [string]::IsNullOrWhiteSpace($tag)) {
        if (-not $tag.StartsWith('v', [System.StringComparison]::Ordinal)) { $tag = "v$tag" }
        if ($tag -cnotmatch $versionPattern) { throw $invalidVersion }
    }

    $mirror = $env:TRACE_RELEASE_BASE_URL
    if (-not [string]::IsNullOrEmpty($mirror)) {
        $parsed = $null
        if ((-not $mirror.StartsWith('https://', [System.StringComparison]::Ordinal)) -or
            (-not [System.Uri]::TryCreate($mirror, [System.UriKind]::Absolute, [ref]$parsed)) -or
            ($parsed.Scheme -cne 'https') -or [string]::IsNullOrEmpty($parsed.Host)) {
            throw 'Trace installer: release download URL must use HTTPS'
        }
    }

    $redirectCodes = @(301, 302, 303, 307, 308)
    $transientCodes = @(0, 408, 429, 500, 502, 503, 504)
    $attemptLimit = 3
    $redirectLimit = 10
    $timeoutSeconds = 30
    # The archive is tens of megabytes and a slow link may need far longer
    # than the small manifest and checksum requests; it gets its own budget
    # instead of the 30 seconds above. The per-request timeout still bounds
    # every attempt at this ceiling, and failed attempts retry from scratch.
    $archiveTimeoutSeconds = 1800

    # PowerShell 7 takes the allowed protocols for each request. Windows
    # PowerShell reads a process-wide setting, restored when the installer ends.
    # Invoke-WebRequest accepts TLS 1.3 by name since PowerShell 7.1.
    $requestProtocols = 'Tls12'
    if (($shell.Major -gt 7) -or (($shell.Major -eq 7) -and ($shell.Minor -ge 1))) {
        $requestProtocols = 'Tls12, Tls13'
    }
    $previousProtocols = $null

    # One HTTPS request. A redirect is returned to the caller instead of being
    # followed, so that every hop can be checked. Status 0 means that no HTTP
    # response arrived (name lookup, TLS, connection or timeout failure).
    function Invoke-TraceRequest {
        param([string]$Url, [string]$Path, [int]$RequestTimeoutSeconds = 0)
        if ($RequestTimeoutSeconds -le 0) { $RequestTimeoutSeconds = $timeoutSeconds }
        # -PassThru returns the status and the headers. The cmdlet then also
        # holds the body in memory, which is acceptable for a release archive
        # (at most 25 MiB each).
        $request = @{
            Uri                = $Url
            OutFile            = $Path
            PassThru           = $true
            UseBasicParsing    = $true
            MaximumRedirection = 0
            TimeoutSec         = $RequestTimeoutSeconds
            UserAgent          = 'trace-installer'
            ErrorAction        = 'SilentlyContinue'
        }
        if ($shell.Major -ge 7) {
            # Without this, PowerShell 7 raises an error for a redirect that it
            # was told not to follow, and the Location header is lost.
            $request['SkipHttpErrorCheck'] = $true
            $request['SslProtocol'] = $requestProtocols
            if (($shell.Major -gt 7) -or ($shell.Minor -ge 4)) {
                $request['OperationTimeoutSeconds'] = $RequestTimeoutSeconds
            }
        }
        $reply = @{ Status = 0; Location = ''; Detail = '' }
        $response = $null
        try {
            $response = Invoke-WebRequest @request
        }
        catch {
            # Windows PowerShell reports HTTP errors as exceptions that carry the response.
            $failure = $_.Exception
            $reply.Detail = [string]$failure.Message
            $carried = $failure.PSObject.Properties['Response']
            if (($null -ne $carried) -and ($null -ne $carried.Value)) {
                $reply.Status = [int]$carried.Value.StatusCode
            }
            return $reply
        }
        if ($null -eq $response) {
            $reply.Detail = 'no response'
            return $reply
        }
        $reply.Status = [int]$response.StatusCode
        $headers = $response.Headers
        if ($null -ne $headers) {
            foreach ($name in @($headers.Keys)) {
                if ($name -ieq 'Location') { $reply.Location = [string](@($headers[$name])[0]) }
            }
        }
        return $reply
    }

    # Downloads $Url to $Path and returns the final reply. Transient failures
    # are retried; a redirect to anything but HTTPS is refused at once.
    function Get-TraceFile {
        param([string]$Url, [string]$Path, [int]$RequestTimeoutSeconds = 0)
        $reply = $null
        for ($attempt = 1; $attempt -le $attemptLimit; $attempt++) {
            $current = $Url
            $reply = $null
            for ($hop = 0; $hop -le $redirectLimit; $hop++) {
                if (-not $current.StartsWith('https://', [System.StringComparison]::OrdinalIgnoreCase)) {
                    throw 'Trace installer: refusing a download that is not HTTPS'
                }
                $answer = Invoke-TraceRequest -Url $current -Path $Path -RequestTimeoutSeconds $RequestTimeoutSeconds
                if ($redirectCodes -notcontains $answer.Status) {
                    $reply = $answer
                    break
                }
                if ([string]::IsNullOrWhiteSpace($answer.Location)) {
                    throw 'Trace installer: the download server sent a redirect without a location'
                }
                $next = New-Object -TypeName System.Uri -ArgumentList ([System.Uri]$current), ([string]$answer.Location)
                if ($next.Scheme -cne 'https') {
                    throw 'Trace installer: refusing a redirect to a URL that is not HTTPS'
                }
                $current = $next.AbsoluteUri
            }
            if ($null -eq $reply) {
                throw 'Trace installer: too many redirects while downloading'
            }
            if (($transientCodes -contains $reply.Status) -and ($attempt -lt $attemptLimit)) {
                Start-Sleep -Seconds 1
                continue
            }
            break
        }
        return $reply
    }

    function Get-FailureText {
        param($Reply)
        if ($Reply.Status -ne 0) { return "HTTP $($Reply.Status)" }
        if ([string]::IsNullOrWhiteSpace($Reply.Detail)) { return 'no response' }
        return $Reply.Detail
    }

    # Copies one required member out of the verified archive. Entry names are
    # matched exactly and never used as output paths.
    function Expand-TraceMember {
        param($Archive, [string]$Name, [string]$Directory)
        $found = @($Archive.Entries | Where-Object { $_.FullName -ceq $Name })
        if ($found.Count -eq 0) { return 'missing' }
        if ($found.Count -ne 1) { return 'invalid' }
        $path = Join-Path $Directory $Name
        [System.IO.Compression.ZipFileExtensions]::ExtractToFile($found[0], $path, $true)
        # Every Windows executable starts with the bytes "MZ".
        $stream = [System.IO.File]::OpenRead($path)
        try {
            $first = $stream.ReadByte()
            $second = $stream.ReadByte()
        }
        finally {
            $stream.Dispose()
        }
        if (($first -ne 0x4D) -or ($second -ne 0x5A)) { return 'invalid' }
        return 'ok'
    }

    function Get-ComparablePath {
        param([string]$Path)
        return [System.Environment]::ExpandEnvironmentVariables($Path.Trim()).TrimEnd('\', '/')
    }

    # Appends $Directory to the PATH of the current user, keeping the existing
    # entries and their registry type. Returns $false when it is already there.
    function Add-TraceUserPath {
        param([string]$Directory)
        $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Environment')
        try {
            $kind = [Microsoft.Win32.RegistryValueKind]::ExpandString
            $current = ''
            if (@($key.GetValueNames()) -contains 'Path') {
                $kind = $key.GetValueKind('Path')
                $current = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
            }
            $wanted = Get-ComparablePath -Path $Directory
            foreach ($entry in @($current -split ';')) {
                if ([string]::IsNullOrWhiteSpace($entry)) { continue }
                if ((Get-ComparablePath -Path $entry) -ieq $wanted) { return $false }
            }
            $updated = $Directory
            if (-not [string]::IsNullOrWhiteSpace($current)) { $updated = $current.TrimEnd(';') + ';' + $Directory }
            $key.SetValue('Path', $updated, $kind)
        }
        finally {
            $key.Close()
        }
        # Writing any user variable through .NET broadcasts the environment
        # change, so newly started programs see the updated PATH.
        [System.Environment]::SetEnvironmentVariable('TRACE_INSTALLER_PATH_NOTIFY', $null, [System.EnvironmentVariableTarget]::User)
        return $true
    }

    $names = @('trace.exe', 'trc.exe')
    if ($bundleRequired) { $names += @('trace-brain.exe', 'trace-graph.exe') }
    $work = Join-Path ([System.IO.Path]::GetTempPath()) ('trace-install-' + [System.IO.Path]::GetRandomFileName())
    $stage = ''
    $previous = ''
    $placed = @()
    $displaced = @()
    $replacing = $false
    $installed = $false
    $archive = $null

    try {
        if ($shell.Major -lt 6) {
            $previousProtocols = [System.Net.ServicePointManager]::SecurityProtocol
            $processProtocols = 'Tls12'
            # TLS 1.3 needs .NET Framework 4.8 and Windows 11 or Windows Server 2022.
            if (([System.Enum]::GetNames([System.Net.SecurityProtocolType]) -contains 'Tls13') -and
                ([System.Environment]::OSVersion.Version.Build -ge 20348)) {
                $processProtocols = 'Tls12, Tls13'
            }
            [System.Net.ServicePointManager]::SecurityProtocol = [System.Net.SecurityProtocolType]$processProtocols
        }
        try {
            [void][System.IO.Directory]::CreateDirectory($work)
        }
        catch {
            throw 'Trace installer: could not create a temporary directory'
        }

        if ([string]::IsNullOrWhiteSpace($tag)) {
            $manifestPath = Join-Path $work 'stack.json'
            $reply = Get-TraceFile -Url 'https://usetrace.si/stack.json' -Path $manifestPath
            if ($reply.Status -ne 200) {
                throw "Trace installer: could not read the coordinated release manifest ($(Get-FailureText -Reply $reply))"
            }
            if ((Get-Item -LiteralPath $manifestPath).Length -gt 65536) {
                throw 'Trace installer: could not read the coordinated release manifest (larger than 65536 bytes)'
            }
            $latest = $null
            try {
                $manifest = ConvertFrom-Json -InputObject ([System.IO.File]::ReadAllText($manifestPath))
                $latest = $manifest.PSObject.Properties['version']
            }
            catch {
                throw 'Trace installer: could not read the coordinated release manifest (not valid JSON)'
            }
            if (($null -eq $latest) -or ($latest.Value -isnot [string]) -or [string]::IsNullOrWhiteSpace($latest.Value)) {
                throw 'Trace installer: coordinated release manifest has no version'
            }
            $tag = $latest.Value
            if (-not $tag.StartsWith('v', [System.StringComparison]::Ordinal)) { $tag = "v$tag" }
            if ($tag -cnotmatch $versionPattern) { throw $invalidVersion }
        }
        $number = $tag.Substring(1)
        $archiveName = "trace_${number}_windows_${arch}.zip"
        $base = $mirror
        if ([string]::IsNullOrEmpty($base)) { $base = "https://usetrace.si/downloads/$tag" }
        $base = $base.TrimEnd('/')
        $unpublished = 'Trace installer: Windows builds are not published for this version yet'

        Write-Status "Downloading Trace $tag for windows/$arch..."
        $checksumsPath = Join-Path $work 'checksums.txt'
        $reply = Get-TraceFile -Url "$base/checksums.txt" -Path $checksumsPath
        if ($reply.Status -eq 404) {
            throw "Trace installer: release $tag was not found (no checksums.txt at $base)"
        }
        if ($reply.Status -ne 200) {
            throw "Trace installer: could not download release checksums ($(Get-FailureText -Reply $reply))"
        }
        $sums = @()
        foreach ($line in [System.IO.File]::ReadAllLines($checksumsPath)) {
            $fields = @($line -split '\s+' | Where-Object { $_ -ne '' })
            if (($fields.Count -ge 2) -and (($fields[1] -ceq $archiveName) -or ($fields[1] -ceq "*$archiveName"))) { $sums += $fields[0] }
        }
        if ($sums.Count -eq 0) {
            throw "$unpublished (checksums.txt has no $archiveName)"
        }
        if (($sums.Count -ne 1) -or ($sums[0] -cnotmatch '\A[0-9a-fA-F]{64}\z')) {
            throw 'Trace installer: missing, invalid, or ambiguous release checksum'
        }

        $archivePath = Join-Path $work $archiveName
        $reply = Get-TraceFile -Url "$base/$archiveName" -Path $archivePath -RequestTimeoutSeconds $archiveTimeoutSeconds
        if ($reply.Status -eq 404) {
            throw "$unpublished ($archiveName was not found)"
        }
        if ($reply.Status -ne 200) {
            throw "Trace installer: release download failed ($(Get-FailureText -Reply $reply)); your existing installation was not changed"
        }
        $actual = (Get-FileHash -LiteralPath $archivePath -Algorithm SHA256).Hash
        if ($actual -ine $sums[0]) {
            throw 'Trace installer: checksum mismatch; your existing installation was not changed'
        }
        Write-Status 'SHA-256 checksum verified.'

        Add-Type -AssemblyName System.IO.Compression.FileSystem
        $extracted = Join-Path $work 'extracted'
        [void][System.IO.Directory]::CreateDirectory($extracted)
        try {
            $archive = [System.IO.Compression.ZipFile]::OpenRead($archivePath)
        }
        catch {
            throw 'Trace installer: could not open the release archive; your existing installation was not changed'
        }
        if ((Expand-TraceMember -Archive $archive -Name 'trace.exe' -Directory $extracted) -ne 'ok') {
            throw 'Trace installer: release archive does not contain a regular Trace executable'
        }
        if ($bundleRequired) {
            foreach ($companion in @('trace-brain.exe', 'trace-graph.exe')) {
                $state = Expand-TraceMember -Archive $archive -Name $companion -Directory $extracted
                if ($state -eq 'missing') {
                    throw "Trace installer: bundle is missing $companion; existing Trace was not changed"
                }
                if ($state -ne 'ok') {
                    throw "Trace installer: bundle contains an invalid $companion"
                }
            }
        }
        $archive.Dispose()
        $archive = $null

        try {
            [void][System.IO.Directory]::CreateDirectory($target)
        }
        catch {
            throw "Trace installer: cannot create install directory: $target"
        }
        foreach ($name in $names) {
            if (Test-Path -LiteralPath (Join-Path $target $name) -PathType Container) {
                throw "Trace installer: $name is a directory; choose another install location"
            }
        }

        # Stage on the same volume as the destination so that every switch is a rename.
        $run = [System.IO.Path]::GetRandomFileName()
        $stage = Join-Path $target ".trace-install-$run"
        $previous = Join-Path $target ".trace-old-$run"
        try {
            [void][System.IO.Directory]::CreateDirectory($stage)
            foreach ($name in $names) {
                if ($name -eq 'trc.exe') { continue }
                Copy-Item -LiteralPath (Join-Path $extracted $name) -Destination (Join-Path $stage $name)
            }
            # trc is a second name for trace: a hard link where the file system
            # has them, otherwise a copy.
            $program = Join-Path $stage 'trace.exe'
            $alias = Join-Path $stage 'trc.exe'
            try {
                $null = New-Item -ItemType HardLink -Path $alias -Value $program
            }
            catch {
                Write-Verbose "hard link for trc.exe was not created: $($_.Exception.Message)"
            }
            if ((-not (Test-Path -LiteralPath $alias -PathType Leaf)) -or
                ((Get-Item -LiteralPath $alias).Length -ne (Get-Item -LiteralPath $program).Length)) {
                Copy-Item -LiteralPath $program -Destination $alias -Force
            }
            [void][System.IO.Directory]::CreateDirectory($previous)
        }
        catch {
            throw "Trace installer: cannot write to ${target}: $($_.Exception.Message)"
        }

        # A running executable can be renamed but not overwritten, so the old
        # file is moved aside and the staged file is moved into its place.
        $replacing = $true
        foreach ($name in $names) {
            $destination = Join-Path $target $name
            if (Test-Path -LiteralPath $destination) {
                Move-Item -LiteralPath $destination -Destination (Join-Path $previous $name)
                $displaced += $name
            }
            Move-Item -LiteralPath (Join-Path $stage $name) -Destination $destination
            $placed += $name
        }
        $installed = $true
    }
    finally {
        if ($null -ne $archive) { $archive.Dispose() }
        if ($null -ne $previousProtocols) {
            [System.Net.ServicePointManager]::SecurityProtocol = $previousProtocols
        }
        $restored = $true
        if ($replacing -and (-not $installed)) {
            foreach ($name in $placed) {
                try { Remove-Item -LiteralPath (Join-Path $target $name) -Force } catch { $restored = $false }
            }
            foreach ($name in $displaced) {
                try { Move-Item -LiteralPath (Join-Path $previous $name) -Destination (Join-Path $target $name) } catch { $restored = $false }
            }
            if ($restored) {
                Write-Warning 'Trace installer: the installation failed; the previous files were put back.'
            }
            else {
                Write-Warning "Trace rollback needs attention; previous files are preserved in $previous"
            }
        }
        Remove-Item -LiteralPath $work -Recurse -Force -ErrorAction SilentlyContinue
        if ($stage -ne '') { Remove-Item -LiteralPath $stage -Recurse -Force -ErrorAction SilentlyContinue }
        if (($previous -ne '') -and $restored) { Remove-Item -LiteralPath $previous -Recurse -Force -ErrorAction SilentlyContinue }
    }

    if (Test-Path -LiteralPath $previous) {
        Write-Status "The replaced files are still in use by a running program. They were moved to $previous and are removed by a later install."
    }
    # Remove what earlier runs could not delete. Recent directories are left
    # alone because another installer run may still need them.
    $cutoff = (Get-Date).AddMinutes(-10)
    foreach ($leftover in @(Get-ChildItem -LiteralPath $target -Directory -Force -ErrorAction SilentlyContinue)) {
        if (($leftover.Name -like '.trace-old-*') -or ($leftover.Name -like '.trace-install-*')) {
            if ($leftover.LastWriteTime -lt $cutoff) {
                Remove-Item -LiteralPath $leftover.FullName -Recurse -Force -ErrorAction SilentlyContinue
            }
        }
    }

    if ($bundleRequired) { Write-Status 'Installed Brain and Graph companions.' }
    Write-Status ''
    Write-Status "Installed Trace $tag and trc in $target"

    $wanted = Get-ComparablePath -Path $target
    $onPath = $false
    foreach ($entry in @("$env:Path" -split [regex]::Escape([string][System.IO.Path]::PathSeparator))) {
        if ([string]::IsNullOrWhiteSpace($entry)) { continue }
        if ((Get-ComparablePath -Path $entry) -ieq $wanted) { $onPath = $true }
    }
    if ($AddToPath) {
        if (Add-TraceUserPath -Directory $target) {
            Write-Status "Added $target to your user PATH. Terminals opened from now on use it."
        }
        else {
            Write-Status "$target is already on your user PATH."
        }
    }
    if ($onPath) {
        Write-Status 'Verify: trace version'
    }
    else {
        Write-Status 'For this session, run:'
        Write-Status ('  $env:Path = "' + $target + ';$env:Path"')
        if (-not $AddToPath) {
            Write-Status 'To keep it for your user account, run the installer again with -AddToPath.'
        }
        Write-Status 'Then verify: trace version'
    }
    Write-Status 'In a Git repository, start recording with: trace init --agent claude-code'
}

# The try block turns a mistake in the arguments (unknown parameter, missing
# value, stray positional value) into a terminating error. Without it
# PowerShell reports the mistake, installs nothing and still exits with 0.
# The surrounding $( ) keeps the line unparsable until its last character: cut
# anywhere, it runs nothing, not even a program named by its first letters.
$(try { Install-Trace @args } catch { throw })
