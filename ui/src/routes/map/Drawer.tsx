import { useEffect, useMemo, useState } from "react";
import { Link } from "react-router";
import { listFlows } from "@/api/fleet";
import type { Flow, FlowsPage, Peer, Selector, Workload } from "@/api/schema";
import {
	Eyebrow,
	LabelChip,
	ModePill,
	VerdictPill,
	verdicts,
} from "@/components/fleet/status";
import { Icon } from "@/components/Icon";
import { LoadingRow, ProblemNotice } from "@/components/Problem";
import { SeverityNote, StatusBadge } from "@/components/StatusGlyph";
import { Button } from "@/components/ui/button";
import { count, since } from "@/lib/format";
import { asProblem, useResource } from "@/lib/resource";
import { cn } from "@/lib/utils";
import { type PairContext, pairLink } from "../policy/link";
import { rulesetsSelecting } from "../policy/target";
import { ModeLine, subtitle } from "./Graph";
import {
	keylessId,
	type MapEdge,
	type MapModel,
	type MapNode,
	type Pair,
	precedence,
	type Selection,
	unlabeledId,
} from "./model";
import { peerName } from "./names";

// The drawer beside either take. An edge opens its decisions, the rule
// it suggests, and its pairs; a pair opens its stored windows from
// GET /flows. A node opens its members and its edges.

export function Drawer({
	model,
	workloads,
	selection,
	groupKey,
	scope,
	from,
	to,
	onSelect,
}: {
	model: MapModel;
	workloads: Workload[];
	selection: Exclude<Selection, null>;
	groupKey: string;
	scope: readonly string[];
	from: string;
	to: string;
	onSelect: (s: Selection) => void;
}) {
	const nodes = new Map(model.nodes.map((n) => [n.id, n]));
	return (
		<aside
			aria-label={
				selection.kind === "edge" ? "Traffic between groups" : "Group"
			}
			className="absolute top-3 right-3 bottom-12 z-10 flex w-[344px] flex-col overflow-hidden rounded-panel border border-overlay bg-popover shadow-sheet"
		>
			{selection.kind === "edge" ? (
				model.edges.find((e) => e.id === selection.id)?.pairs.length === 0 ? (
					<OutboundDrawer edge={model.edges.find((e) => e.id === selection.id) as MapEdge} nodes={nodes} onClose={() => onSelect(null)} />
				) : (
				<EdgeDrawer
					key={selection.id}
					edge={model.edges.find((e) => e.id === selection.id) as MapEdge}
					nodes={nodes}
					groupKey={groupKey}
					scope={scope}
					from={from}
					to={to}
					onClose={() => onSelect(null)}
				/>
				)
			) : (
				<NodeDrawer
					key={selection.id}
					node={nodes.get(selection.id) as MapNode}
					model={model}
					nodes={nodes}
					workloads={workloads}
					groupKey={groupKey}
					onSelect={onSelect}
				/>
			)}
		</aside>
	);
}

function Header({
	eyebrow,
	onClose,
	children,
}: {
	eyebrow: string;
	onClose: () => void;
	children: React.ReactNode;
}) {
	return (
		<div className="flex flex-col gap-2 border-b border-hairline px-5 pt-4 pb-[18px]">
			<div className="flex items-center gap-2">
				<Eyebrow>{eyebrow}</Eyebrow>
				<Button
					variant="ghost"
					size="sm"
					onClick={onClose}
					aria-label="Close"
					className="-mr-1.5 ml-auto size-6 px-0 text-tertiary"
				>
					<Icon name="x" />
				</Button>
			</div>
			{children}
		</div>
	);
}

