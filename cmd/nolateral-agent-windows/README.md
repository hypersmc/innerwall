# Windows agent preview

Experimental lab-only discovery agent. No firewall rules are installed, no
network flows are collected, and no policy is acknowledged as enforced.
Do not deploy to production or count these hosts as protected.

Build from the repository root with its required Go toolchain:

    go test ./cmd/nolateral-agent-windows
    GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o nolateral-agent-windows.exe ./cmd/nolateral-agent-windows

For a native Windows build use PowerShell:

    go build -o nolateral-agent-windows.exe ./cmd/nolateral-agent-windows

In an elevated PowerShell on an isolated test VM, create a NEW private
state directory (do not reuse an existing directory). Restrict its NTFS
ACL before enrollment. This example uses well-known SIDs to avoid
localized group names.

    $state = Join-Path $env:ProgramData 'NoLateral\Agent'
    if (Test-Path $state) { throw 'Use a new private state directory for this preview' }
    New-Item -ItemType Directory -Path $state -Force -ErrorAction Stop | Out-Null
    icacls $state /inheritance:r /grant:r '*S-1-5-18:(OI)(CI)F' '*S-1-5-32-544:(OI)(CI)F'
    if ($LASTEXITCODE -ne 0) { throw 'ACL setup failed; do not enroll' }
    icacls $state

Verify the directory and its parents are not reparse points or writable
by untrusted users. The preview does not validate effective NTFS ACLs
itself; Unix permission bits in the shared credential store do not
provide Windows ACL security.

Set NOLATERAL_TOKEN from a trusted source in the current process, then
enroll using the controller's actual gRPC address and out-of-band CA:

    .\nolateral-agent-windows.exe enroll --server controller.example:PORT --bootstrap-ca C:\path\ca.crt --state-dir $state
    Remove-Item Env:NOLATERAL_TOKEN
    .\nolateral-agent-windows.exe daemon --server controller.example:PORT --state-dir $state

Use a dedicated lab enrollment token. Controller address and port are
placeholders. Stop the interactive daemon with Ctrl+C before starting the service.

Validation: verify the Windows workload appears with the correct hostname,
IP addresses and architecture; check heartbeats and reconnect; verify no
policy appears committed and no firewall rules change. Verify credential
renewal and the controller's handling of refusals before expanding scope.

Next: secure Windows
credential storage; WFP user-mode policy backend and read-back; flow
collection and evidence-gap reporting. Windows builds and integration
must be tested before release.

## Native Windows service (lab only)

Use an isolated, authorized Windows test environment. Follow existing
application-control and antivirus requirements; do not bypass them.
Verify interactive enrollment and communication before registering a
service. Deploy the reviewed binary to an administrator-controlled
directory such as Program Files, not a user-writable location.
The directory, executable and state directory must not be writable by
untrusted users. The preview does not validate their effective ACLs.

From elevated PowerShell, with the enrolled state directory already
prepared as described above and the binary already deployed:

    $exe = Join-Path $env:ProgramFiles 'NoLateral\nolateral-agent-windows.exe'
    $state = Join-Path $env:ProgramData 'NoLateral\Agent'
    $server = 'controller.example:PORT'
    & $exe register-event-source
    if ($LASTEXITCODE -ne 0) { throw 'Event source registration failed' }
    $binaryPath = '"{0}" service --server "{1}" --state-dir "{2}"' -f $exe, $server, $state
    New-Service -Name NoLateralAgent -DisplayName 'NoLateral Agent (Preview)' -BinaryPathName $binaryPath -StartupType Manual
    Start-Service NoLateralAgent
    Get-Service NoLateralAgent
    Get-WinEvent -FilterHashtable @{LogName='Application'; ProviderName='NoLateralAgent'} -MaxEvents 20

The service runs as LocalSystem by default; this lab choice matches the
restricted state directory above. It does not need a provisioning token
in the service command line. Do not start it alongside a foreground agent
using the same credential. Once startup, heartbeat, stop and restart are
verified, an administrator can opt in to Automatic startup:

    Set-Service NoLateralAgent -StartupType Automatic

To remove the service registration without deleting enrolled credentials:

    Stop-Service NoLateralAgent
    sc.exe delete NoLateralAgent

Event source registration is separate; keep it if retaining logs or
reinstalling. The service remains discovery-only and makes no firewall
changes. A Running SCM status indicates local startup, not successful
controller connection; check the controller and event log as well.

## Listening-service inventory

The Windows agent now reads the native IP Helper TCP listening tables
and bound UDP endpoints for IPv4 and IPv6. It resolves process image
paths with query-only process access when permitted. OS build information
is obtained with RtlGetVersion. The agent reports through the existing
inventory messages immediately after HelloAck (if inventory is enabled),
then on the normal controller interval (300 seconds by default). The agent
logs `inventory report sent` with the trigger and service count after each
successful local stream send. This is not a server-side storage acknowledgement.
If the controller still shows zero services, refresh the workload page and
check the controller logs for errors recording listening services.

Use the local diagnostic without connecting or enrolling:

    .\nolateral-agent-windows.exe inventory

Compare with Get-NetTCPConnection -State Listen and Get-NetUDPEndpoint
on the same machine. The protocol represents one entry per protocol and
port; IPv4/IPv6 duplicates are combined, and conflicting process owners
are left unattributed. UDP endpoints include ephemeral client sockets.
Process ownership is best effort; protected processes, PID reuse and
exiting processes can limit attribution. A failed native table query
is logged and the remaining tables are reported. This is a snapshot,
not a traffic history or proof that a port is reachable.

Existing enrolled hosts do not need a new token. Stop the old daemon,
replace the binary, then start with the same server and state directory.
No policy is installed and no actual flows are reported in this preview.
