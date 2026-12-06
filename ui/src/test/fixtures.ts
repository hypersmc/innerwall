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
	} = {},
): Inbound {
	const { renderedAt, desiredMode, reported, estimate, ...rest } = options;
	return {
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