// Source-side observations are visibility only. Do not construct inbound
// policy suggestions from them, even when the destination is managed.
function OutboundObservations({ edge }: { edge: MapEdge }) {
	const pairs = edge.outboundPairs ?? [];
	if (pairs.length === 0) return null;
	return (
		<section className="border-t border-hairline pt-3 pb-3" aria-label="Outbound observations">
			<Eyebrow>Outbound observations · {count(edge.outboundConnections ?? 0)}</Eyebrow>
			<p className="py-2 type-caption text-tertiary">
				Source-side observations, not destination policy verdicts. Not added to inbound counts.
			</p>
			<ul className="flex flex-col gap-2">
				{pairs.map((p) => (
					<li key={p.reporter.id + "|" + p.peer.kind + "|" + (p.peer.workload_id ?? p.peer.address_group_id ?? p.peer.address ?? "")} className="border-t border-hairline pt-2 type-dense">
						<Link to={`/workloads/${p.reporter.id}/outbound`} className="link">{p.reporter.hostname || p.reporter.id}</Link>
						{" → "}{peerName(p.peer)}
						<span className="block type-caption text-secondary">{count(p.connections)} observations · {since(p.lastSeen)}</span>
					</li>
				))}
			</ul>
		</section>
	);
}

function OutboundDrawer({ edge, nodes, onClose }: {
	edge: MapEdge;
	nodes: Map<string, MapNode>;
	onClose: () => void;
}) {
	return (
		<>
			<Header eyebrow="Outbound visibility" onClose={onClose}>
				<div className="type-dialog-title font-mono">{nodes.get(edge.source)?.title} → {nodes.get(edge.target)?.title}</div>
				<p className="type-dense text-secondary">No destination-side policy evidence for this edge in the selected range.</p>
			</Header>
			<div className="min-h-0 flex-1 overflow-auto px-5 pb-5">
				<OutboundObservations edge={edge} />
			</div>
		</>
	);
}

function DecisionCount({
	verdict,
	n,
}: {
	verdict: Pair["verdict"];
	n: number;
}) {
	const v = verdicts[verdict];
	return (
		<StatusBadge status={v.status} variant="tinted">
			{v.label}
			<span className="ml-1.5 type-mono-xs">{count(n)}</span>
		</StatusBadge>
	);
}

// note is the edge's one-line reading, by the decision that takes
// precedence and what the destination group's listed members run in.
function note(e: MapEdge, to: MapNode): string {
	const only = (m: string) => {
		const entries = Object.entries(to.modes).filter(([, c]) => (c ?? 0) > 0);
		return entries.length === 1 && entries[0][0] === m;
	};
	switch (e.decision) {
		case "observed":
			return only("visibility")
				? `${to.title} is in visibility mode — no policy was evaluated. Drawing a rule now prepares for simulation.`
				: "No policy was evaluated for these connections: their workloads were in visibility mode when they were recorded.";
		case "would_block":
			return only("simulation")
				? `${to.title} is simulating. This traffic still flows, but the current ruleset would drop it if enforced.`
				: "This traffic still flowed, but the ruleset in force would have dropped it had its workloads been enforced.";
		case "blocked":
			return only("enforced")
				? `${to.title} is enforced. These connections were dropped on the host.`
				: "These connections were dropped on the host.";
		default:
			return `Permitted by an enabled rule in ${to.title}'s rendered policy.`;
	}
}

function hostBits(addr: string): string {
	return addr.includes(":") ? "128" : "32";
}

// peerSelector is how a rule would name the edge's source, derived from
// the edge alone: the group's requirement, with the map's scope
// requirements when every source workload carries them too; the address
// group; or the addresses themselves.
export function peerSelector(
	e: MapEdge,
	from: MapNode,
	groupKey: string,
	scope: readonly string[],
): string {
	switch (from.kind) {
		case "managed": {
			const shared = scope.filter((req) => {
				const [k, v] = req.split("=");
				return (
					k !== groupKey &&
					e.pairs.every((p) => p.src.labels[k as string] === v)
				);
			});
			return [from.selector ?? "", ...shared].join(" AND ");
		}
		case "address-group":
			return `address group ${from.title}`;
		case "unknown": {
			const addrs = [
				...new Set(
					e.pairs.filter((p) => p.src.kind === "address").map((p) => p.peerKey),
				),
			];
			if (addrs.length === 0)
				return "none: the sources' stored kind is not recognized";
			const first = `cidr ${addrs[0]}/${hostBits(addrs[0])}`;
			return addrs.length > 1 ? `${first} (+${addrs.length - 1})` : first;
		}
		case "keyless":
			return `none: the sources carry no ${groupKey} label`;
		default:
			return "none: the sources carry no labels";
	}
}

