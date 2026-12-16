# Windows agent preview

Experimental lab-only discovery agent. No firewall rules are installed and no
policy is acknowledged as enforced. Inbound flow visibility is an explicit opt-in
preview using existing Windows Filtering Platform audit events.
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
credential storage; WFP user-mode policy backend and read-back; higher fidelity event-based flow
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
No policy is installed. Flow reporting remains disabled unless explicitly enabled as below.

## Experimental inbound flow visibility (Windows audit events)

This is a read-only, opt-in WFP audit source, not a packet capture driver or a
complete ETW flow implementation. The agent subscribes through the native
Windows Event Log API to new Security event 5156 records from
Microsoft-Windows-Security-Auditing. It does not change firewall rules, audit
policy, log settings, privileges, or Windows services to obtain the events.

Use an authorized, isolated lab Windows host with successful Filtering Platform
Connection auditing already enabled by the administrator's approved audit
policy. Microsoft documents high event volume for this audit subcategory;
do not enable it across production machines merely for this experiment.
Check the effective configuration from an elevated PowerShell:

    auditpol /get /subcategory:"{0CCE9226-69AE-11D9-BED3-505054503030}"

The result must include Success auditing. Read access to the Security channel
and audit policy is also required. If it is unavailable, coordinate the lab's
audit configuration with the responsible administrator. The agent never
changes it.

Stop the old daemon, replace the binary, and reuse the enrolled state:

    .\nolateral-agent-windows.exe daemon --server controller.example:PORT --state-dir "$env:ProgramData\NoLateral\Agent" --windows-flow-audit

Expect `Windows WFP audit flow source subscribed`. Generate authorized traffic
from another lab host to an already available TCP service on the Windows
machine. The existing OS firewall must allow it. For example, from a separate
Windows lab host, Test-NetConnection to the Windows machine on an existing
approved listening port. No new listener or firewall exception is required.
After the controller's flow aggregation window (normally 60 seconds), check
the `flow window reported` log (including accepted count), Inbound flows and
Flow Map. Refresh the console if necessary.

Supported scope: new inbound TCP/UDP unicast authorization observations with
one identifiable local address; IPv4 and global-unicast IPv6. Same-host,
loopback, multicast, other protocols and outbound events are excluded.
Events are oriented using local addresses and classified OBSERVED, never as
NoLateral policy verdicts. The count represents authorization observations,
not verified unique completed connections; repeated authorization can
overcount. UDP is connectionless. Bytes are unavailable (zero on the existing
wire format), packet counts are unavailable, and times are collection times.
No historic replay or preexisting-connection inventory is performed.
The executable basename is taken from the event, not looked up by PID later.

The source detects subscription errors and missing/disabled audit policy,
retries, and reports known evidence gaps with the existing unspecified wire
source, to remain compatible with the controller. Coverage cannot be proven
complete: audit log retention, per-user audit policy, duplicate authorization,
unobserved event loss, interface changes, and reporting delay are limitations.
Do not use this preview as the basis for simulation promotion or enforcement.

The existing bounded aggregator and reporter are reused, with a separate
outbound authenticated flow RPC. No controller upgrade is intended.
The management connectivity invariant in docs/design/management-connectivity-invariant.md
remains mandatory; this source never modifies traffic.

To disable flow collection, remove --windows-flow-audit on the next daemon
start. The Windows service accepts the same optional daemon flag; test in
foreground first. Enrollment and inventory still work without it.
