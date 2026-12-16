# Windows agent preview

Experimental lab-only discovery agent. No firewall rules are installed and no
policy is acknowledged as enforced. TCP flow visibility is an explicit opt-in
preview using native real-time Event Tracing for Windows (ETW).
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
credential storage; WFP user-mode policy backend and read-back; TCP byte correlation, UDP direction correlation and further flow
coverage and evidence-gap reporting. Windows builds and integration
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

## Experimental native ETW TCP flow visibility

This replaces the retired Security Event Log flow collector. It does not
read Security Event ID 5156, query or change audit policy, install a driver,
capture packet payloads, or change any firewall rule. It starts a dedicated
real-time system logger session named NoLateral-Network-ETW with the
TCP/IP system trace flag, not the shared NT Kernel Logger. No ETL file is
written. An existing session with that name is not taken over or stopped.
Normal agent shutdown waits for its own session to be stopped.

Run in an authorized elevated Windows x64 lab environment. The session
requires native ETW permissions and an available system-logger slot.
The preview validates the Win64 structure layout before native calls.

Stop the old daemon, replace the binary, and reuse the enrolled state:

    .\nolateral-agent-windows.exe daemon --server controller.example:PORT --state-dir "$env:ProgramData\NoLateral\Agent" --windows-flow-etw

Do not use the removed --windows-flow-audit flag. Windows audit policy is
not required. If a local audit setting was changed solely for the earlier
experiment, restore the original approved setting through your normal
administrative process.

Expect `Windows ETW network source started` and every five seconds
`Windows ETW network progress` with tcp_events, udp_events, tcp_accepts,
observations, queue_dropped, unsupported_events, unoriented,
etw_events_lost and etw_buffers_lost.

Generate an authorized TCP connection from another lab machine to an
existing approved service on the agent machine. An outbound test from
the agent to its controller should increase tcp_events but not create
an inbound flow. After the configured aggregation window (normally
60 seconds), check `flow window reported`, its accepted count, and the
workload's Inbound flows / Flow Map. No firewall exception is required.
Stop the daemon normally and verify its own ETW session is gone:

    logman query NoLateral-Network-ETW -ets

If a crash leaves an orphan, inspect the session first; an administrator
may stop the confirmed orphan of this agent by that exact name before
retrying. Never stop other tracing sessions.

### Optional outbound preview

Only after CI passes, enable `--outbound-visibility-preview` on the upgraded
lab controller's serve command. Restart the enrolled Windows agent with both
`--windows-flow-etw` and `--windows-flow-outbound`. No re-enrollment is needed.
The agent requires positive controller capability negotiation on Sync and
ReportFlows before outbound records can be sent. A legacy controller remains
inbound-only. Connect events observed while Sync is disconnected are not
reported; this is a known coverage limitation.

Generate an authorized TCP connection to a lab service, preferably also to
an unmanaged destination. After the aggregation window, check outbound
observations in the logs and Outbound flows and Flow Map in the console.
Verify that controller heartbeats and inbound evidence remain intact. Disable
the agent flag first and then the controller flag to end the preview.
Neither flag installs firewall rules or enables outbound enforcement.

### Scope and limits

- Reports classic version-2 TcpIp Accept (IPv4/IPv6) events with exactly
  one identified local endpoint, as OBSERVED, not a policy verdict.
  Locally initiated Connect events are not reported as inbound.
- UDP provider counts remain diagnostic by default. An explicit lab-only
  UDP preview is available below.
- Newly accepted TCP connections and, when explicitly enabled and negotiated,
  locally initiated TCP Connect events are reported. Pre-existing TCP
  sessions, rejected connections, byte counts and packet counts are
  not covered. The wire byte count is zero (unavailable), not a
  measurement of traffic volume. Timestamps are collection times.
- Process names are best effort from the payload PID; a process may have
  exited or been replaced by the time its image is queried.
- Callback work is bounded and nonblocking: a 4,096-tuple queue, 64 KiB
  requested ETW buffers with maximum 64 (OS may adjust these), and the
  existing bounded aggregator and reporter. Session and queue losses
  and unsupported TCP events are reported as known evidence gaps.
  The current controller wire source is unspecified. The preview
  does not guarantee complete coverage and is not suitable as a
  basis for simulation promotion or enforcement.
- Management sync and telemetry use separate authenticated connections.
  The management connectivity invariant remains mandatory.
- No protobuf contract change or database migration is needed. The outbound
  preview requires an upgraded controller binary.

References: Microsoft Learn, Configuring and Starting a SystemTraceProvider
Session, EVENT_TRACE_PROPERTIES, TcpIp, TcpIp_TypeGroup2 and
TcpIp_TypeGroup4. The Win64 decoder and ABI assumptions require native
Windows runtime validation on supported builds.

### Optional UDP conversation preview

Enable `--windows-flow-udp` alongside `--windows-flow-etw` and, for outbound
visibility, `--windows-flow-outbound`. No controller upgrade is required
if negotiated outbound TCP already works. For inbound UDP, additionally
specify approved local service ports, e.g.
`--windows-udp-inbound-ports 53535` for an existing authorized lab service.
This does not open ports or change firewall rules.

UDP has no connection establishment handshake. The tracker remembers both
directions of a local/remote IP and port tuple for two minutes of inactivity.
The first observed send on a non-designated local service port is inferred
outbound; a first observed receive on a designated service port is inferred
inbound. Other receive-first tuples and send-first tuples on designated
service ports are remembered but not reported. There is a 30-second warmup
after startup or detected UDP/ETW loss; tuples observed during warmup are
not classified later unless idle-expired. Delayed responses, event ordering,
port reuse and loss can still make inference inaccurate. Do not use this
preview as policy evidence or as proof of the actual initiator.

One record contribution counts one inferred conversation episode, not one
packet or a confirmed connection. Byte count is unavailable (zero).
No packet contents are read. The separate UDP callback queue is bounded
to 4096 entries; conversation state is capped at 16384 tuples, with
no live-entry eviction. Queue/decoder/capacity losses are reported as
evidence gaps. Unsupported protocols, multicast, loopback and ambiguous
local endpoints are not reported. Process lookup occurs only for a new
reported conversation, best effort as for TCP.

Watch udp_inbound_observations, udp_outbound_observations,
udp_unknown_direction, udp_queue_dropped, udp_unsupported_events,
udp_capacity_dropped and udp_tracked. After warmup, create a fresh UDP
conversation with a permitted DNS server or lab service; verify the reply
does not create an inbound record. Verify inbound separately on an
explicitly configured approved service port. Native Windows runtime
validation is still required.