// sharedScope is the map's scope requirements, outside the grouping key,
// that every one of a set of label maps carries.
function sharedScope(
	scope: readonly string[],
	groupKey: string,
	labels: readonly Record<string, string>[],
): Selector {
	const sel: Selector = {};
	for (const req of scope) {
		const at = req.indexOf("=");
		const k = req.slice(0, at);
		const v = req.slice(at + 1);
		if (k !== groupKey && labels.every((l) => l[k] === v)) {
			sel[k] = [...(sel[k] ?? []), v];
		}
	}
	return sel;
}

// groupSelector is a managed group's requirement as a selector.
function groupSelector(n: MapNode): Selector {
	const sel = n.selector ?? "";
	const at = sel.indexOf("=");
	return at < 0 ? {} : { [sel.slice(0, at)]: [sel.slice(at + 1)] };
}

// rulePeers is the edge's source as a rule names it, the same derivation
// peerSelector prints: the group's requirement with the scope its
// sources share, the address group, or the addresses themselves; none
// for sources no rule can name.
export function rulePeers(
	e: MapEdge,
	from: MapNode,
	groupKey: string,
	scope: readonly string[],
): Peer[] {
	switch (from.kind) {
		case "managed":
			return [
				{
					workloads: {
						...groupSelector(from),
						...sharedScope(
							scope,
							groupKey,
							e.pairs.map((p) => p.src.labels),
						),
					},
				},
			];
		case "address-group":
			return from.addressGroupId
				? [{ address_group: from.addressGroupId }]
				: [];
		case "unknown":
			return [
				...new Set(
					e.pairs.filter((p) => p.src.kind === "address").map((p) => p.peerKey),
				),
			].map((a) => ({ cidr: `${a}/${hostBits(a)}` }));
		default:
			return [];
	}
}

// destScope is the scope a new ruleset for the edge's destination starts
// from: the destination group's requirement with the map's scope its
// workloads share; none for a group no selector can name.
export function destScope(
	e: MapEdge,
	to: MapNode,
	groupKey: string,
	scope: readonly string[],
): Selector | null {
	if (to.kind !== "managed") return null;
	return {
		...groupSelector(to),
		...sharedScope(
			scope,
			groupKey,
			e.pairs.map((p) => p.dst.labels),
		),
	};
}

function service(f: Flow): string {
	return f.service.port === 0
		? f.service.protocol
		: `${f.service.protocol}/${f.service.port}`;
}

