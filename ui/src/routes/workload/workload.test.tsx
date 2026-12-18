import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import type { EvidenceGap, Flow, RenderedPolicy, Rollup, Workload } from "@/api/schema";
import {
	hoursFromNow,
	inbound,
	minutesAgo,
	passCases,
	waitingSet,
	workload,
} from "@/test/fixtures";
import {
	chip,
	gapsOf,
	mockSurface,
	problem,
	type Route,
	renderApp,
	signedIn,
} from "@/test/harness";
import { gap } from "@/test/review";

const db = workload({
	hostname: "db-1",
	labels: { env: "prod", role: "db" },
	mode: "simulation",
	listening_services: [
		{
			protocol: "tcp",
			port: 5432,
			process_name: "postgres",
			process_path: "/usr/lib/postgresql/16/bin/postgres",
		},
		{
			protocol: "tcp",
			port: 9100,
			process_name: "node_exporter",
			process_path: "/usr/local/bin/node_exporter",
		},
		{
			protocol: "udp",
			port: 5353,
			process_name: "avahi-daemon",
			process_path: "/usr/sbin/avahi-daemon",
		},
	],
	sync: {
		state: "degraded",
		inbound: inbound(41, 42, {
			renderedAt: minutesAgo(4),
			activation: "not-activated",
			reason:
				"nft: Error: Could not process rule: set nolateral_peers_r7 exceeds element limit (4096)",
			held_revision: 42,
		}),
		last_acked_at: minutesAgo(90),
		last_apply_failed_at: minutesAgo(4),
		error:
			"nft: Error: Could not process rule: set nolateral_peers_r7 exceeds element limit (4096)",
		last_snapshot_sent_at: null,
	},
	health: {
		dropped_flow_records: 42,
		credential: {
			state: "renewal-failed",
			last_error: "renewal refused: authority unreachable",
		},
	},
});

const rule = "aa5b70e7-40c0-4c80-b418-d369e7f5a628";
const policy: RenderedPolicy = {
	workload: { id: db.id, hostname: db.hostname, labels: db.labels },
	version: 42,
	mode: "simulation",
	rendered_at: minutesAgo(4),
	terminal_verdict: "would_block",
	rules: [
		{
			id: `${rule}/tcp`,
			authored_rule_id: rule,
			ruleset: {
				id: "7fbebf19-b959-4f42-8194-b63c5db61219",
				name: "web-to-db",
			},
			description: "postgres from web",
			created_at: minutesAgo(3 * 24 * 60),
			updated_at: minutesAgo(2 * 60),
			protocol: "tcp",
			ports: [{ start: 5432, end: 5432 }],
			peer_cidrs: ["10.0.0.10/32", "10.0.0.11/32"],
			sets: [
				{
					id: "a4c9e0f1b2d3a4c9e0f1b2d3a4c9e0f1b2d3a4c9e0f1b2d3a4c9e0f1b2d3a4c9",
					generation: 7,
					peers: {
						kind: "selector",
						selector: { role: ["web"] },
						address_group: null,
						prefixes: [],
					},
				},
			],
			verdict: "allowed",
		},
		{
			id: "0d9c11aa-0000-4000-8000-000000000001/tcp",
			authored_rule_id: "0d9c11aa-0000-4000-8000-000000000001",
			ruleset: null,
			description: "",
			created_at: null,
			updated_at: null,
			protocol: "tcp",
			ports: [],
			peer_cidrs: ["10.40.0.0/16"],
			sets: [],
			verdict: "allowed",
		},
	],
};

let flowId = 0;
function flow(overrides: Partial<Flow>): Flow {
	flowId += 1;
	return {
		id: flowId,
		window_start: minutesAgo(65),
		window_end: minutesAgo(60),
		peer: {
			kind: "workload",
			workload_id: "01a0d588-f03f-7c14-933a-b0f6bed93770",
			name: "web-1",
			labels: { role: "web" },
		},
		src_address: "10.0.0.10",
		dst_address: "10.0.0.20",
		service: { protocol: "tcp", port: 5432 },
		direction: "inbound",
		verdict: "allowed",
		rule: { id: `${rule}/tcp`, authored_rule_id: rule, protocol: "tcp" },
		connection_count: 22910,
		byte_count: 1000,
		first_seen: minutesAgo(65),
		last_seen: minutesAgo(1),
		process_name: "postgres",
		...overrides,
	};
}

const allowed = flow({});
const office = flow({
	verdict: "would_block",
	rule: null,
	src_address: "192.0.2.7",
	peer: {
		kind: "group",
		address_group_id: "dae0e910-3b78-4071-8980-60d76ff60010",
		name: "office",
		labels: {},
	},
	connection_count: 14,
});
const stranger = flow({
	verdict: "would_block",
	rule: null,
	src_address: "198.51.100.7",
	peer: { kind: "address", address: "198.51.100.7", labels: {} },
	service: { protocol: "tcp", port: 22 },
	process_name: undefined,
	connection_count: 9,
});

function rollup(
	groups: {
		service?: { protocol: "tcp" | "udp" | "icmp"; port: number };
		conns: number;
	}[],
	flowCount: number,
) {
	return {
		from: minutesAgo(14 * 24 * 60),
		to: minutesAgo(0),
		effective_from: null,
		effective_to: null,
		group_by: ["dst", "service"],
		groups: groups.map((g) => ({
			keys: { service: g.service },
			flow_count: 1,
			connection_count: g.conns,
			byte_count: 0,
			first_seen: minutesAgo(60),
			last_seen: minutesAgo(1),
		})),
		group_count: groups.length,
		truncated: false,
		totals: { flow_count: flowCount, connection_count: 0, byte_count: 0 },
	};
}

// observedAllowed is one allowed peer-and-service group over covered
// windows: the least traffic a review can have observed.
const observedAllowed = {
	...rollup([], 1),
	effective_from: minutesAgo(120),
	effective_to: minutesAgo(60),
	group_by: ["peer", "service"],
	groups: [
		{
			keys: {
				peer: { kind: "address", address: "10.0.4.9", labels: {} },
				service: { protocol: "tcp", port: 5432 },
			},
			workload_count: 1,
			flow_count: 1,
			connection_count: 1,
			byte_count: 60,
			first_seen: minutesAgo(90),
			last_seen: minutesAgo(90),
		},
	],
	group_count: 1,
	totals: { flow_count: 1, connection_count: 1, byte_count: 60 },
};

function surface(
	opts: {
		workload?: () => Workload;
		flows?: (q: URLSearchParams) => {
			flows: Flow[];
			next_cursor: string | null;
		};
		extra?: Route[];
		gaps?: EvidenceGap[];
		// The review's allowed peer-and-service rollup covers a window:
		// traffic was recorded in simulation in the range.
		observed?: boolean;
		attack?: Rollup;
		blast?: Rollup;
	} = {},
) {
	return mockSurface([
		{
			method: "GET",
			path: "/api/v1/flows/gaps",
			reply: (_b, q) => ({ status: 200, json: gapsOf(opts.gaps ?? [], q) }),
		},
		signedIn,
		{
			method: "GET",
			path: "/api/v1/workloads",
			reply: { status: 200, json: { workloads: [db], next_cursor: null } },
		},
		{
			method: "GET",
			path: "/api/v1/rulesets",
			reply: { status: 200, json: { rulesets: [], state_version: "0" } },
		},
		{
			method: "GET",
			path: `/api/v1/workloads/${db.id}`,
			reply: () => ({ status: 200, json: opts.workload?.() ?? db }),
		},
		{
			method: "GET",
			path: `/api/v1/workloads/${db.id}/rendered-policy`,
			reply: { status: 200, json: policy },
		},
		{
			method: "GET",
			path: "/api/v1/flows",
			reply: (_b, q) => ({
				status: 200,
				json: {
					workload: { id: db.id, hostname: "db-1", labels: db.labels },
					from: q.get("from"),
					to: minutesAgo(0),
					...(opts.flows?.(q) ?? {
						flows: [allowed, office, stranger],
						next_cursor: null,
					}),
				},
			}),
		},
		{
			method: "GET",
			path: "/api/v1/flows/rollup",
			reply: (_b, q) => {
				const v = q.get("verdict");
				if (q.get("group_by") === "peer,service" && q.get("direction") === "inbound" && !v) {
					return { status: 200, json: opts.attack ?? { ...rollup([], 0), group_by: ["peer", "service"] } };
				}
				if (q.get("group_by") === "peer,service" && q.get("direction") === "outbound" && !v) {
					return { status: 200, json: opts.blast ?? { ...rollup([], 0), group_by: ["peer", "service"] } };
				}
				if (q.get("direction") === "outbound" && q.get("group_by") === "rule") {
					return { status: 200, json: rollup([], 10) };
				}
				if (q.get("group_by") === "dst,service") {
					return {
						status: 200,
						json:
							v === "would_block"
								? rollup(
										[{ service: { protocol: "tcp", port: 9100 }, conns: 1190 }],
										1,
									)
								: rollup(
										[
											{
												service: { protocol: "tcp", port: 5432 },
												conns: 435_120,
											},
											{ service: { protocol: "tcp", port: 9100 }, conns: 1190 },
										],
										3,
									),
					};
				}
				if (
					opts.observed &&
					q.get("group_by") === "peer,service" &&
					v === "allowed"
				) {
					return { status: 200, json: observedAllowed };
				}
				const counts: Record<string, number> = {
					allowed: 4,
					would_block: 2,
					observed: 1,
					blocked: 0,
				};
				return {
					status: 200,
					json: rollup([], v ? (counts[v] ?? 0) : 7),
				};
			},
		},
		...(opts.extra ?? []),
	]);
}

