import type { ProvisioningToken, Workload } from "@/api/schema";

// Fixtures in the surface's own shapes, with instants relative to now so
// the relative times the screens print are stable.

export const minutesAgo = (m: number) =>
	new Date(Date.now() - m * 60_000).toISOString();
export const hoursFromNow = (h: number) =>
	new Date(Date.now() + h * 3_600_000 + 30_000).toISOString();

let serial = 0;

type Inbound = Workload["sync"]["inbound"];
type Effective = NonNullable<Inbound["effective"]>;

// inbound is the inbound direction of a workload's sync object: the
// kernel enforcing revision effective, committed, against desired. A
// desired revision ahead of the effective one is sent and not yet
// reported unless the options say the agent holds it; zero effective is a
// kernel that enforces no revision. Options override any field of the
// effective state, and a null effective option means none reported; the
// estimate option is the promotion estimate, none when absent.
export function inbound(
	effective: number,
	desired: number,
	options: Partial<Effective> & {
		renderedAt?: string;
		desiredMode?: Workload["mode"];
		reported?: false;
		estimate?: Inbound["promotion_estimate"];
		reconciliation?: Inbound["reconciliation"];
	} = {},
): Inbound {
	const {
		renderedAt,
		desiredMode,
		reported,
		estimate,
		reconciliation,
		...rest
	} = options;
	return {
		reconciliation: reconciliation ?? null,
		desired:
			desired === 0
				? null
				: {
						revision: desired,
						mode: desiredMode ?? "simulation",
						rendered_at: renderedAt ?? minutesAgo(60),
					},
		promotion_estimate: estimate ?? null,
		effective:
			reported === false
				? null
				: {
						reported_at: minutesAgo(1),
						revision: effective,
						mode: effective === 0 ? null : "simulation",
						activated_at: effective === 0 ? null : minutesAgo(90),
						activation: "committed",
						reason: "",
						held_revision: effective,
						sets_behind_floor: [],
						missing_segment_ids: [],
						...rest,
					},
	};
}

export function workload(
	overrides: Partial<Omit<Workload, "sync" | "health">> & {
		sync?: Partial<Workload["sync"]>;
		health?: Partial<Omit<Workload["health"], "credential">> & {
			credential?: Partial<Workload["health"]["credential"]>;
		};
	} = {},
): Workload {
	serial += 1;
	const { sync, health, ...rest } = overrides;
	return {
		id: `0190f2a3-0000-7000-8000-${String(serial).padStart(12, "0")}`,
		hostname: `host-${serial}`,
		labels: { app: "checkout", env: "prod" },
		mode: "visibility",
		enrolled_at: minutesAgo(14 * 24 * 60),
		addresses: ["10.20.4.17"],
		os: {
			family: "linux",
			name: "debian",
			version: "13",
			kernel_version: "6.12",
			architecture: "amd64",
		},
		agent: { version: "0.3.0", capabilities: ["nftables", "conntrack"] },
		listening_services: [],
		lifecycle: "active",
		retired_at: null,
		...rest,
		sync: {
			state: "synced",
			error: "",
			inbound: inbound(4, 4),
			last_snapshot_sent_at: minutesAgo(60),
			last_acked_at: null,
			last_apply_failed_at: null,
			refusal: null,
			...sync,
		},
		health: {
			last_seen_at: minutesAgo(1),
			last_flow_report_at: minutesAgo(1),
			telemetry_live: true,
			dropped_flow_records: 0,
			source_overruns: 0,
			clock_skew: null,
			owned_table: { state: "present", absent_since: null },
			...health,
			credential: {
				state: "renews",
				lifecycle: "valid",
				renewable_until: hoursFromNow(81),
				serial: "1f",
				expires_at: hoursFromNow(9),
				last_renewed_at: null,
				last_error: "",
				last_late_renewal: null,
				last_presented: null,
				...health?.credential,
			},
		},
	};
}