function EdgeDrawer({
	edge: e,
	nodes,
	groupKey,
	scope,
	from,
	to,
	onClose,
}: {
	edge: MapEdge;
	nodes: Map<string, MapNode>;
	groupKey: string;
	scope: readonly string[];
	from: string;
	to: string;
	onClose: () => void;
}) {
	const src = nodes.get(e.source) as MapNode;
	const dst = nodes.get(e.target) as MapNode;
	const pairKey = (p: Pair) => `${p.dst.id}|${p.peerKey}|${p.verdict}`;
	const [open, setOpen] = useState<string | null>(
		e.pairs.length === 1 ? pairKey(e.pairs[0]) : null,
	);
	const [read, setRead] = useState<PairRead | null>(null);
	const services = read?.services ?? null;
	const opened = e.pairs.find((p) => pairKey(p) === open) ?? null;
	// The ruleset a rule drawn from this edge belongs in: one whose scope
	// selects the edge's destination workloads, resolved by the control
	// plane.
	const dstIds = useMemo(() => [...new Set(e.pairs.map((p) => p.dst.id))], [e]);
	const { resource: target } = useResource(
		() => rulesetsSelecting(dstIds),
		[dstIds],
	);
	// The opened pair's windows may attribute its traffic to a rule; the
	// ruleset holding that rule is where the link lands, with the rule
	// pointed at. Otherwise the first ruleset selecting the destination.
	const attributed =
		target.status === "ready" && read?.rule
			? (target.data.find((t) =>
					t.ruleset.rules.some((r) => r.id === read.rule),
				) ?? null)
			: null;
	const chosen =
		attributed ?? (target.status === "ready" ? (target.data[0] ?? null) : null);
	const pair: PairContext = {
		via: "map",
		peers: rulePeers(e, src, groupKey, scope),
		services: services ?? [],
		rule: attributed ? read?.rule : null,
	};
	const link = chosen
		? pairLink({ ruleset: chosen.ruleset.name }, pair)
		: pairLink({ scope: destScope(e, dst, groupKey, scope) }, pair);

	return (
		<>
			<Header eyebrow="Traffic between groups" onClose={onClose}>
				<div className="flex items-center gap-2 type-dialog-title font-mono">
					<span>{src.title}</span>
					<span className="text-disabled" aria-hidden="true">
						→
					</span>
					<span className="sr-only">to</span>
					<span>{dst.title}</span>
				</div>
				<div className="flex flex-wrap gap-1.5">
					{precedence
						.filter((v) => e.byDecision[v])
						.map((v) => (
							<DecisionCount
								key={v}
								verdict={v}
								n={e.byDecision[v]?.connections ?? 0}
							/>
						))}
				</div>
				<p className="type-dense text-secondary">{note(e, dst)}</p>
			</Header>
			<div className="flex flex-col gap-2 border-b border-hairline px-5 py-[18px]">
				<Eyebrow>Draw a rule from this</Eyebrow>
				<dl className="flex flex-col gap-1.5 rounded-panel border border-overlay bg-canvas px-3 py-2.5 type-dense">
					<div className="flex gap-2">
						<dt className="w-[60px] shrink-0 type-control text-tertiary">
							ruleset
						</dt>
						<dd className="type-mono-sm break-words" data-testid="rule-ruleset">
							{target.status === "loading" ? (
								<span className="text-tertiary">…</span>
							) : target.status === "error" ? (
								<span className="font-sans text-tertiary">
									could not be resolved:{" "}
									{target.error.problem.detail ?? target.error.problem.title}
								</span>
							) : chosen ? (
								<>
									{chosen.ruleset.name}
									{chosen.ruleset.enabled === false ? (
										<span className="font-sans text-tertiary"> (disabled)</span>
									) : null}
									{target.data.length > 1 ? (
										<span className="font-sans text-tertiary">
											{" "}
											and {target.data.length - 1} more
										</span>
									) : null}
								</>
							) : (
								<span className="font-sans text-tertiary">
									no ruleset's scope selects {dst.title} yet
								</span>
							)}
						</dd>
					</div>
					<div className="flex gap-2">
						<dt className="w-[60px] shrink-0 type-control text-tertiary">
							peers
						</dt>
						<dd className="type-mono-sm break-words" data-testid="rule-peers">
							{peerSelector(e, src, groupKey, scope)}
						</dd>
					</div>
					<div className="flex gap-2">
						<dt className="w-[60px] shrink-0 type-control text-tertiary">
							services
						</dt>
						<dd className="type-mono-sm" data-testid="rule-services">
							{services && services.length > 0 ? (
								services.join(", ")
							) : (
								<span className="font-sans text-tertiary">
									open a pair below to read its services
								</span>
							)}
						</dd>
					</div>
				</dl>
				<div className="flex items-center gap-2">
					<Button size="sm" asChild>
						<Link to={link}>Open in policy editor</Link>
					</Button>
					<span
						className="type-caption text-tertiary"
						data-testid="editor-effect"
					>
						{chosen
							? `${attributed ? "Opens the rule that admitted the opened pair." : "Opens a new rule from these peers and services, unsaved."} ${
									chosen.ruleset.enabled === false
										? "This ruleset is disabled: saving changes nothing until it is enabled."
										: `Saving takes effect immediately for ${count(chosen.inScope)} ${chosen.inScope === 1 ? "workload" : "workloads"}.`
								}`
							: target.status === "ready"
								? "Start a ruleset whose scope selects these workloads, with a new rule from these peers and services."
								: null}
					</span>
				</div>
			</div>
			<div className="px-5 pt-[18px] pb-1.5">
				<Eyebrow>
					Workload pairs on this edge ·{" "}
					<span className="type-mono-xs">{e.pairs.length}</span>
				</Eyebrow>
			</div>
			<div className="min-h-0 flex-1 overflow-auto px-5 pb-5">
				<OutboundObservations edge={e} />
				<ul className="flex flex-col">
					{e.pairs.map((p) => {
						const k = pairKey(p);
						const isOpen = k === open;
						const v = verdicts[p.verdict];
						return (
							<li key={k} className="border-t border-hairline">
								<button
									type="button"
									aria-expanded={isOpen}
									onClick={() => {
										setOpen(isOpen ? null : k);
										setRead(null);
									}}
									className={cn(
										"grid h-row-pitch w-full cursor-pointer grid-cols-[1fr_auto_auto] items-center gap-x-3 px-2 text-left type-mono-sm",
										isOpen ? "bg-wash-selected" : "hover:bg-wash-hover",
									)}
								>
									<span className="min-w-0 truncate">
										{peerName(p.src)}
										<span className="text-tertiary"> → </span>
										{p.dst.hostname}
									</span>
									<span className="inline-flex items-center gap-1.5 text-primary">
										{v.glyph}
										{count(p.connections)}
										<span className="sr-only"> {v.label}</span>
									</span>
									<span className="w-[34px] text-right text-secondary">
										{since(p.lastSeen)}
									</span>
								</button>
								{isOpen && opened ? (
									<PairFlows
										pair={opened}
										from={from}
										to={to}
										onRead={setRead}
									/>
								) : null}
							</li>
						);
					})}
				</ul>
			</div>
		</>
	);
}