describe("workload detail", () => {
	it("shows actual outbound destinations separately from inbound peers without policy verdicts", async () => {
		const base = observedAllowed.groups[0]!;
		const external = { kind: "address" as const, address: "203.0.113.8", labels: {} };
		const managed = { kind: "workload" as const, workload_id: "01a0d588-f03f-7c14-933a-b0f6bed93770", name: "web-1", labels: {} };
		const groups: Rollup["groups"] = [
			{ ...base, keys: { peer: external, service: { protocol: "tcp", port: 443 } }, connection_count: 21 },
			{ ...base, keys: { peer: external, service: { protocol: "udp", port: 53 } }, connection_count: 9 },
			{ ...base, keys: { peer: managed, service: { protocol: "tcp", port: 8080 } }, connection_count: 4 },
		];
		const { calls } = surface({
			blast: { ...observedAllowed, group_by: ["peer", "service"], groups, group_count: 203, truncated: true, totals: { flow_count: 203, connection_count: 999, byte_count: 0 } },
			gaps: [gap(db, 30, 29)],
		});
		renderApp(`/workloads/${db.id}/protection`);
		const blast = await screen.findByRole("region", { name: "Outbound protection support" });
		const graph = await within(blast).findByRole("figure", { name: "Outbound traffic diagram" });
		expect(graph).toHaveTextContent("Observed destination identities≥2");
		expect(graph).toHaveTextContent("203.0.113.8Address · 30 connections");
		expect(blast).toHaveTextContent("Reported outbound connections999");
		expect(blast).toHaveTextContent("Destination counts are lower bounds");
		await waitFor(() => expect(blast).toHaveTextContent("Gaps are workload-wide"));
		await userEvent.click(within(graph).getByRole("button", { name: /203.0.113.8/ }));
		const table = within(blast).getByRole("table", { name: "Observed outbound services" });
		expect(table).toHaveTextContent("TCP 443");
		expect(table).toHaveTextContent("UDP 53");
		expect(table).not.toHaveTextContent("web-1");
		expect(table).not.toHaveTextContent("Desired rule matches");
		expect(table).not.toHaveTextContent("Draft rule matches");
		await userEvent.click(within(blast).getByRole("button", { name: "All destinations" }));
		expect(table).toHaveTextContent("web-1");
		expect(screen.getByRole("region", { name: "Attack Surface" })).not.toHaveTextContent("203.0.113.8");
		const outboundQueries = () => calls.map(c => new URL(c.path, "http://console.test").searchParams).filter(q => q.get("group_by") === "peer,service" && q.get("direction") === "outbound");
		expect(outboundQueries()[0]?.get("workload")).toBe(db.id);
		expect(outboundQueries()[0]?.get("limit")).toBe("200");
		const prior = outboundQueries().length;
		await userEvent.click(screen.getByRole("button", { name: "Refresh agent and desired state" }));
		await waitFor(() => expect(outboundQueries().length).toBeGreaterThan(prior));
		expect(calls.every(c => c.method === "GET")).toBe(true);
	});

	it("uses bounded real peer/service evidence, filters by peer, and compares service rules without claiming admission", async () => {
		const base = observedAllowed.groups[0]!;
		const web = { kind: "workload" as const, workload_id: "01a0d588-f03f-7c14-933a-b0f6bed93770", name: "web-1", labels: {} };
		const address = { kind: "address" as const, address: "192.0.2.7", labels: {} };
		const groups: Rollup["groups"] = [
			{ ...base, keys: { peer: web, service: { protocol: "tcp", port: 5432 } }, connection_count: 12 },
			{ ...base, keys: { peer: web, service: { protocol: "udp", port: 5353 } }, connection_count: 5 },
			{ ...base, keys: { peer: address, service: { protocol: "tcp", port: 9100 } }, connection_count: 2 },
		];
		const { calls } = surface({
			attack: { ...observedAllowed, group_by: ["peer", "service"], groups, group_count: 201, truncated: true, totals: { flow_count: 201, connection_count: 300, byte_count: 0 } },
			gaps: [gap(db, 30, 29)],
		});
		renderApp(`/workloads/${db.id}/protection`);
		const attack = await screen.findByRole("region", { name: "Attack Surface" });
		const graph = await within(attack).findByRole("figure", { name: "Inbound traffic diagram" });
		expect(graph).toHaveTextContent("Observed peer identities≥2");
		expect(graph).toHaveTextContent("web-1Workload · 17 connections");
		expect(attack).toHaveTextContent("Partial analysis");
		await waitFor(() => expect(attack).toHaveTextContent("Known evidence gaps"));
		await userEvent.click(within(graph).getByRole("button", { name: /web-1/ }));
		const table = within(attack).getByRole("table", { name: "Observed inbound services" });
		expect(table).toHaveTextContent("TCP 5432");
		expect(table).toHaveTextContent("UDP 5353");
		expect(table).not.toHaveTextContent("192.0.2.7");
		const tcp = within(table).getByText(/TCP 5432/).closest("tr")!;
		await waitFor(() => expect(within(tcp).getAllByRole("cell")[2]).toHaveTextContent("2"));
		const udp = within(table).getByText(/UDP 5353/).closest("tr")!;
		expect(within(udp).getAllByRole("cell")[2]).toHaveTextContent("0");
		expect(within(udp).getAllByRole("cell")[3]).toHaveTextContent("—");
		expect(attack).toHaveTextContent("Rule matches compare protocol and port only");
		await userEvent.click(within(attack).getByRole("button", { name: "All peers" }));
		expect(table).toHaveTextContent("192.0.2.7");
		const request = calls.find(c => {
			const q = new URL(c.path, "http://console.test").searchParams;
			return q.get("group_by") === "peer,service" && q.get("direction") === "inbound";
		});
		expect(request).toBeDefined();
		const q = new URL(request!.path, "http://console.test").searchParams;
		expect(q.get("direction")).toBe("inbound");
		expect(q.get("workload")).toBe(db.id);
		expect(q.get("limit")).toBe("200");
		expect(calls.every(c => c.method === "GET")).toBe(true);
	});

	it("shows directional protection summaries using the existing flow counts, not estimated reachability", async () => {
		const { calls } = surface();
		renderApp(`/workloads/${db.id}/protection`);
		const attack = await screen.findByRole("region", { name: "Attack Surface" });
		const blast = screen.getByRole("region", { name: "Outbound protection support" });
		await waitFor(() => {
			expect(attack).toHaveTextContent("Recorded inbound flows7");
			expect(blast).toHaveTextContent("Recorded outbound flows10");
		});
		expect(attack).toHaveTextContent("Listening services3");
		expect(await within(attack).findByRole("figure", { name: "Inbound traffic diagram" })).toHaveTextContent("not permission or reachability");
		expect(await within(blast).findByRole("figure", { name: "Outbound traffic diagram" })).toHaveTextContent("Absence of records is not proof of no outbound traffic");
		expect(attack).toHaveTextContent("last 14 days");
		expect(blast).toHaveTextContent("Observation only");
		expect(blast).toHaveTextContent("Reachability analysis is not available");
		expect(within(attack).getByRole("link", { name: "Explore inbound flows" })).toHaveAttribute("href", `/workloads/${db.id}/flows`);
		expect(within(blast).getByRole("link", { name: "Explore outbound flows" })).toHaveAttribute("href", `/workloads/${db.id}/outbound`);
		expect(screen.getByRole("region", { name: "Agent status" })).toHaveTextContent("nftables");
		expect(calls.every(c => c.method === "GET")).toBe(true);
	});

	it("separates desired, held, and effective revisions in Protection", async () => {
		const { calls } = surface();
		renderApp(`/workloads/${db.id}/protection`);
		const desired = await screen.findByRole("region", { name: "Desired policy state" });
		const held = screen.getByRole("region", { name: "Agent-held and installation evidence" });
		const effective = screen.getByRole("region", { name: "Effective policy report" });
		expect(within(desired).getByText("revision 42")).toBeInTheDocument();
		expect(within(held).getByText("revision 42")).toBeInTheDocument();
		expect(within(effective).getByText("revision 41")).toBeInTheDocument();
		expect(within(effective).getByText("not activated")).toBeInTheDocument();
		expect(effective).toHaveTextContent("does not block unmatched traffic");
		expect(held).toHaveTextContent("not necessarily installed");
		expect(screen.getByRole("region", { name: "Outbound protection support" })).toHaveTextContent("Outbound enforcement is not supported");
		expect(calls.every(c => c.method === "GET")).toBe(true);
	});

	it("shows dependency gaps separately from the reported revision", async () => {
		surface({
			workload: () => ({
				...db,
				sync: {
					...db.sync,
					inbound: inbound(41, 42, {
						held_revision: 42,
						sets_behind_floor: [waitingSet("abc", 7, 5)],
						missing_segment_ids: ["deadcafe"],
					}),
				},
			}),
		});
		renderApp(`/workloads/${db.id}/protection`);
		const held = await screen.findByRole("region", { name: "Agent-held and installation evidence" });
		expect(held).toHaveTextContent("needs generation 7, holds 5");
		expect(held).toHaveTextContent("Missing segment deadcafe");
	});

	it("does not treat absent or historical Windows evidence as protection", async () => {
		surface({
			workload: () => ({
				...db,
				os: { ...db.os, family: "windows", name: "Windows" },
				sync: { ...db.sync, state: "offline", inbound: inbound(0, 42, { reported: false }) },
				health: { ...db.health, owned_table: { state: "absent", absent_since: minutesAgo(5) } },
			}),
		});
		renderApp(`/workloads/${db.id}/protection`);
		expect(await screen.findByText(/Windows enforcement is not supported/)).toBeInTheDocument();
		expect(screen.getByText(/Historical agent evidence/)).toBeInTheDocument();
		expect(screen.getByText(/Owned firewall table reported absent/)).toBeInTheDocument();
		expect(screen.getByRole("region", { name: "Effective policy report" })).toHaveTextContent("Reported revisionNot reported");
	});

	it("previews saved drafts on demand and refreshes the snapshot without writes", async () => {
		const { calls } = surface({
			attack: { ...observedAllowed, group_by: ["peer", "service"], groups: [{ ...observedAllowed.groups[0]!, keys: { peer: { kind: "address", address: "10.0.4.9", labels: {} }, service: { protocol: "tcp", port: 5432 } } }] },
			extra: [{
				method: "GET",
				path: "/api/v1/policy-templates/preview",
				reply: (_b, q) => ({
					status: 200,
					json: {
						diff: { state_version: q.has("state_version") ? "second" : "first", stale: q.has("state_version"), workloads: [] },
						overlaps: [],
						future: q.has("state_version") ? [{ workload: { id: db.id, hostname: db.hostname }, mode: "simulation", rules: policy.rules }] : [],
					},
				}),
			}],
		});
		renderApp(`/workloads/${db.id}/protection`);
		const section = await screen.findByRole("region", { name: "Future policy preview" });
		expect(calls.some(c => c.path.includes("/policy-templates/preview"))).toBe(false);
		await userEvent.click(within(section).getByRole("button", { name: "Preview saved drafts" }));
		expect(await within(section).findByText("Snapshot first")).toBeInTheDocument();
		expect(within(section).getByText("No active saved draft assignments.")).toBeInTheDocument();
		await userEvent.click(within(section).getByRole("button", { name: "Refresh draft preview" }));
		expect(await within(section).findByText("Snapshot second")).toBeInTheDocument();
		expect(within(section).getByText(/Previous draft preview was stale/)).toBeInTheDocument();
		expect(within(section).getByText("2 hypothetical inbound rules · simulation")).toBeInTheDocument();
		expect(screen.getByRole("region", { name: "Attack Surface" })).toHaveTextContent("Draft snapshot2");
		const table = await screen.findByRole("table", { name: "Observed inbound services" });
		const row = within(table).getByText(/TCP 5432/).closest("tr")!;
		expect(within(row).getAllByRole("cell")[3]).toHaveTextContent("2");
		expect(calls.some(c => c.path.includes("state_version=first"))).toBe(true);
		expect(calls.every(c => c.method === "GET")).toBe(true);
	});

	it("lists the evidence gaps of its range and counts the overruns", async () => {
		const { calls } = surface({
			workload: () => ({
				...db,
				health: { ...db.health, source_overruns: 3 },
			}),
			gaps: [
				gap(db, 30, 29),
				gap(db, 300, 240, {
					kind: "buffer_overflow",
					source: null,
					count: 1200,
				}),
				gap(db, 2000, 1999, { kind: "source_restart", source: "conntrack" }),
				gap(db, 3000, 2999),
			],
		});
		renderApp(`/workloads/${db.id}`);
		const cell = await screen.findByTestId("evidence-gaps");
		expect(cell).toHaveTextContent("4+ in 14 days");
		const items = within(cell).getAllByRole("listitem");
		expect(items).toHaveLength(3);
		expect(items[0]).toHaveTextContent(
			/^the kernel dropped events between (?:\d\d-\d\d )?\d\d:\d\d and (?:\d\d-\d\d )?\d\d:\d\d UTC$/,
		);
		expect(items[1]).toHaveTextContent(
			/the agent dropped buffered windows between .* UTC · 1,200 lost$/,
		);
		expect(screen.getByText("overruns").nextElementSibling).toHaveTextContent(
			/^3Times the kernel dropped events because a flow source fell behind/,
		);
		// The gaps are read for this workload over the screen's range.
		const read = calls
			.filter((x) => x.path.startsWith("/api/v1/flows/gaps"))
			.map((x) => new URL(x.path, "http://console.test").searchParams);
		expect(read[0].get("workload")).toBe(db.id);
		expect(read[0].get("limit")).toBe("4");
	});

	it("notes a current clock skew by the flow table, with the remedy", async () => {
		surface({
			workload: () => ({
				...db,
				health: {
					...db.health,
					clock_skew: {
						offset_seconds: -72 * 60,
						observed_at: minutesAgo(2),
						current: true,
					},
				},
			}),
		});
		renderApp(`/workloads/${db.id}`);
		const note = await screen.findByTestId("clock-skew");
		expect(note).toHaveTextContent(
			"This agent's clock is 1h 12m behind the control plane's, as of its latest flow report 2m ago.",
		);
		expect(note).toHaveTextContent("systemctl restart systemd-timesyncd");
	});

	it("notes a past clock skew while its windows are in range, and not after", async () => {
		const past = (minutes: number) => ({
			...db,
			health: {
				...db.health,
				clock_skew: {
					offset_seconds: 600,
					observed_at: minutesAgo(minutes),
					current: false,
				},
			},
		});
		surface({ workload: () => past(180) });
		const { unmount } = renderApp(`/workloads/${db.id}`);
		const note = await screen.findByTestId("clock-skew");
		expect(note).toHaveTextContent(
			"This agent's clock was 10m ahead of the control plane's in a flow report 3h ago; its reports since are within tolerance.",
		);
		unmount();

		surface({ workload: () => past(15 * 24 * 60) });
		renderApp(`/workloads/${db.id}`);
		await screen.findByTestId("status-card");
		expect(screen.queryByTestId("clock-skew")).not.toBeInTheDocument();
	});

	it("says when the range has no evidence gaps", async () => {
		surface();
		renderApp(`/workloads/${db.id}`);
		await screen.findByTestId("status-card");
		expect(await screen.findByText("in 14 days")).toBeInTheDocument();
		expect(screen.queryByTestId("evidence-gaps")).not.toBeInTheDocument();
		expect(screen.queryByTestId("clock-skew")).not.toBeInTheDocument();
	});

	it("leads with the degraded state: versions, the apply error, and the health it carries", async () => {
		surface();
		renderApp(`/workloads/${db.id}`);
		const card = await screen.findByTestId("status-card");
		// The alert card says the state; the card keeps the facts only.
		expect(card).not.toHaveTextContent("Degraded — revision 42 not activated");
		expect(screen.getByTestId("desired-state")).toHaveTextContent(
			"revision 42 · simulationrendered 4m ago",
		);
		expect(screen.getByTestId("effective-state")).toHaveTextContent(
			"revision 41 · simulationactivated 1h ago",
		);
		// The reason is the error shown below once, not again here.
		expect(screen.getByTestId("activation")).toHaveTextContent(
			/^not activatedthe agent holds revision 42$/,
		);
		expect(card).toHaveTextContent("last report4m ago · FAILED");
		expect(card).toHaveTextContent("last snapshotnone recorded");
		expect(card).toHaveTextContent(
			"set nolateral_peers_r7 exceeds element limit (4096)",
		);
		// What the state means is its alert card's, above the status card.
		expect(screen.getByTestId("alert-degraded")).toHaveTextContent(
			"revision 42 not activated. The host keeps enforcing revision 41, the last complete state it activated. The agent retries a transient kernel failure itself; the control plane never answers a failure with a fresh snapshot, which would loop.",
		);
		expect(
			within(screen.getByTestId("state-chips")).getByRole("button", {
				name: "Degraded",
			}),
		).toBeInTheDocument();

		expect(screen.getByRole("heading", { name: "db-1" })).toBeInTheDocument();
		expect(screen.getByText(db.id)).toBeInTheDocument();
		expect(screen.getByText("renewal failed · retrying")).toBeInTheDocument();
		expect(
			screen.getByText("renewal refused: authority unreachable"),
		).toBeInTheDocument();
		expect(screen.getByText("42")).toBeInTheDocument();
		expect(
			screen.getByText(/the flows shown are incomplete/),
		).toBeInTheDocument();
		expect(
			screen.getByText("debian 13 · linux 6.12 · amd64"),
		).toBeInTheDocument();

		// The frame names the workload and keeps it one click away.
		expect(
			screen.getByRole("navigation", { name: "Breadcrumb" }),
		).toHaveTextContent("Workloads/db-1");
		const nav = screen.getByRole("navigation", { name: "Sections" });
		expect(
			within(within(nav).getByRole("link", { name: /db-1/ })).getByRole("img", {
				name: "Degraded",
			}),
		).toHaveAttribute("data-status", "degraded");
	});

	it("leads with enforcement removed when the agent reports its table gone", async () => {
		// Issue #64: synced on v41 and kill-switched; the header says the
		// host holds none of it, and the sidebar's glyph agrees.
		surface({
			workload: () => ({
				...db,
				sync: {
					...db.sync,
					state: "synced",
					inbound: inbound(41, 41),
					error: "",
				},
				health: {
					...db.health,
					owned_table: { state: "absent", absent_since: minutesAgo(6) },
				},
			}),
			gaps: [gap(db, 6, 0, { kind: "table_removed", source: null })],
		});
		renderApp(`/workloads/${db.id}`);
		const card = await screen.findByTestId("status-card");
		expect(card).not.toHaveTextContent("Enforcement removed on host");
		expect(card).not.toHaveTextContent("Synced");
		expect(
			within(screen.getByTestId("state-chips")).getAllByRole("button")[0],
		).toHaveTextContent("Enforcement removed");
		expect(
			within(screen.getByTestId("alert-removed")).getByTestId(
				"enforcement-removed",
			),
		).toHaveTextContent(
			"The agent reports its firewall table gone from the host since 6m ago, so nothing here is enforced or observed, and the blind interval is recorded as an evidence gap. Its desired state stays on the host's disk",
		);
		const cell = await screen.findByTestId("evidence-gaps");
		expect(cell).toHaveTextContent(
			/enforcement was removed on the host, so nothing was observed between/,
		);
		const nav = screen.getByRole("navigation", { name: "Sections" });
		expect(
			within(within(nav).getByRole("link", { name: /db-1/ })).getByRole("img", {
				name: "Enforcement removed on host",
			}),
		).toHaveAttribute("data-status", "error");
	});

	it("heads an offline stream with live flow reports as reconnecting", async () => {
		surface({
			workload: () => ({
				...db,
				sync: { ...db.sync, state: "offline", error: "" },
				health: {
					...db.health,
					last_seen_at: minutesAgo(3.5),
					last_flow_report_at: minutesAgo(0.5),
					telemetry_live: true,
				},
			}),
		});
		renderApp(`/workloads/${db.id}`);
		const card = await screen.findByTestId("status-card");
		expect(screen.getByTestId("alert-offline")).toHaveTextContent(
			"Reconnectingcontrol channel down · flow reports arriving",
		);
		expect(card).not.toHaveTextContent("Reconnecting");
		expect(screen.getByTestId("last-flow-report")).toHaveTextContent("30s ago");
	});

	it("heads an offline workload with no contact by its latest contact on either channel", async () => {
		surface({
			workload: () => ({
				...db,
				sync: { ...db.sync, state: "offline", error: "" },
				health: {
					...db.health,
					last_seen_at: minutesAgo(30),
					last_flow_report_at: minutesAgo(12),
					telemetry_live: false,
				},
			}),
		});
		renderApp(`/workloads/${db.id}`);
		const card = await screen.findByTestId("status-card");
		expect(screen.getByTestId("alert-offline")).toHaveTextContent(
			"Offlineno contact for 12m",
		);
		expect(card).not.toHaveTextContent("Offline");
	});

	it("names the sets a pending direction waits for, by what they hold", async () => {
		const waiting = {
			...db,
			sync: {
				...db.sync,
				state: "pending" as const,
				error: "",
				last_apply_failed_at: null,
				inbound: inbound(41, 42, {
					activation: "not-activated",
					reason: "waiting for 2 sets below their floor",
					held_revision: 42,
					sets_behind_floor: [
						waitingSet("a4c9e0f1b2d3", 7, 6),
						{
							set_id: "0b7d6e5f4a3b".padEnd(64, "0"),
							floor: 4,
							held_generation: 0,
							peers: {
								kind: "address-group" as const,
								selector: null,
								address_group: {
									id: "6f1c2c7e-3a51-4c58-9a57-1d6f0c1e2b40",
									name: "office",
								},
								prefixes: [],
							},
						},
					],
				}),
			},
		};
		surface({ workload: () => waiting });
		renderApp(`/workloads/${db.id}`);
		expect(await screen.findByTestId("status-card")).toHaveTextContent(
			/^PolicyPending — revision 42 waiting for 2 sets/,
		);
		expect(screen.getByTestId("activation")).toHaveTextContent(
			"not activatedwaiting for 2 sets below their floorthe agent holds revision 42",
		);
		const waits = screen.getByTestId("waiting-for");
		expect(waits).toHaveTextContent(
			"workloads role=dbset a4c9e0f1b2d3 · needs generation 7, holds 6",
		);
		expect(waits).toHaveTextContent(
			"address group officeset 0b7d6e5f4a3b · needs generation 4, holds 0",
		);
	});

	it("shows the reconciliation pass beside the activation, in the command line's words, and stays synced", async () => {
		// The lines are the ones `nolateral workload status` prints for the
		// same cases (TestWorkloadStatusSpeaksTheReadModelsWords).
		const want: Record<string, string[]> = {
			pending: [
				"pendingagainst revision 4",
				"Connections already open continue until the pass runs.",
			],
			running: ["runningagainst revision 4 · started 50s ago"],
			complete: [
				"completeagainst revision 4 · finished 48s ago · took 1.2 s",
				"examined 120, retained 101, skipped system 0, skipped ambiguous 4, revoked 12, revocations failed 1, deletions attempted 2, deletions succeeded 2, deletions failed 0",
				"Best effort: matching connections were targeted, not confirmed ended.",
			],
			"scan incomplete": [
				"incompleteagainst revision 4 · finished 48s ago · took 1.2 s",
				"the scan was cut short at its limit: 1000 of 1500 tracked connections judged",
				"examined 1000, retained 990, skipped system 2",
			],
			failed: [
				"reading the tracked connections: netlink receive: operation not permitted",
				"examined 0, retained 0",
			],
			"none reported": ["none reported"],
		};
		for (const c of passCases()) {
			const synced = {
				...db,
				mode: "enforced" as const,
				sync: {
					...db.sync,
					state: "synced" as const,
					error: "",
					last_apply_failed_at: null,
					inbound: inbound(4, 4, {
						mode: "enforced",
						desiredMode: "enforced",
						reconciliation: c.pass,
					}),
				},
			};
			surface({ workload: () => synced });
			const { unmount } = renderApp(`/workloads/${db.id}`);
			expect(await screen.findByTestId("status-card")).toHaveTextContent(
				/^PolicySynced — revision 4 committed/,
			);
			expect(screen.getByTestId("activation")).toHaveTextContent(/^committed$/);
			const row = screen.getByTestId("reconciliation");
			for (const line of want[c.name]) {
				expect(row, c.name).toHaveTextContent(line);
			}
			// Nothing on the pass promises that sessions ended, and no
			// state chip or alert card is raised for it.
			expect(row.textContent).not.toMatch(
				/sessions (were |have )?ended|closed|terminated/,
			);
			expect(screen.queryAllByTestId(/^alert-/), c.name).toHaveLength(0);
			const marked = row.querySelector(".text-status-warn-fg");
			expect(marked !== null, c.name).toBe(
				c.name === "scan incomplete" || c.name === "failed",
			);
			unmount();
		}
	});

	it("says each alarm once: the status line only without an alert card, the credential plain beside its card", async () => {
		const synced = {
			...db,
			sync: {
				...db.sync,
				state: "synced" as const,
				inbound: inbound(42, 42),
				error: "",
			},
			health: {
				...db.health,
				credential: {
					...db.health.credential,
					state: "renews" as const,
					last_error: "",
				},
			},
		};
		surface({ workload: () => synced });
		const { unmount } = renderApp(`/workloads/${db.id}`);
		// The status line leads the first status card, under its title.
		expect(await screen.findByTestId("status-card")).toHaveTextContent(
			/^PolicySynced — revision 42 committed/,
		);
		unmount();

		surface({
			workload: () => ({
				...synced,
				health: {
					...synced.health,
					credential: {
						...synced.health.credential,
						state: "expired" as const,
						lifecycle: "in-grace" as const,
						expires_at: minutesAgo(2 * 24 * 60),
						renewable_until: hoursFromNow(24),
					},
				},
			}),
		});
		renderApp(`/workloads/${db.id}`);
		const card = await screen.findByTestId("status-card");
		expect(screen.getByTestId("alert-credential")).toHaveTextContent(
			/^Credential expiredexpired 2d ago · will recover by renewal\./,
		);
		const row = within(card).getByText("credential")
			.nextElementSibling as HTMLElement;
		expect(row).toHaveTextContent("expired 2d ago · will recover by renewal");
		expect(row.querySelector("[data-slot=status-glyph]")).toBeNull();
	});

	it("chips its states on every page, critical first, each opening its popover", async () => {
		const { calls } = surface({
			workload: () => ({
				...db,
				sync: { ...db.sync, state: "offline", error: "" },
				health: {
					...db.health,
					last_seen_at: minutesAgo(30),
					last_flow_report_at: minutesAgo(30),
					telemetry_live: false,
					clock_skew: {
						offset_seconds: -72 * 60,
						observed_at: minutesAgo(40),
						current: true,
					},
				},
			}),
		});
		const user = userEvent.setup();
		renderApp(`/workloads/${db.id}/services`);
		const chips = await screen.findByTestId("state-chips");
		expect(
			within(chips)
				.getAllByRole("button")
				.map((b) => b.textContent),
		).toEqual(["Offline", "Clock skew"]);

		// Enter opens the popover: the sentence, and the resend held back
		// with the reason the control plane would refuse it.
		within(chips).getByRole("button", { name: "Offline" }).focus();
		await user.keyboard("{Enter}");
		const pop = await screen.findByRole("dialog", { name: "Offline" });
		expect(pop).toHaveTextContent("no contact for 30m");
		const resend = within(pop).getByRole("button", { name: "Resend snapshot" });
		expect(resend).toHaveAttribute("aria-disabled", "true");
		expect(resend).toHaveAccessibleDescription(
			"Refused while the agent is offline; it is sent a fresh snapshot whenever it next connects.",
		);
		await user.click(resend);
		expect(calls.filter((c) => c.method === "POST")).toHaveLength(0);

		// One popover at a time; Escape closes it.
		await user.click(within(chips).getByRole("button", { name: "Clock skew" }));
		expect(
			screen.queryByRole("dialog", { name: "Offline" }),
		).not.toBeInTheDocument();
		expect(
			await screen.findByRole("dialog", { name: "Clock skew" }),
		).toHaveTextContent(
			"This agent's clock is 1h 12m behind the control plane's",
		);
		await user.keyboard("{Escape}");
		expect(
			screen.queryByRole("dialog", { name: "Clock skew" }),
		).not.toBeInTheDocument();
	});

	it("lands on the Overview, the states inline as alert cards above the status card", async () => {
		surface();
		renderApp(`/workloads/${db.id}`);
		await screen.findByTestId("status-card");
		expect(screen.getByRole("tab", { name: "Overview" })).toHaveAttribute(
			"aria-current",
			"page",
		);
		const alert = screen.getByTestId("alert-degraded");
		expect(
			alert.compareDocumentPosition(screen.getByTestId("status-card")) &
				Node.DOCUMENT_POSITION_FOLLOWING,
		).toBeTruthy();
		// Identity is the strip's: the way back, the name, the mode.
		const crumbs = screen.getByRole("navigation", { name: "Breadcrumb" });
		expect(
			within(crumbs).getByRole("link", { name: "Workloads" }),
		).toHaveAttribute("href", "/workloads");
		expect(within(crumbs).getByRole("heading", { level: 1 })).toHaveTextContent(
			"db-1",
		);
		expect(
			screen.getByText(
				"Identity is assigned at enrollment and cannot be edited.",
			),
		).toBeInTheDocument();
	});

	it("lists flow windows by the required workload filter, and filters the loaded rows in its panel", async () => {
		const { calls } = surface();
		const user = userEvent.setup();
		renderApp(`/workloads/${db.id}/flows`);
		const table = await screen.findByRole("table");
		await within(table).findByText("192.0.2.7");
		// The tab counts the range's stored records, from the rollup.
		await waitFor(() =>
			expect(
				screen.getByRole("tab", { name: /Inbound flows/ }),
			).toHaveTextContent("Inbound flows7"),
		);

		const first = within(table)
			.getByText("10.0.0.10")
			.closest("tr") as HTMLElement;
		expect(within(first).getByText("web-1")).toBeInTheDocument();
		expect(within(first).getByText(chip("role=web"))).toBeInTheDocument();
		expect(within(first).getByText("postgres from web")).toBeInTheDocument();
		expect(within(first).getByText("aa5b70e7/tcp")).toBeInTheDocument();
		expect(within(first).getByText("22,910")).toBeInTheDocument();
		expect(within(first).getByText("1m")).toBeInTheDocument();
		const group = within(table)
			.getByText("192.0.2.7")
			.closest("tr") as HTMLElement;
		expect(within(group).getByText("address group office")).toBeInTheDocument();
		expect(within(group).getByText("— (no rule matched)")).toBeInTheDocument();
		const bare = within(table)
			.getByText("198.51.100.7")
			.closest("tr") as HTMLElement;
		expect(within(bare).getByText("not managed")).toBeInTheDocument();
		expect(within(bare).getByText("tcp/22")).toBeInTheDocument();

		const flowReads = () =>
			calls
				.filter((c) => c.path.startsWith("/api/v1/flows?"))
				.map((c) => new URL(c.path, "http://x").searchParams);
		expect(flowReads()[0]?.get("workload")).toBe(db.id);
		expect(flowReads()[0]?.get("direction")).toBe("inbound");
		expect(flowReads()[0]?.get("from")).not.toBeNull();
		expect(flowReads()[0]?.get("verdict")).toBeNull();

		// The panel counts the loaded rows, and the result line says so.
		const panel = screen.getByRole("complementary", {
			name: "Filter inbound flows",
		});
		const box = (name: RegExp) => within(panel).getByRole("checkbox", { name });
		expect(box(/^allowed/).closest("label")).toHaveTextContent("allowed1");
		expect(box(/^would block/).closest("label")).toHaveTextContent(
			"would block2",
		);
		expect(box(/^blocked/).closest("label")).toHaveTextContent("blocked0");
		// Loaded of the range's total (the tab's count), and what the panel
		// counts.
		expect(screen.getByTestId("flows-result")).toHaveTextContent(
			/^3 of 7 loaded/,
		);
		expect(screen.getByTestId("flows-result")).toHaveTextContent(
			"filter counts cover loaded rows",
		);
		expect(
			within(table).getByRole("columnheader", { name: "Process" }),
		).toBeInTheDocument();
		expect(within(panel).getByText("not managed")).toBeInTheDocument();
		const rules = within(
			within(panel).getByRole("group", { name: "Matched rule" }),
		).getAllByRole("checkbox");
		expect(rules[0]?.closest("label")).toHaveTextContent(
			"— (no rule matched)2",
		);

		// Filtering narrows the loaded rows; it reads nothing again.
		const reads = flowReads().length;
		await user.click(box(/^would block/));
		expect(screen.getByTestId("flows-result")).toHaveTextContent(
			/^2 match · 3 of 7 loaded/,
		);
		expect(within(table).queryByText("10.0.0.10")).not.toBeInTheDocument();
		await user.click(
			within(within(panel).getByRole("group", { name: "Port" })).getByRole(
				"checkbox",
				{ name: /^tcp\/22/ },
			),
		);
		expect(screen.getByTestId("flows-result")).toHaveTextContent(
			/^1 match · 3 of 7 loaded/,
		);
		expect(within(table).getByText("198.51.100.7")).toBeInTheDocument();
		expect(flowReads()).toHaveLength(reads);

		await user.click(within(panel).getByRole("button", { name: "Reset" }));
		expect(screen.getByTestId("flows-result")).toHaveTextContent(
			/^3 of 7 loaded/,
		);
	});

	it("resets the screen's one range from the panel, for every read", async () => {
		const { calls } = surface();
		const user = userEvent.setup();
		renderApp(`/workloads/${db.id}/flows`);
		await within(await screen.findByRole("table")).findByText("192.0.2.7");
		const froms = (prefix: string) =>
			calls
				.filter((c) => c.path.startsWith(prefix))
				.map((c) => new URL(c.path, "http://x").searchParams.get("from"));
		const before = froms("/api/v1/flows?").at(-1);
		await user.selectOptions(screen.getByLabelText("Time range"), "24h");
		await waitFor(() =>
			expect(froms("/api/v1/flows?").at(-1)).not.toBe(before),
		);
		const from = froms("/api/v1/flows?").at(-1) as string;
		expect(Date.now() - Date.parse(from)).toBeLessThan(24 * 3_600_000 + 60_000);
		expect(Date.now() - Date.parse(from)).toBeGreaterThan(
			24 * 3_600_000 - 60_000,
		);
		await waitFor(() => {
			expect(froms("/api/v1/flows/gaps").at(-1)).toBe(from);
			expect(froms("/api/v1/flows/rollup").at(-1)).toBe(from);
		});
	});

	it("shows outbound destinations and requests only outbound records", async () => {
		const { calls } = surface({
			flows: (q) => ({
				flows: q.get("direction") === "outbound" ? [{
					...stranger,
					direction: "outbound",
					verdict: "observed",
					rule: null,
					src_address: "10.0.0.50",
					dst_address: "198.51.100.7",
				}] : [],
				next_cursor: null,
			}),
		});
		renderApp(`/workloads/${db.id}/outbound`);
		const table = await screen.findByRole("table");
		await within(table).findByText("198.51.100.7");
		expect(within(table).getByRole("columnheader", { name: "Destination" })).toBeInTheDocument();
		expect(within(table).queryByText("10.0.0.50")).not.toBeInTheDocument();
		expect(screen.getByRole("complementary", {name: "Filter outbound flows"})).toBeInTheDocument();
		const read = calls.find((c) => c.path.startsWith("/api/v1/flows?"));
		expect(new URL(read?.path ?? "/", "http://x").searchParams.get("direction")).toBe("outbound");
		await waitFor(() => {
			expect(screen.getByRole("tab", { name: /Outbound flows/ })).toHaveTextContent("Outbound flows10");
			expect(screen.getByRole("tab", { name: /Inbound flows/ })).toHaveTextContent("Inbound flows7");
			expect(screen.getByTestId("flows-result")).toHaveTextContent(/^1 of 10 loaded/);
		});
		const rollups = calls.filter((c) => c.path.startsWith("/api/v1/flows/rollup?")).map((c) => new URL(c.path, "http://x").searchParams);
		const inbound = rollups.find((q) => q.get("direction") === "inbound");
		const outbound = rollups.find((q) => q.get("direction") === "outbound");
		expect(outbound?.get("workload")).toBe(db.id);
		expect(outbound?.get("from")).toBe(inbound?.get("from"));
	});

	it("pages flows by cursor within the same range", async () => {
		const { calls } = surface({
			flows: (q) =>
				q.get("cursor") === "f2"
					? { flows: [stranger], next_cursor: null }
					: { flows: [allowed, office], next_cursor: "f2" },
		});
		const user = userEvent.setup();
		renderApp(`/workloads/${db.id}/flows`);
		const table = await screen.findByRole("table");
		await within(table).findByText("192.0.2.7");
		await waitFor(() =>
			expect(screen.getByTestId("flows-result")).toHaveTextContent(
				/^2 of 7 loaded/,
			),
		);
		await user.click(screen.getByRole("button", { name: "Load more" }));
		expect(await within(table).findByText("198.51.100.7")).toBeInTheDocument();
		expect(screen.getByTestId("flows-result")).toHaveTextContent(
			/^3 of 7 loaded/,
		);
		const reads = calls
			.filter((c) => c.path.startsWith("/api/v1/flows?"))
			.map((c) => new URL(c.path, "http://x").searchParams);
		expect(reads.at(-1)?.get("cursor")).toBe("f2");
		expect(reads.at(-1)?.get("from")).toBe(reads[0]?.get("from"));
	});

	it("leaves out the Process column while no loaded row has a process", async () => {
		surface({
			flows: () => ({
				flows: [stranger, { ...office, process_name: undefined }],
				next_cursor: null,
			}),
		});
		renderApp(`/workloads/${db.id}/flows`);
		const table = await screen.findByRole("table");
		await within(table).findByText("198.51.100.7");
		expect(
			within(table).queryByRole("columnheader", { name: "Process" }),
		).not.toBeInTheDocument();
	});

	it("says so when the range holds no flows", async () => {
		surface({ flows: () => ({ flows: [], next_cursor: null }) });
		renderApp(`/workloads/${db.id}/flows`);
		expect(
			await screen.findByText("No inbound flows recorded in the last 14 days."),
		).toBeInTheDocument();
	});

	it("pairs each listening service with what connects to it and the rules that admit it", async () => {
		surface();
		renderApp(`/workloads/${db.id}/services`);
		const table = await screen.findByRole("table");
		const pg = (await within(table).findByText("tcp/5432")).closest(
			"tr",
		) as HTMLElement;
		expect(await within(pg).findByText("435k conns")).toBeInTheDocument();
		expect(within(pg).getByText("postgres from web")).toBeInTheDocument();
		const exporter = within(table)
			.getByText("tcp/9100")
			.closest("tr") as HTMLElement;
		expect(
			within(exporter).getByText("1,190 conns · would block"),
		).toBeInTheDocument();
		// A rule with no ports admits every port of its protocol.
		expect(within(exporter).getByText("0d9c11aa/tcp")).toBeInTheDocument();
		const avahi = within(table)
			.getByText("udp/5353")
			.closest("tr") as HTMLElement;
		expect(
			within(avahi).getByText("no inbound flows in 14d"),
		).toBeInTheDocument();
		expect(within(avahi).getByText("—")).toBeInTheDocument();
		expect(
			screen.getByRole("tab", { name: /Listening services/ }),
		).toHaveTextContent("Listening services3");
		// The panel's rule group leads with the services no rule covers.
		const panel = screen.getByRole("complementary", {
			name: "Filter listening services",
		});
		const covering = within(
			within(panel).getByRole("group", { name: "Covered by rule" }),
		).getAllByRole("checkbox");
		expect(covering[0]?.closest("label")).toHaveTextContent(
			"— no rule covers it1",
		);
		await userEvent.click(covering[0] as HTMLElement);
		expect(within(table).getAllByRole("row")).toHaveLength(2);
	});

	it("shows the rendered policy with each rule's provenance and instants", async () => {
		surface();
		renderApp(`/workloads/${db.id}/policy`);
		expect(
			await screen.findByText(
				"rendered 4m ago — agent state differs or is unconfirmed. Last reported revision 41",
			),
		).toBeInTheDocument();
		const card = screen.getByRole("article", { name: "postgres from web" });
		expect(within(card).getByText("aa5b70e7/tcp")).toBeInTheDocument();
		expect(
			within(card).getByRole("link", { name: "web-to-db" }),
		).toBeInTheDocument();
		expect(within(card).getByText("tcp 5432")).toBeInTheDocument();
		expect(within(card).getByText("2 host routes (/32)")).toBeInTheDocument();
		expect(within(card).getByTestId("rule-instants")).toHaveTextContent(
			"changed 2h ago · added 3d ago",
		);
		// Each rule names the sets its peers are held in, with generations.
		expect(within(card).getByTestId("rule-sets")).toHaveTextContent(
			"workloads role=web (set a4c9e0f1b2d3, generation 7)",
		);
		const gone = screen.getByRole("article", { name: "0d9c11aa/tcp" });
		expect(
			within(gone).getByText("authored rule since removed"),
		).toBeInTheDocument();
		expect(within(gone).getByText("tcp all ports")).toBeInTheDocument();
		expect(within(gone).getByTestId("rule-instants")).toHaveTextContent(
			"authored rule no longer exists",
		);
		await waitFor(() =>
			expect(
				screen.getByRole("tab", { name: /Desired policy/ }),
			).toHaveTextContent("Desired policy2"),
		);
	});

	it("reports an unknown workload as such", async () => {
		mockSurface([
			signedIn,
			{
				method: "GET",
				path: "/api/v1/workloads/0190f2a3-dead-7000-8000-000000000000",
				reply: { status: 404, problem: problem("not-found", 404) },
			},
		]);
		renderApp("/workloads/0190f2a3-dead-7000-8000-000000000000");
		expect(
			await screen.findByRole("heading", { name: "No such workload" }),
		).toBeInTheDocument();
	});
});

