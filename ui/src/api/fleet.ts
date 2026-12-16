import { type Query, request, withQuery } from "./client";
import type {
	AddressGroup,
	EvidenceGaps,
	FlowsPage,
	LabelMap,
	Labels,
	Lifecycle,
	MintedToken,
	MintTokenRequest,
	ModeChangeAck,
	ModeChangeRequest,
	ProvisioningToken,
	RenderedPolicy,
	ResendSnapshotAck,
	RetirementAck,
	Rollup,
	RollupGrouping,
	Verdict,
	Workload,
	WorkloadCounts,
	WorkloadsPage,
} from "./schema";

// The fleet, workload, flow, and token endpoints the console reads and
// writes. Each function is one request against the public surface; the
// screens hold no other path to the control plane (ADR-0007).

export interface WorkloadFilter {
	// label is the domain's selector form: `key=value` requirements,
	// ANDed across keys and ORed within one key.
	label?: readonly string[];
	sync_state?: Workload["sync"]["state"];
	mode?: Workload["mode"];
	// lifecycle lists the active fleet (the default) or the retired
	// workloads, never both.
	lifecycle?: Lifecycle;
}

export function listWorkloads(
	filter: WorkloadFilter,
	cursor?: string,
	limit?: number,
): Promise<WorkloadsPage> {
	return request("GET", withQuery("/workloads", { ...filter, cursor, limit }));
}

// countWorkloads is the active fleet's size, in total and in each sync
// state, and the retired workloads beside it, counted by the control
// plane in one read.
export function countWorkloads(): Promise<WorkloadCounts> {
	return request("GET", "/workloads/counts");
}

export function getWorkload(id: string): Promise<Workload> {
	return request("GET", `/workloads/${encodeURIComponent(id)}`);
}

// getWorkloadLabels is a workload's labels as the resource a label edit
// is conditioned on, with their version.
export function getWorkloadLabels(id: string): Promise<Labels> {
	return request("GET", `/workloads/${encodeURIComponent(id)}/labels`);
}

// putWorkloadLabels replaces a workload's labels with a complete set,
// conditioned on the version they were read at: a set changed since is
// refused with its current version, never overwritten. The control plane
// admits the set through the label grammar and renders the change.
export function putWorkloadLabels(
	id: string,
	labels: LabelMap,
	version: string,
): Promise<Labels> {
	return request(
		"PUT",
		`/workloads/${encodeURIComponent(id)}/labels`,
		{ labels },
		{ "If-Match": `"${version}"` },
	);
}

export function getRenderedPolicy(id: string): Promise<RenderedPolicy> {
	return request("GET", `/workloads/${encodeURIComponent(id)}/rendered-policy`);
}

export function resendSnapshot(id: string): Promise<ResendSnapshotAck> {
	return request(
		"POST",
		`/workloads/${encodeURIComponent(id)}/resend-snapshot`,
	);
}

// retireWorkload retires a workload, one way: refused as not found for
// an id nothing is registered under, and as already retired with the
// instant it was.
export function retireWorkload(id: string): Promise<RetirementAck> {
	return request("POST", `/workloads/${encodeURIComponent(id)}/retire`);
}

export function createModeChange(
	body: ModeChangeRequest,
): Promise<ModeChangeAck> {
	return request("POST", "/mode-changes", body);
}

export interface FlowFilter {
	workload: string;
	direction?: "inbound" | "outbound";
	from?: string;
	to?: string;
	verdict?: Verdict;
	// peer is one stored peer key: a workload id, an address group id,
	// or a bare address.
	peer?: string;
	// service is `<protocol>/<port>`, or `icmp`.
	service?: string;
}

export function listFlows(
	filter: FlowFilter,
	cursor?: string,
): Promise<FlowsPage> {
	return request("GET", withQuery("/flows", { ...filter, cursor }));
}

export function getRollup(
	query: Query & { group_by: RollupGrouping },
): Promise<Rollup> {
	return request("GET", withQuery("/flows/rollup", query));
}

// GapFilter scopes the evidence gaps read: a range, and one workload or
// label requirements (or neither, every workload).
export interface GapFilter {
	from?: string;
	to?: string;
	workload?: string;
	label?: readonly string[];
	limit?: number;
}

export function getGaps(filter: GapFilter): Promise<EvidenceGaps> {
	return request("GET", withQuery("/flows/gaps", { ...filter }));
}

export function listAddressGroups(): Promise<{
	address_groups: AddressGroup[];
}> {
	return request("GET", "/address-groups");
}

export function listProvisioningTokens(): Promise<{
	tokens: ProvisioningToken[];
}> {
	return request("GET", "/provisioning-tokens");
}

export function mintProvisioningToken(
	body: MintTokenRequest,
): Promise<MintedToken> {
	return request("POST", "/provisioning-tokens", body);
}

export function revokeProvisioningToken(id: string): Promise<void> {
	return request("DELETE", `/provisioning-tokens/${encodeURIComponent(id)}`);
}