// The pair flows table, in the table pattern: a header row in the mono
// meta label, 40px body rows over hairlines.
const th =
	"h-row-header border-b border-hairline px-3 text-left whitespace-nowrap type-meta-label text-tertiary";
const td = "h-row-pitch border-b border-hairline px-3 py-2 type-dense";

// PairRead is what an opened pair's windows say: the services the pair
// reached, and the authored rule its admitted windows name, if any.
export interface PairRead {
	services: string[];
	rule: string | null;
}

// PairFlows is one pair's stored windows under the pair's decision,
// newest first, from GET /flows with the workload and peer filters.
function PairFlows({
	pair,
	from,
	to,
	onRead,
}: {
	pair: Pair;
	from: string;
	to: string;
	onRead: (r: PairRead) => void;
}) {
	const filter = useMemo(
		() => ({
			workload: pair.dst.id,
			direction: "inbound" as const,
			peer: pair.peerKey,
			verdict: pair.verdict,
			from,
			to,
		}),
		[pair, from, to],
	);
	const { resource, reload } = useResource(() => listFlows(filter), [filter]);
	const [pages, setPages] = useState<FlowsPage[]>([]);
	const [more, setMore] = useState<{ loading: boolean; error?: string }>({
		loading: false,
	});
	useEffect(() => {
		if (resource.status === "ready") setPages([resource.data]);
	}, [resource]);
	const rows = useMemo(() => pages.flatMap((p) => p.flows), [pages]);
	const cursor = pages.at(-1)?.next_cursor ?? null;
	useEffect(() => {
		if (rows.length === 0) return;
		const admitted = rows.find(
			(f) => f.verdict === "allowed" && f.rule?.authored_rule_id,
		);
		onRead({
			services: [...new Set(rows.map(service))].sort(),
			rule: admitted?.rule?.authored_rule_id ?? null,
		});
	}, [rows, onRead]);

	async function loadMore() {
		if (!cursor) return;
		setMore({ loading: true });
		try {
			const page = await listFlows(filter, cursor);
			setPages((p) => [...p, page]);
			setMore({ loading: false });
		} catch (err) {
			setMore({ loading: false, error: asProblem(err).message });
		}
	}

	if (resource.status === "loading") return <LoadingRow what="flows" />;
	if (resource.status === "error") {
		return (
			<ProblemNotice what="flows" error={resource.error} onRetry={reload} />
		);
	}
	return (
		<div className="flex flex-col gap-2 pt-1 pb-3" data-testid="pair-flows">
			<div className="overflow-hidden rounded-panel border border-overlay">
				<table className="w-full border-collapse">
					<caption className="sr-only">Stored windows of this pair</caption>
					<thead>
						<tr className="h-row-header">
							<th className={th}>Service</th>
							<th className={th}>Decision</th>
							<th className={cn(th, "text-right")}>Conns</th>
							<th className={cn(th, "text-right")}>Last seen</th>
						</tr>
					</thead>
					<tbody>
						{rows.map((f) => (
							<tr
								key={f.id}
								className="h-row-pitch [&:last-child>td]:border-b-0"
							>
								<td className={cn(td, "type-mono-data")}>{service(f)}</td>
								<td className={td}>
									<VerdictPill verdict={f.verdict} />
								</td>
								<td className={cn(td, "text-right type-mono-data")}>
									{count(f.connection_count)}
								</td>
								<td
									className={cn(td, "text-right type-mono-data text-secondary")}
								>
									{since(f.last_seen)}
								</td>
							</tr>
						))}
					</tbody>
				</table>
			</div>
			<div className="flex items-center gap-3 type-caption">
				<Link to={`/workloads/${pair.dst.id}`} className="link">
					Open {pair.dst.hostname}
				</Link>
				{cursor ? (
					<button
						type="button"
						onClick={loadMore}
						disabled={more.loading}
						className="cursor-pointer link"
					>
						{more.loading ? "Loading…" : "Load more windows"}
					</button>
				) : null}
				{more.error ? (
					<SeverityNote level="error" role="alert">
						{more.error}
					</SeverityNote>
				) : null}
			</div>
		</div>
	);
}

