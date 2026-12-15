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
placeholders. Stop with Ctrl+C. There is no service installer yet.

Validation: verify the Windows workload appears with the correct hostname,
IP addresses and architecture; check heartbeats and reconnect; verify no
policy appears committed and no firewall rules change. Verify credential
renewal and the controller's handling of refusals before expanding scope.

Next: native Windows SCM integration; IP Helper inventory; secure Windows
credential storage; WFP user-mode policy backend and read-back; flow
collection and evidence-gap reporting. Windows builds and integration
must be tested before release.