describe("resend snapshot", () => {
	it("fires the directive and shows success as the snapshot instant moving on a later read", async () => {
		const sentAt = minutesAgo(0);
		let reads = 0;
		const { calls } = surface({
			workload: () => {
				reads += 1;
				// The directive's effect is not immediate: the read right
				// after it still shows the old instant; a later one moves.
				return reads >= 3
					? { ...db, sync: { ...db.sync, last_snapshot_sent_at: sentAt } }
					: db;
			},
			extra: [
				{
					method: "POST",
					path: `/api/v1/workloads/${db.id}/resend-snapshot`,
					reply: { status: 200, json: { last_snapshot_sent_at: null } },
				},
			],
		});
		const user = userEvent.setup();
		renderApp(`/workloads/${db.id}`);
		const card = await screen.findByTestId("status-card");
		await user.click(
			within(card).getByRole("button", { name: "Resend snapshot" }),
		);
		expect(await within(card).findByRole("status")).toHaveTextContent(
			"Reconnect requested. The snapshot instant above moves once the agent has reconnected.",
		);
		expect(within(card).getByTestId("snapshot-instant")).toHaveTextContent(
			"none recorded",
		);
		await user.click(within(card).getByRole("button", { name: "Read again" }));
		await waitFor(() =>
			expect(within(card).getByTestId("snapshot-instant")).toHaveTextContent(
				"0s ago",
			),
		);
		expect(within(card).getByRole("status")).toHaveTextContent(
			"The agent reconnected and was sent a fresh snapshot.",
		);
		expect(calls.filter((c) => c.method === "POST")).toHaveLength(1);
	});

	it("renders the offline refusal with the instant the agent was last seen", async () => {
		const lastSeen = "2026-09-24T18:02:11Z";
		surface({
			extra: [
				{
					method: "POST",
					path: `/api/v1/workloads/${db.id}/resend-snapshot`,
					reply: {
						status: 409,
						problem: {
							...problem("agent-offline", 409),
							last_seen_at: lastSeen,
						},
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp(`/workloads/${db.id}`);
		const card = await screen.findByTestId("status-card");
		await user.click(
			within(card).getByRole("button", { name: "Resend snapshot" }),
		);
		const alert = await within(card).findByRole("alert");
		expect(alert).toHaveTextContent(
			"The agent is offline, so nothing was sent.",
		);
		expect(alert).toHaveTextContent(`(${lastSeen})`);
		expect(within(alert).getByText(/ago$/)).toHaveAttribute(
			"dateTime",
			lastSeen,
		);
	});

	it("says when an offline agent was never heard from", async () => {
		surface({
			extra: [
				{
					method: "POST",
					path: `/api/v1/workloads/${db.id}/resend-snapshot`,
					reply: {
						status: 409,
						problem: { ...problem("agent-offline", 409), last_seen_at: null },
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp(`/workloads/${db.id}`);
		const card = await screen.findByTestId("status-card");
		await user.click(
			within(card).getByRole("button", { name: "Resend snapshot" }),
		);
		expect(await within(card).findByRole("alert")).toHaveTextContent(
			"It has never been heard from.",
		);
	});
});

const noAddressGroups: Route = {
	method: "GET",
	path: "/api/v1/address-groups",
	reply: { status: 200, json: { address_groups: [] } },
};

describe("mode change from the detail", () => {
	it("changes this one workload by id", async () => {
		const { calls } = surface({
			observed: true,
			workload: () => ({
				...db,
				sync: {
					...db.sync,
					state: "synced",
					inbound: inbound(42, 42),
					error: "",
				},
			}),
			extra: [
				noAddressGroups,
				{
					method: "POST",
					path: "/api/v1/mode-changes",
					reply: {
						status: 200,
						json: {
							mode_change_id: "5e0c1c7e-0000-4000-8000-000000000002",
							matched: 1,
							desired_updated: 1,
						},
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp(`/workloads/${db.id}`);
		await user.click(await screen.findByRole("button", { name: "change…" }));
		const dialog = await screen.findByRole("dialog", { name: "Change mode" });
		expect(dialog).toHaveTextContent("this workload");
		await user.click(within(dialog).getByRole("radio", { name: /Enforced/ }));
		// Simulating on its latest policy, one flow observed and nothing
		// the review would drop: the review's verdict is safe and the
		// change is one step.
		expect(await within(dialog).findByTestId("evidence")).toHaveTextContent(
			"Safe to enforce",
		);
		await user.click(
			within(dialog).getByRole("button", { name: "Change to enforced" }),
		);
		await waitFor(() =>
			expect(calls.find((c) => c.method === "POST")?.body).toEqual({
				workload_ids: [db.id],
				target_mode: "enforced",
				expected_match_count: 1,
			}),
		);
	});

	it("holds a change to enforced of a simulating workload with no observed traffic for the acknowledgment", async () => {
		const { calls } = surface({
			workload: () => ({
				...db,
				sync: {
					...db.sync,
					state: "synced",
					inbound: inbound(42, 42),
					error: "",
				},
			}),
			extra: [
				noAddressGroups,
				{
					method: "POST",
					path: "/api/v1/mode-changes",
					reply: {
						status: 200,
						json: {
							mode_change_id: "5e0c1c7e-0000-4000-8000-000000000003",
							matched: 1,
							desired_updated: 1,
						},
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp(`/workloads/${db.id}`);
		await user.click(await screen.findByRole("button", { name: "change…" }));
		const dialog = await screen.findByRole("dialog", { name: "Change mode" });
		await user.click(within(dialog).getByRole("radio", { name: /Enforced/ }));
		// Simulating on its latest policy, but nothing was recorded in
		// simulation in the range: no observed traffic stands behind the
		// verdict, so it is not safe and the change waits on the
		// acknowledgment.
		const block = await within(dialog).findByTestId("evidence");
		expect(block).toHaveTextContent("Not safe to enforce for 1 of 1 selected.");
		expect(block).toHaveTextContent(
			"No traffic was recorded in simulation in this range — no observed traffic stands behind this verdict",
		);
		const confirm = within(dialog).getByRole("button", {
			name: "Enforce anyway on 1 workload",
		});
		await user.click(confirm);
		expect(calls.some((c) => c.method === "POST")).toBe(false);
		await user.click(
			within(dialog).getByLabelText(
				"I understand this workload is not safe to enforce yet",
			),
		);
		await user.click(confirm);
		await waitFor(() =>
			expect(calls.find((c) => c.method === "POST")?.body).toEqual({
				workload_ids: [db.id],
				target_mode: "enforced",
				expected_match_count: 1,
			}),
		);
	});

	it("holds a change to enforced of a workload that never simulated for the acknowledgment", async () => {
		const { calls } = surface({
			workload: () => ({ ...db, mode: "visibility" }),
			extra: [
				noAddressGroups,
				{
					method: "POST",
					path: "/api/v1/mode-changes",
					reply: {
						status: 200,
						json: {
							mode_change_id: "5e0c1c7e-0000-4000-8000-000000000004",
							matched: 1,
							desired_updated: 1,
						},
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp(`/workloads/${db.id}`);
		await user.click(await screen.findByRole("button", { name: "change…" }));
		const dialog = await screen.findByRole("dialog", { name: "Change mode" });
		await user.click(within(dialog).getByRole("radio", { name: /Enforced/ }));
		expect(await within(dialog).findByTestId("evidence")).toHaveTextContent(
			"No simulation evidence for 1 of 1 selected.",
		);
		const confirm = within(dialog).getByRole("button", {
			name: "Enforce anyway on 1 workload",
		});
		await user.click(confirm);
		expect(calls.some((c) => c.method === "POST")).toBe(false);
		await user.click(
			within(dialog).getByLabelText(
				"I understand this workload is not safe to enforce yet",
			),
		);
		await user.click(confirm);
		await waitFor(() =>
			expect(calls.find((c) => c.method === "POST")?.body).toEqual({
				workload_ids: [db.id],
				target_mode: "enforced",
				expected_match_count: 1,
			}),
		);
	});

	it("keeps a change to simulation one step", async () => {
		const { calls } = surface({
			workload: () => ({ ...db, mode: "visibility" }),
			extra: [
				{
					method: "POST",
					path: "/api/v1/mode-changes",
					reply: {
						status: 200,
						json: {
							mode_change_id: "5e0c1c7e-0000-4000-8000-000000000005",
							matched: 1,
							desired_updated: 1,
						},
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp(`/workloads/${db.id}`);
		await user.click(await screen.findByRole("button", { name: "change…" }));
		const dialog = await screen.findByRole("dialog", { name: "Change mode" });
		await user.click(within(dialog).getByRole("radio", { name: /Simulation/ }));
		expect(within(dialog).queryByTestId("evidence")).not.toBeInTheDocument();
		await user.click(
			within(dialog).getByRole("button", { name: "Change to simulation" }),
		);
		await waitFor(() =>
			expect(calls.find((c) => c.method === "POST")?.body).toEqual({
				workload_ids: [db.id],
				target_mode: "simulation",
				expected_match_count: 1,
			}),
		);
	});
});

describe("label editor", () => {
	const labelsAt = (labels: Record<string, string>, version: string) => ({
		status: 200,
		json: { labels, version },
	});

	it("edits through the shared parser, confirms the re-render, and writes the set conditioned on its version", async () => {
		let stored: Record<string, string> = { env: "prod", role: "db" };
		const s = surface({
			workload: () => ({ ...db, labels: stored }),
			extra: [
				{
					method: "GET",
					path: `/api/v1/workloads/${db.id}/labels`,
					reply: () => labelsAt(stored, "sha256:aaa"),
				},
				{
					method: "PUT",
					path: `/api/v1/workloads/${db.id}/labels`,
					reply: (body) => {
						stored = (body as { labels: Record<string, string> }).labels;
						return labelsAt(stored, "sha256:bbb");
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp(`/workloads/${db.id}`);
		await user.click(
			await screen.findByRole("button", { name: "Edit labels" }),
		);
		const dialog = await screen.findByRole("dialog", {
			name: "Edit labels of db-1",
		});
		const input = await within(dialog).findByRole("textbox", {
			name: "Add a label",
		});
		// Text outside the grammar is refused with the reason and adds
		// nothing.
		await user.type(input, "tier=gold silver{Enter}");
		expect(
			within(dialog).getByText(/is not a label|written key=value/),
		).toBeInTheDocument();
		await user.clear(input);
		// Two labels at once; a new value for a key replaces the old.
		await user.type(input, "tier=gold env=staging{Enter}");
		await user.click(
			within(dialog).getByRole("button", { name: 'Remove "role"="db"' }),
		);
		await user.click(
			within(dialog).getByRole("button", { name: "Review change" }),
		);

		const confirm = await screen.findByRole("dialog", {
			name: "Save these labels?",
		});
		const changes = within(confirm).getByRole("list", {
			name: "Label changes",
		});
		expect(changes).toHaveTextContent("changedenv=prod→toenv=staging");
		expect(changes).toHaveTextContent("removedrole=db");
		expect(changes).toHaveTextContent("addedtier=gold");
		expect(within(confirm).getByTestId("label-effect")).toHaveTextContent(
			/re-renders every ruleset they touch.*into or out of a ruleset's scope, changing what it enforces/,
		);
		expect(s.calls.some((c) => c.method === "PUT")).toBe(false);
		await user.click(
			within(confirm).getByRole("button", { name: "Save labels" }),
		);

		await waitFor(() =>
			expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
		);
		const put = s.calls.find((c) => c.method === "PUT");
		expect(put?.body).toEqual({ labels: { env: "staging", tier: "gold" } });
		const init = s.fetchMock.mock.calls.find(
			([, i]) => (i as RequestInit | undefined)?.method === "PUT",
		) as [unknown, RequestInit];
		expect((init[1].headers as Record<string, string>)["If-Match"]).toBe(
			'"sha256:aaa"',
		);
		// The workload is read again and shows the labels as stored.
		await waitFor(() =>
			expect(screen.getByText(chip("tier=gold"))).toBeInTheDocument(),
		);
	});

	it("commits a label left pending on Review, and keeps text it cannot read as not added", async () => {
		const stored: Record<string, string> = { env: "prod", role: "db" };
		surface({
			workload: () => ({ ...db, labels: stored }),
			extra: [
				{
					method: "GET",
					path: `/api/v1/workloads/${db.id}/labels`,
					reply: () => labelsAt(stored, "sha256:aaa"),
				},
			],
		});
		const user = userEvent.setup();
		renderApp(`/workloads/${db.id}`);
		await user.click(
			await screen.findByRole("button", { name: "Edit labels" }),
		);
		const dialog = await screen.findByRole("dialog", {
			name: "Edit labels of db-1",
		});
		const input = await within(dialog).findByRole("textbox", {
			name: "Add a label",
		});
		// Left pending and unreadable: Review stays on the form, the text
		// stays in the field, and the refusal says it was not added.
		await user.type(input, "tier=");
		await user.click(
			within(dialog).getByRole("button", { name: "Review change" }),
		);
		expect(input).toHaveValue("tier=");
		expect(
			within(dialog).getByText(
				"tier has no value. The text in the field was not added.",
			),
		).toBeInTheDocument();
		expect(
			screen.queryByRole("dialog", { name: "Save these labels?" }),
		).not.toBeInTheDocument();
		// Left pending and readable: Review takes it.
		await user.clear(input);
		await user.type(input, "tier=gold");
		await user.click(
			within(dialog).getByRole("button", { name: "Review change" }),
		);
		const confirm = await screen.findByRole("dialog", {
			name: "Save these labels?",
		});
		expect(
			within(confirm).getByRole("list", { name: "Label changes" }),
		).toHaveTextContent("addedtier=gold");
	});

	it("keeps the edit on a conflict and shows the labels as stored now", async () => {
		let reads = 0;
		const s = surface({
			extra: [
				{
					method: "GET",
					path: `/api/v1/workloads/${db.id}/labels`,
					reply: () => {
						reads += 1;
						return reads === 1
							? labelsAt({ env: "prod", role: "db" }, "v1")
							: labelsAt({ env: "prod", role: "db", team: "data" }, "v2");
					},
				},
				{
					method: "PUT",
					path: `/api/v1/workloads/${db.id}/labels`,
					reply: (_b) =>
						s.calls.filter((c) => c.method === "PUT").length === 1
							? {
									status: 412,
									problem: {
										...problem("precondition-failed", 412),
										current_version: "v2",
									},
								}
							: labelsAt({ env: "prod", role: "db", tier: "gold" }, "v3"),
				},
			],
		});
		const user = userEvent.setup();
		renderApp(`/workloads/${db.id}`);
		await user.click(
			await screen.findByRole("button", { name: "Edit labels" }),
		);
		const input = await screen.findByRole("textbox", { name: "Add a label" });
		await user.type(input, "tier=gold{Enter}");
		await user.click(screen.getByRole("button", { name: "Review change" }));
		await user.click(
			await screen.findByRole("button", { name: "Save labels" }),
		);

		const alert = await screen.findByRole("alert");
		expect(alert).toHaveTextContent(
			"The labels changed since this editor read them; nothing was saved",
		);
		expect(within(alert).getByText(chip("team=data"))).toBeInTheDocument();
		// The edit is kept, now against the set as stored: the stored
		// team=data is a removal the operator sees before saving again.
		expect(screen.getByText(chip("tier=gold"))).toBeInTheDocument();
		await user.click(screen.getByRole("button", { name: "Review change" }));
		const confirm = await screen.findByRole("dialog", {
			name: "Save these labels?",
		});
		expect(
			within(confirm).getByRole("list", { name: "Label changes" }),
		).toHaveTextContent("removedteam=data");
		await user.click(
			within(confirm).getByRole("button", { name: "Save labels" }),
		);
		await waitFor(() =>
			expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
		);
		const second = s.fetchMock.mock.calls.filter(
			([, i]) => (i as RequestInit | undefined)?.method === "PUT",
		)[1] as [unknown, RequestInit];
		expect((second[1].headers as Record<string, string>)["If-Match"]).toBe(
			'"v2"',
		);
	});

	it("requires a label stored outside the grammar to be removed or replaced", async () => {
		surface({
			workload: () => ({ ...db, labels: { env: "prod", "app name": "web" } }),
			extra: [
				{
					method: "GET",
					path: `/api/v1/workloads/${db.id}/labels`,
					reply: labelsAt({ env: "prod", "app name": "web" }, "v1"),
				},
			],
		});
		const user = userEvent.setup();
		renderApp(`/workloads/${db.id}`);
		await user.click(
			await screen.findByRole("button", { name: "Edit labels" }),
		);
		const dialog = await screen.findByRole("dialog", {
			name: "Edit labels of db-1",
		});
		expect(
			await within(dialog).findByText(/One label is outside the label grammar/),
		).toBeInTheDocument();
		expect(
			within(dialog).getByRole("button", { name: "Review change" }),
		).toBeDisabled();
		await user.click(
			within(dialog).getByRole("button", { name: 'Remove "app name"="web"' }),
		);
		expect(
			within(dialog).getByRole("button", { name: "Review change" }),
		).toBeEnabled();
	});
});

describe("retirement on the workload detail", () => {
	const healthy = {
		...db,
		sync: { ...db.sync, state: "synced" as const, error: "" },
		health: {
			...db.health,
			credential: {
				...db.health.credential,
				state: "renews" as const,
				last_error: "",
			},
		},
	};

	it("retires behind an explicit acknowledgment, then reads the workload again", async () => {
		let gone = false;
		const { calls } = surface({
			workload: () =>
				gone
					? {
							...healthy,
							lifecycle: "retired" as const,
							retired_at: minutesAgo(0),
						}
					: healthy,
			extra: [
				{
					method: "POST",
					path: `/api/v1/workloads/${db.id}/retire`,
					reply: () => {
						gone = true;
						return {
							status: 200,
							json: {
								workload_id: db.id,
								retired_at: minutesAgo(0),
								versions_advanced: 2,
								silence_closed: null,
							},
						};
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp(`/workloads/${db.id}`);
		await screen.findByTestId("status-card");
		await user.click(screen.getByRole("button", { name: "Retire…" }));
		const dialog = await screen.findByRole("dialog", {
			name: "Retire db-1?",
		});
		const confirm = within(dialog).getByRole("button", {
			name: "Retire workload",
		});
		await user.click(confirm);
		expect(calls.some((c) => c.method === "POST")).toBe(false);
		await user.click(within(dialog).getByRole("checkbox"));
		await user.click(confirm);
		await waitFor(() =>
			expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
		);
		expect(calls.filter((c) => c.method === "POST").map((c) => c.path)).toEqual(
			[`/api/v1/workloads/${db.id}/retire`],
		);
		expect(await screen.findByTestId("retired")).toHaveTextContent(
			/^Retired 0s agoSince \d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ its credential is refused/,
		);
	});

	it("renders an already retired workload's 409 with its instant, and a 404", async () => {
		surface({
			workload: () => healthy,
			extra: [
				{
					method: "POST",
					path: `/api/v1/workloads/${db.id}/retire`,
					reply: {
						status: 409,
						problem: {
							...problem("workload-retired", 409),
							retired_at: "2026-10-20T18:02:11.482193Z",
						},
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp(`/workloads/${db.id}`);
		await screen.findByTestId("status-card");
		await user.click(screen.getByRole("button", { name: "Retire…" }));
		const dialog = await screen.findByRole("dialog");
		await user.click(within(dialog).getByRole("checkbox"));
		await user.click(
			within(dialog).getByRole("button", { name: "Retire workload" }),
		);
		expect(await within(dialog).findByRole("alert")).toHaveTextContent(
			/^Already retired .* ago \(2026-10-20T18:02:11Z\); nothing changed\.$/,
		);
		expect(
			within(dialog).queryByRole("button", { name: "Retire workload" }),
		).not.toBeInTheDocument();
	});

	it("says so for an id nothing is registered under", async () => {
		surface({
			workload: () => healthy,
			extra: [
				{
					method: "POST",
					path: `/api/v1/workloads/${db.id}/retire`,
					reply: { status: 404, problem: problem("not-found", 404) },
				},
			],
		});
		const user = userEvent.setup();
		renderApp(`/workloads/${db.id}`);
		await screen.findByTestId("status-card");
		await user.click(screen.getByRole("button", { name: "Retire…" }));
		const dialog = await screen.findByRole("dialog");
		await user.click(within(dialog).getByRole("checkbox"));
		await user.click(
			within(dialog).getByRole("button", { name: "Retire workload" }),
		);
		expect(await within(dialog).findByRole("alert")).toHaveTextContent(
			"No workload is registered under this id; nothing was retired.",
		);
	});

	it("draws a retired workload as retired, its live chrome quiet and its edits gone", async () => {
		// Its last record says offline, credential expired, table absent,
		// and degraded: none of it is live, and none of it is drawn as an
		// alarm.
		surface({
			workload: () => ({
				...db,
				lifecycle: "retired" as const,
				retired_at: "2026-10-20T18:02:11Z",
				sync: { ...db.sync, state: "offline" as const },
				health: {
					...db.health,
					telemetry_live: false,
					owned_table: { state: "absent", absent_since: minutesAgo(3000) },
					credential: {
						...db.health.credential,
						state: "expired" as const,
						lifecycle: "past-grace" as const,
						expires_at: minutesAgo(5000),
						last_presented: {
							serial: "3c9a",
							expires_at: minutesAgo(5000),
						},
					},
				},
			}),
		});
		renderApp(`/workloads/${db.id}`);
		const card = await screen.findByTestId("retired");
		expect(card).toHaveTextContent(
			/^Retired .* agoSince 2026-10-20T18:02:11Z its/,
		);
		expect(card).toHaveTextContent(/There is no un-retire/);
		expect(screen.getByTestId("retired-strip")).toHaveTextContent(/^Retired/);
		// The strip and the sidebar's open workload draw retired, not health.
		expect(
			within(screen.getByRole("navigation", { name: "Breadcrumb" })).getByRole(
				"img",
				{ name: "Retired" },
			),
		).toBeInTheDocument();
		expect(
			within(screen.getByRole("navigation", { name: "Sections" })).getByRole(
				"img",
				{ name: "Retired" },
			),
		).toBeInTheDocument();
		for (const k of ["removed", "offline", "credential", "degraded"]) {
			expect(screen.queryByTestId(`alert-${k}`)).not.toBeInTheDocument();
		}
		const status = screen.getByTestId("status-card");
		expect(status).toHaveTextContent(
			/^PolicyAs last recorded before the retirement; nothing here is live\./,
		);
		expect(within(status).getByTestId("credential-standing")).toHaveTextContent(
			/^refused · workload retired/,
		);
		// Its loss counters are history, not alarms.
		expect(
			within(status)
				.getByText("dropped flows")
				.nextElementSibling?.querySelector("[data-slot=status-glyph]"),
		).toBeNull();
		// Presented last, never in use; the re-enrollment path is not
		// offered for a workload nothing will renew.
		expect(within(status).getByText("presented")).toBeInTheDocument();
		expect(within(status).queryByText("in use")).not.toBeInTheDocument();
		expect(
			screen.queryByRole("link", { name: "Mint a provisioning token" }),
		).not.toBeInTheDocument();
		for (const name of ["Resend snapshot", "Retire…", "Edit labels"]) {
			expect(screen.queryByRole("button", { name })).not.toBeInTheDocument();
		}
		expect(
			screen.queryByRole("button", { name: "change…" }),
		).not.toBeInTheDocument();
	});
});

describe("credential card", () => {
	const at = (credential: Partial<Workload["health"]["credential"]>) => ({
		...db,
		sync: { ...db.sync, state: "synced" as const, error: "" },
		health: {
			...db.health,
			credential: {
				...db.health.credential,
				state: "renews" as const,
				last_error: "",
				...credential,
			},
		},
	});

	it("says a credential within the grace will recover by renewal until its end", async () => {
		surface({
			workload: () =>
				at({
					state: "expired",
					lifecycle: "in-grace",
					expires_at: minutesAgo(300),
					renewable_until: hoursFromNow(67),
				}),
		});
		renderApp(`/workloads/${db.id}`);
		const alert = await screen.findByTestId("alert-credential");
		expect(alert).toHaveTextContent(
			/^Credential expiredexpired 5h ago · will recover by renewal\. It may still renew until \d\d-\d\d \d\d:\d\d UTC \(in 2d\)/,
		);
		expect(
			screen.queryByRole("link", { name: "Mint a provisioning token" }),
		).not.toBeInTheDocument();
	});

	it("says a credential past the grace needs re-enrollment, and names the token path", async () => {
		const user = userEvent.setup();
		surface({
			workload: () =>
				at({
					state: "expired",
					lifecycle: "past-grace",
					expires_at: minutesAgo(5 * 24 * 60),
					renewable_until: minutesAgo(2 * 24 * 60),
				}),
			extra: [
				{
					method: "GET",
					path: "/api/v1/provisioning-tokens",
					reply: { status: 200, json: { tokens: [] } },
				},
			],
		});
		renderApp(`/workloads/${db.id}`);
		const alert = await screen.findByTestId("alert-credential");
		expect(alert).toHaveTextContent(
			/expired 5d ago · needs re-enrollment\. Its renewal grace ended 2d ago/,
		);
		const status = screen.getByTestId("status-card");
		const mint = within(status).getByRole("link", {
			name: "Mint a provisioning token",
		});
		expect(
			within(status).getByText(/nolateral-agent enroll/),
		).toBeInTheDocument();
		await user.click(mint);
		expect(
			await screen.findByRole("button", { name: "Mint token" }),
		).toBeInTheDocument();
	});

	it("says a valid credential renews by the two-thirds mark", async () => {
		surface({
			workload: () =>
				at({
					last_renewed_at: minutesAgo(7 * 60),
					expires_at: hoursFromNow(17),
					serial: "4e2b91",
				}),
		});
		renderApp(`/workloads/${db.id}`);
		const status = await screen.findByTestId("status-card");
		expect(within(status).getByTestId("credential-standing")).toHaveTextContent(
			/^valid · renews by \d\d-\d\d \d\d:\d\d UTC/,
		);
		expect(within(status).getByTestId("credential-standing")).toHaveTextContent(
			/Renewal begins by two thirds of its lifetime \(in 9h\), never later\./,
		);
		expect(within(status).getByTestId("credential-issued")).toHaveTextContent(
			/^4e2b91Last issued; expires in 17h\.$/,
		);
		// No stream has opened since the control plane began recording
		// it: nothing is said of the presented credential.
		expect(
			within(status).queryByTestId("credential-presented"),
		).not.toBeInTheDocument();
	});

	it("shows the credential in use beside the one issued, and marks a divergence", async () => {
		// INN-70: the live stream presents a credential other than the one
		// last issued.
		surface({
			workload: () =>
				at({
					serial: "4e2b91",
					expires_at: hoursFromNow(23),
					last_presented: { serial: "3c9a07", expires_at: hoursFromNow(6) },
				}),
		});
		renderApp(`/workloads/${db.id}`);
		const status = await screen.findByTestId("status-card");
		expect(within(status).getByText("in use")).toBeInTheDocument();
		const p = within(status).getByTestId("credential-presented");
		expect(p).toHaveTextContent(
			/^3c9a07 · not the one issuedOn the live sync stream; expires in 6h\./,
		);
		expect(p.querySelector("[data-status=alert]")).not.toBeNull();
		expect(within(status).getByTestId("credential-diverged")).toHaveTextContent(
			/a second party may be renewing this identity/,
		);
	});

	it("shows an agreeing credential in use plainly, and an offline one as presented last", async () => {
		const agree = at({
			serial: "4e2b91",
			last_presented: { serial: "4e2b91", expires_at: hoursFromNow(23) },
		});
		surface({ workload: () => agree });
		const { unmount } = renderApp(`/workloads/${db.id}`);
		let status = await screen.findByTestId("status-card");
		let p = within(status).getByTestId("credential-presented");
		expect(p).toHaveTextContent(/^4e2b91On the live sync stream/);
		expect(p.querySelector("[data-slot=status-glyph]")).toBeNull();
		unmount();

		surface({
			workload: () => ({
				...agree,
				sync: { ...agree.sync, state: "offline" as const },
				health: {
					...agree.health,
					credential: {
						...agree.health.credential,
						last_presented: { serial: "3c9a07", expires_at: hoursFromNow(6) },
					},
				},
			}),
		});
		renderApp(`/workloads/${db.id}`);
		status = await screen.findByTestId("status-card");
		expect(within(status).getByText("presented")).toBeInTheDocument();
		p = within(status).getByTestId("credential-presented");
		expect(p).toHaveTextContent(
			/^3c9a07What the last sync stream opened on; expires in 6h\.Not the credential last issued\.$/,
		);
		expect(p.querySelector("[data-slot=status-glyph]")).toBeNull();
	});
});

describe("flow-to-policy proposals", () => {
	it("previews only a single observed inbound source and port without writes", async () => {
		const { calls } = surface({
			extra: [
				{ method: "POST", path: "/api/v1/selectors/preview", reply: { status: 200, json: { count: 1, matched: [{ id: db.id, hostname: db.hostname, labels: db.labels }] } } },
				{ method: "POST", path: "/api/v1/policies/render-dryrun", reply: { status: 200, json: { state_version: "0", stale: false, workloads: [] } } },
			],
		});
		const user = userEvent.setup();
		renderApp(`/workloads/${db.id}/flows`);
		await user.click(await screen.findByRole("button", { name: "Propose policy for web-1 TCP 5432" }));
		const dialog = await screen.findByRole("dialog", { name: "Policy proposal" });
		expect(dialog).toHaveTextContent("10.0.0.10/32");
		await user.click(within(dialog).getByRole("radio", { name: "Block" }));
		expect(within(dialog).getByRole("button", { name: "Preview allow rule" })).toBeDisabled();
		expect(dialog).toHaveTextContent("Explicit block rules are not supported");
		await user.click(within(dialog).getByRole("radio", { name: "Allow" }));
		await user.click(within(dialog).getByRole("button", { name: "Preview allow rule" }));
		expect(await within(dialog).findByText("0 affected workloads")).toBeInTheDocument();
		expect(calls.filter(c => c.method !== "GET").map(c => c.path)).toEqual(["/api/v1/selectors/preview", "/api/v1/policies/render-dryrun"]);
		expect(calls.find(c => c.path === "/api/v1/policies/render-dryrun")?.body).toMatchObject({
			state_version: "0",
			rulesets: [{ scope: { env: ["prod"], role: ["db"] }, rules: [{ direction: "inbound", peers: [{ cidr: "10.0.0.10/32" }], entries: [{ protocol: "tcp", ports: ["5432"] }] }] }],
		});
	});
	it("does not render a proposal if the destination label scope is shared", async () => {
		const { calls } = surface({
			attack: observedAllowed as Rollup,
			extra: [{ method: "POST", path: "/api/v1/selectors/preview", reply: { status: 200, json: { count: 2, matched: [{ id: db.id }, { id: "another" }] } } }],
		});
		const user = userEvent.setup();
		renderApp(`/workloads/${db.id}/protection`);
		await user.click(await screen.findByRole("button", { name: "Propose policy for 10.0.4.9 TCP 5432" }));
		const dialog = await screen.findByRole("dialog", { name: "Policy proposal" });
		await user.click(within(dialog).getByRole("radio", { name: "Allow" }));
		await user.click(within(dialog).getByRole("button", { name: "Preview allow rule" }));
		expect(await within(dialog).findByRole("alert")).toHaveTextContent("do not uniquely select");
		expect(calls.some(c => c.path === "/api/v1/policies/render-dryrun")).toBe(false);
	});
	it("keeps an outbound proposal as intent only, with source and destination correctly oriented", async () => {
		const outbound = { ...flow({}), direction: "outbound" as const, dst_address: "192.0.2.9", peer: { kind: "address" as const, address: "192.0.2.9", labels: {} } };
		const { calls } = surface({ flows: () => ({ flows: [outbound], next_cursor: null }) });
		const user = userEvent.setup();
		renderApp(`/workloads/${db.id}/outbound`);
		await user.click(await screen.findByRole("button", { name: "Propose policy for 192.0.2.9 TCP 5432" }));
		const dialog = await screen.findByRole("dialog", { name: "Policy proposal" });
		expect(dialog).toHaveTextContent("Sourcedb-1Destination192.0.2.9");
		await user.click(within(dialog).getByRole("radio", { name: "Allow" }));
		expect(within(dialog).getByRole("button", { name: "Preview allow rule" })).toBeDisabled();
		expect(dialog).toHaveTextContent("Outbound policy rendering is not supported");
		expect(calls.some(c => c.method !== "GET")).toBe(false);
	});
});

it("saves an outbound block proposal into an existing template without changing its assignments", async () => {
	const outbound = { ...flow({}), direction: "outbound" as const, dst_address: "192.0.2.9", peer: { kind: "address" as const, address: "192.0.2.9", labels: {} } };
	const template = { id: "template-1", name: "Review", description: "", version: "2", ruleset_ids: ["existing-ruleset"], workload_ids: ["existing-workload"], draft_rules: [] };
	const { calls } = surface({
		flows: () => ({ flows: [outbound], next_cursor: null }),
		extra: [
			{ method: "GET", path: "/api/v1/policy-templates", reply: { status: 200, json: [template] } },
			{ method: "PUT", path: "/api/v1/policy-templates/template-1", reply: { status: 200, json: { ...template, version: "3" } } },
		],
	});
	const user = userEvent.setup();
	renderApp(`/workloads/${db.id}/outbound`);
	await user.click(await screen.findByRole("button", { name: "Propose policy for 192.0.2.9 TCP 5432" }));
	const dialog = await screen.findByRole("dialog", { name: "Policy proposal" });
	await user.click(within(dialog).getByRole("radio", { name: "Block" }));
	await user.click(within(dialog).getByRole("button", { name: "Save as draft" }));
	await waitFor(() => expect(within(dialog).getByRole("button", { name: "Save in template" })).toBeEnabled());
	await user.click(within(dialog).getByRole("button", { name: "Save in template" }));
	expect(await within(dialog).findByText(/Saved in Review/)).toBeInTheDocument();
	expect(calls.filter(c => c.method !== "GET")).toEqual([{ method: "PUT", path: "/api/v1/policy-templates/template-1", body: { name: "Review", description: "", ruleset_ids: ["existing-ruleset"], workload_ids: ["existing-workload"], draft_rules: [{ workload_id: db.id, direction: "outbound", action: "block", remote_cidr: "192.0.2.9/32", protocol: "tcp", port: 5432 }] } }]);
});

it("creates a new template with a pinned inbound allow proposal but no live ruleset or draft assignment", async () => {
	const { calls } = surface({
		extra: [
			{ method: "GET", path: "/api/v1/policy-templates", reply: { status: 200, json: [] } },
			{ method: "POST", path: "/api/v1/policy-templates", reply: { status: 201, json: { name: "New review" } } },
		],
	});
	const user = userEvent.setup();
	renderApp(`/workloads/${db.id}/flows`);
	await user.click(await screen.findByRole("button", { name: "Propose policy for web-1 TCP 5432" }));
	const dialog = await screen.findByRole("dialog", { name: "Policy proposal" });
	await user.click(within(dialog).getByRole("radio", { name: "Allow" }));
	await user.click(within(dialog).getByRole("button", { name: "Save as draft" }));
	await user.type(await within(dialog).findByLabelText("New template name"), "New review");
	await user.click(within(dialog).getByRole("button", { name: "Save in template" }));
	expect(await within(dialog).findByText(/Saved in New review/)).toBeInTheDocument();
	expect(calls.filter(c => c.method !== "GET")).toEqual([{ method: "POST", path: "/api/v1/policy-templates", body: { name: "New review", description: "", ruleset_ids: [], workload_ids: [], draft_rules: [{ workload_id: db.id, direction: "inbound", action: "allow", remote_cidr: "10.0.0.10/32", protocol: "tcp", port: 5432 }] } }]);
});