function NodeDrawer({
	node: n,
	model,
	nodes,
	workloads,
	groupKey,
	onSelect,
}: {
	node: MapNode;
	model: MapModel;
	nodes: Map<string, MapNode>;
	workloads: Workload[];
	groupKey: string;
	onSelect: (s: Selection) => void;
}) {
	const eyebrow = {
		managed: "Label group",
		keyless: `Workloads without a ${groupKey} label`,
		unlabeled: "Unlabeled workloads",
		"address-group": "Address group",
		unknown: "Unknown peers",
	}[n.kind];
	const inbound = model.edges.filter((e) => e.target === n.id);
	const outbound = model.edges.filter((e) => e.source === n.id);
	const listed = new Map(workloads.map((w) => [w.id, w]));
	// Members seen only as sources outside the scope are named as their
	// pairs name them.
	const sourceNames = new Map<string, string>();
	for (const e of outbound) {
		for (const p of e.pairs) {
			if (p.src.kind === "workload" && p.src.workload_id)
				sourceNames.set(p.src.workload_id, peerName(p.src));
		}
	}
	for (const e of inbound) {
		for (const p of e.pairs) sourceNames.set(p.dst.id, p.dst.hostname);
	}
	for (const e of [...inbound, ...outbound]) {
		for (const p of e.outboundPairs ?? []) {
			sourceNames.set(p.reporter.id, p.reporter.hostname);
			if (p.peer.workload_id) sourceNames.set(p.peer.workload_id, peerName(p.peer));
		}
	}
	const edgeRow = (e: MapEdge, dir: "in" | "out") => {
		const other = nodes.get(dir === "in" ? e.source : e.target);
		const v = verdicts[e.decision];
		return (
			<li key={e.id} className="border-t border-hairline">
				<button
					type="button"
					onClick={() => onSelect({ kind: "edge", id: e.id })}
					className="grid h-row-pitch w-full cursor-pointer grid-cols-[1fr_auto] items-center gap-x-3 px-2 text-left type-mono-sm hover:bg-wash-hover"
				>
					<span className="truncate">
						<span className="text-tertiary">{dir === "in" ? "← " : "→ "}</span>
						{other?.title}
					</span>
					<span className="inline-flex items-center gap-1.5 text-primary">
						{v.glyph}
						{count(e.byDecision[e.decision]?.connections ?? e.connections)}
					</span>
				</button>
			</li>
		);
	};

	return (
		<>
			<Header eyebrow={eyebrow} onClose={() => onSelect(null)}>
				<div className="type-dialog-title font-mono">{n.title}</div>
				{n.selector ? (
					<div>
						<LabelChip
							k={n.selector.split("=")[0] as string}
							v={n.selector.slice(n.selector.indexOf("=") + 1)}
						/>
					</div>
				) : null}
				<div className="flex flex-col gap-0.5 type-mono-xs">
					<span className="text-secondary">{subtitle(n)}</span>
					<ModeLine n={n} />
				</div>
				{n.id === unlabeledId ? (
					<p className="type-dense text-secondary">
						These workloads carry no labels, so no ruleset's scope selects them
						and no rule can name them as peers.
					</p>
				) : null}
				{n.id === keylessId ? (
					<p className="type-dense text-secondary">
						These workloads carry labels, but none under {groupKey}.
					</p>
				) : null}
			</Header>
			<div className="min-h-0 flex-1 overflow-auto px-5 pb-5">
				{inbound.length > 0 ? (
					<section className="pt-4">
						<Eyebrow className="pb-1.5">Inbound · {inbound.length}</Eyebrow>
						<ul>{inbound.map((e) => edgeRow(e, "in"))}</ul>
					</section>
				) : null}
				{outbound.length > 0 ? (
					<section className="pt-4">
						<Eyebrow className="pb-1.5">Outbound · {outbound.length}</Eyebrow>
						<ul>{outbound.map((e) => edgeRow(e, "out"))}</ul>
					</section>
				) : null}
				{n.workloadIds.length > 0 ? (
					<section className="pt-4">
						<Eyebrow className="pb-1.5">
							Workloads · {n.workloadIds.length}
						</Eyebrow>
						<ul>
							{n.workloadIds.map((id) => {
								const w = listed.get(id);
								return (
									<li
										key={id}
										className="flex h-row-pitch items-center gap-2 border-t border-hairline px-2"
									>
										<Link
											to={`/workloads/${id}`}
											className="min-w-0 flex-1 truncate type-mono-sm link"
										>
											{w?.hostname ?? sourceNames.get(id) ?? id}
										</Link>
										{w && w.health.dropped_flow_records > 0 ? (
											<SeverityNote level="alert" className="type-mono-xs">
												<span title="This workload's agent dropped flow records">
													{count(w.health.dropped_flow_records)} dropped
												</span>
											</SeverityNote>
										) : null}
										{w ? (
											<ModePill mode={w.mode} />
										) : (
											<span className="type-caption text-tertiary">
												outside scope
											</span>
										)}
									</li>
								);
							})}
						</ul>
					</section>
				) : null}
				{n.kind === "address-group" ? (
					<section className="pt-4">
						<Eyebrow className="pb-1.5">CIDRs</Eyebrow>
						<ul className="type-mono-sm">
							{(n.cidrs ?? []).map((c) => (
								<li
									key={c}
									className="flex h-row-pitch items-center border-t border-hairline px-2"
								>
									{c}
								</li>
							))}
						</ul>
					</section>
				) : null}
				{n.kind === "unknown" ? (
					<section className="pt-4">
						<Eyebrow className="pb-1.5">Peer addresses</Eyebrow>
						<ul className="type-mono-sm">
							{n.addresses.map((a) => (
								<li
									key={a}
									className="flex h-row-pitch items-center border-t border-hairline px-2"
								>
									{a}
								</li>
							))}
							{n.unrecognized.map((a) => (
								<li
									key={`u:${a}`}
									className="flex items-center gap-2 border-t border-hairline px-2 py-2"
								>
									<span>{a}</span>
									<span className="type-caption text-tertiary">
										stored with a peer kind this console does not recognize
									</span>
								</li>
							))}
						</ul>
					</section>
				) : null}
			</div>
		</>
	);
}