// notActivated is the inbound direction of an agent that holds desired
// and could not activate it on the kernel, which keeps enforcing
// effective: the degraded workload's.
export function notActivated(
	effective: number,
	desired: number,
	reason = "kernel transaction failed",
): Inbound {
	return inbound(effective, desired, {
		activation: "not-activated",
		reason,
		held_revision: desired,
	});
}

// waitingSet is a set a direction waits for, standing for the workloads
// labeled role=db; held is the generation the agent holds.
export function waitingSet(
	id: string,
	floor: number,
	held: number,
): Effective["sets_behind_floor"][number] {
	return {
		set_id: id.padEnd(64, "0"),
		floor,
		held_generation: held,
		peers: {
			kind: "selector",
			selector: { role: ["db"] },
			address_group: null,
			prefixes: [],
		},
	};
}

export function token(
	overrides: Partial<ProvisioningToken> = {},
): ProvisioningToken {
	serial += 1;
	return {
		id: `7f000000-0000-4000-8000-${String(serial).padStart(12, "0")}`,
		prefix: "iw_Qm8x",
		name: `token-${serial}`,
		labels: { app: "checkout", env: "prod" },
		state: "valid",
		created_at: minutesAgo(3 * 24 * 60),
		expires_at: hoursFromNow(19 * 24),
		revoked_at: null,
		use_count: 42,
		last_used_at: minutesAgo(3 * 24 * 60),
		...overrides,
	};
}

type Pass = NonNullable<Inbound["reconciliation"]>;

// passCounts are a pass's counts in the order the surface sends them,
// zero unless given.
export function passCounts(given: Record<string, number> = {}): Pass["counts"] {
	return [
		"examined",
		"retained",
		"skipped_system",
		"skipped_ambiguous",
		"revoked",
		"revocations_failed",
		"deletions_attempted",
		"deletions_succeeded",
		"deletions_failed",
	].map((name) => ({ name, value: given[name] ?? 0 }));
}

// passCases are the reconciliation passes the read model's shared cases
// report (internal/readmodel/readmodeltest/sync_cases.go), against
// revision 4, a finished pass having run 1250 ms ending 48 s ago (clear of
// the second's edge, so a slow test still reads 48 s): pending,
// running, complete with its counts, cut short at its scan limit, failed
// to read the connections, and none reported.
export function passCases(): { name: string; pass: Pass | null }[] {
	const started = new Date(Date.now() - 50_000).toISOString();
	const finished = new Date(Date.now() - 48_300).toISOString();
	const ran = (p: Partial<Pass>): Pass => ({
		state: "complete",
		revision: 4,
		started_at: started,
		finished_at: finished,
		duration_ms: 1250,
		reason: "",
		counts: passCounts(),
		...p,
	});
	return [
		{
			name: "pending",
			pass: ran({
				state: "pending",
				started_at: null,
				finished_at: null,
				duration_ms: null,
			}),
		},
		{
			name: "running",
			pass: ran({ state: "running", finished_at: null, duration_ms: null }),
		},
		{
			name: "complete",
			pass: ran({
				counts: passCounts({
					examined: 120,
					retained: 101,
					skipped_ambiguous: 4,
					revoked: 12,
					revocations_failed: 1,
					deletions_attempted: 2,
					deletions_succeeded: 2,
				}),
			}),
		},
		{
			name: "scan incomplete",
			pass: ran({
				state: "incomplete",
				reason:
					"the scan was cut short at its limit: 1000 of 1500 tracked connections judged",
				counts: passCounts({
					examined: 1000,
					retained: 990,
					skipped_system: 2,
					skipped_ambiguous: 1,
					revoked: 7,
				}),
			}),
		},
		{
			name: "failed",
			pass: ran({
				state: "incomplete",
				reason:
					"reading the tracked connections: netlink receive: operation not permitted",
			}),
		},
		{ name: "none reported", pass: null },
	];
}
