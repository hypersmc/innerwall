import { useEffect, useMemo, useState } from "react";
import { listFlows } from "@/api/fleet";
import { usePermissions } from "@/auth/permissions";
import type { Flow, FlowsPage, RenderedPolicy, Verdict } from "@/api/schema";
import { LabelChip, VerdictPill, verdicts } from "@/components/fleet/status";
import { LoadingRow, ProblemNotice } from "@/components/Problem";
import { SeverityNote, StatusGlyph } from "@/components/StatusGlyph";
import { Button } from "@/components/ui/button";
import { count, labelPairs, since } from "@/lib/format";
import { asProblem, useResource } from "@/lib/resource";
import { cn } from "@/lib/utils";
import { FilterPanel, type Filters, type FilterValue } from "./FilterPanel";
import { FlowProposalButton } from "./FlowProposal";
import type { ScreenRange, ScreenRangeKey } from "./range";
import { indexRules, matchedRule, peerNote, type RuleIndex } from "./rules";

const order: Verdict[] = ["allowed", "would_block", "blocked", "observed"];

// The flow facets the panel filters by, read from a row as the table
// shows it.
function portOf(f: Flow): string {
	return f.service.protocol === "icmp"
		? "icmp"
		: `${f.service.protocol}/${f.service.port}`;
}

function remoteAddress(f: Flow): string {
	return f.direction === "outbound" ? f.dst_address : f.src_address;
}

function sourceOf(f: Flow): string {
	return f.peer.workload_id ?? f.peer.address_group_id ?? remoteAddress(f);
}

function ruleOf(f: Flow, rules: RuleIndex): { key: string; label: string } {
	const r = matchedRule(f, rules);
	if (!f.rule)
		return { key: `none:${f.verdict === "observed"}`, label: r.text };
	return {
		key: f.rule.id,
		label: [r.text, r.id].filter(Boolean).join(" "),
	};
}

// tally counts the rows per facet value, keeping the first row's
// presentation of each.
function tally<T extends { key: string }>(
	rows: Flow[],
	facet: (f: Flow) => T,
): (T & { count: number })[] {
	const m = new Map<string, T & { count: number }>();
	for (const f of rows) {
		const v = facet(f);
		const had = m.get(v.key);
		if (had) had.count += 1;
		else m.set(v.key, { ...v, count: 1 });
	}
	return [...m.values()].sort(
		(a, b) => b.count - a.count || a.key.localeCompare(b.key),
	);
}

// FlowsTab is the workload's stored flow windows over the screen's
// range, newest first, a page at a time. Each row is one reporting window
// of one source and service as ingestion stored it. The filter panel
// narrows the rows loaded so far, by decision, port, source, and matched
// rule, and by text; its counts are of the loaded rows. The result line
// says how many rows are loaded of the range's total (the rollup's, the
// tab's own count), how many of them match when a filter is on, and that
// the panel counts the loaded rows. A column no loaded row has a value
// for (Process, where the agent reports none) is left out until one does.
export function FlowsTab({
	workload,
	direction = "inbound",
	range,
	onRange,
	total,
	policy,
}: {
	workload: string;
	direction?: "inbound" | "outbound";
	range: ScreenRange;
	onRange: (key: ScreenRangeKey) => void;
	total: number | undefined;
	policy: RenderedPolicy | null;
}) {
	const { canEdit } = usePermissions();
	const [pages, setPages] = useState<FlowsPage[]>([]);
	const [more, setMore] = useState<{ loading: boolean; error?: string }>({
		loading: false,
	});
	const [filters, setFilters] = useState<Filters>({});
	const [search, setSearch] = useState("");
	const rules = useMemo(() => indexRules(policy), [policy]);

	const filter = useMemo(
		() => ({ workload, direction, from: range.from }),
		[workload, direction, range.from],
	);
	const { resource, reload } = useResource(() => listFlows(filter), [filter]);
	useEffect(() => {
		if (resource.status === "ready") setPages([resource.data]);
	}, [resource]);

	const loaded = pages.flatMap((p) => p.flows);
	const cursor = pages.at(-1)?.next_cursor ?? null;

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

	const decisions: FilterValue[] = order.map((v) => ({
		key: v,
		label: verdicts[v].label,
		glyph: <StatusGlyph status={verdicts[v].status} size="md" />,
		count: loaded.filter((f) => f.verdict === v).length,
	}));
	const ports = tally(loaded, (f) => ({ key: portOf(f), label: portOf(f) }));
	const sources = tally(loaded, (f) => ({
		key: sourceOf(f),
		label: f.peer.name ?? remoteAddress(f),
		annotation: f.peer.workload_id
			? undefined
			: f.peer.address_group_id
				? "address group"
				: "not managed",
	}));
	const matched = tally(loaded, (f) => ruleOf(f, rules)).sort(
		(a, b) =>
			Number(b.key.startsWith("none:")) - Number(a.key.startsWith("none:")),
	);

	const q = search.trim().toLowerCase();
	const facets: Record<string, (f: Flow) => string> = {
		decision: (f) => f.verdict,
		port: portOf,
		source: sourceOf,
		rule: (f) => ruleOf(f, rules).key,
	};
	const rows = loaded.filter((f) => {
		for (const [g, chosen] of Object.entries(filters)) {
			if (chosen.size > 0 && !chosen.has(facets[g]?.(f) ?? "")) return false;
		}
		if (q === "") return true;
		const rule = matchedRule(f, rules);
		return [
			remoteAddress(f),
			peerNote(f.peer),
			portOf(f),
			f.process_name ?? "",
			rule.text,
			rule.id ?? "",
			verdicts[f.verdict].label,
		].some((t) => t.toLowerCase().includes(q));
	});
	const chosenDecisions = order.filter((v) => filters.decision?.has(v));
	const filtering = q !== "" || Object.values(filters).some((c) => c.size > 0);
	const process = loaded.some((f) => f.process_name);

	return (
		<div className="flex min-h-0 flex-1">
			<FilterPanel
				label={`Filter ${direction} flows`}
				search={search}
				onSearch={setSearch}
				placeholder="Search flows"
				range={range}
				onRange={onRange}
				filters={filters}
				onFilters={setFilters}
				groups={[
					{ key: "decision", title: "Decision", values: decisions },
					{
						key: "port",
						title: "Port",
						values: ports.map((p) => ({ ...p, mono: true })),
					},
					{
						key: "source",
						title: direction === "outbound" ? "Destination" : "Source",
						values: sources.map((s) => ({ ...s, mono: true })),
					},
					{
						key: "rule",
						title: "Matched rule",
						values: matched.map((r) => ({ ...r, mono: true })),
					},
				]}
			/>
			<div className="flex min-w-0 flex-1 flex-col gap-3 overflow-auto px-8 pt-5 pb-6">
				<div
					className="flex h-7 shrink-0 items-center gap-2 type-dense text-secondary"
					data-testid="flows-result"
				>
					{filtering ? (
						<span>
							<span className="type-mono-data text-primary">
								{count(rows.length)}
							</span>{" "}
							match ·{" "}
						</span>
					) : null}
					<span>
						<span className="type-mono-data text-primary">
							{count(loaded.length)}
						</span>
						{total !== undefined ? (
							<>
								{" "}
								of{" "}
								<span className="type-mono-data">
									{count(Math.max(total, loaded.length))}
								</span>
							</>
						) : null}{" "}
						loaded
					</span>
					{chosenDecisions.map((v) => (
						<VerdictPill key={v} verdict={v} />
					))}
					<span className="ml-auto type-caption text-tertiary">
						filter counts cover loaded rows
					</span>
				</div>
				{resource.status === "error" ? (
					<div>
						<ProblemNotice
							what="flows"
							error={resource.error}
							onRetry={reload}
						/>
					</div>
				) : (
					<table className="w-full min-w-[724px] border-separate border-spacing-0 overflow-clip rounded-panel border border-overlay bg-card">
						<thead>
							<tr>
								<th className={cn(th, "pl-4")}>Decision</th>
								<th className={th}>{direction === "outbound" ? "Destination" : "Source"}</th>
								<th className={th}>Port</th>
								{process ? <th className={th}>Process</th> : null}
								<th className={th}>Matched rule</th>
								<th className={cn(th, "text-right")}>Conns</th>
								<th className={cn(th, "pr-4 text-right")}>Last seen</th>
								{canEdit ? <th className={cn(th, "text-right")}>Policy</th> : null}
							</tr>
						</thead>
						<tbody>
							{rows.map((f) => (
								<Row key={f.id} f={f} rules={rules} process={process} workload={workload} workloadName={pages[0]?.workload.hostname} canEdit={canEdit} />
							))}
						</tbody>
					</table>
				)}
				{resource.status === "loading" ? (
					<div>
						<LoadingRow what="flows" />
					</div>
				) : null}
				{resource.status === "ready" && loaded.length === 0 ? (
					<p className="py-6 type-dense text-tertiary">
						No {direction} flows recorded in the last {range.text}.
					</p>
				) : null}
				{resource.status === "ready" &&
				loaded.length > 0 &&
				rows.length === 0 ? (
					<p className="py-6 type-dense text-tertiary">
						No loaded flows match these filters.
					</p>
				) : null}
				{cursor || more.error ? (
					<div className="flex items-center gap-3 py-2">
						{cursor ? (
							<Button
								variant="secondary"
								size="sm"
								disabled={more.loading}
								onClick={loadMore}
							>
								{more.loading ? "Loading…" : "Load more"}
							</Button>
						) : null}
						{more.error ? (
							<SeverityNote
								level="error"
								role="alert"
								prose
								className="type-dense"
							>
								{more.error}
							</SeverityNote>
						) : null}
					</div>
				) : null}
			</div>
		</div>
	);
}

function Row({
	f,
	rules,
	process,
	workload,
	workloadName,
	canEdit,
}: {
	f: Flow;
	rules: RuleIndex;
	process: boolean;
	workload: string;
	workloadName?: string;
	canEdit: boolean;
}) {
	const rule = matchedRule(f, rules);
	const labels = f.peer.workload_id ? labelPairs(f.peer.labels) : [];
	return (
		<tr
			title={`window ${f.window_start} – ${f.window_end}`}
			className="hover:bg-wash-hover [&:last-child>td]:border-b-0"
		>
			<td className={cn(td, "pl-4")}>
				<VerdictPill verdict={f.verdict} />
			</td>
			<td className={td}>
				<div className="flex flex-wrap items-center gap-x-2 gap-y-1">
					<span className="type-mono-data text-primary">{remoteAddress(f)}</span>
					{f.peer.workload_id ? (
						<>
							<span className="type-dense text-secondary">
								{f.peer.name ?? "workload"}
							</span>
							{labels.map(([k, v]) => (
								<LabelChip key={k} k={k} v={v} />
							))}
						</>
					) : (
						<span className="type-caption text-tertiary">
							{peerNote(f.peer)}
						</span>
					)}
				</div>
			</td>
			<td className={cn(td, "type-mono-data")}>{portOf(f)}</td>
			{process ? (
				<td className={cn(td, "type-mono-data text-secondary")}>
					{f.process_name || "—"}
				</td>
			) : null}
			<td className={cn(td, "type-dense text-secondary")}>
				{rule.text}
				{rule.id ? (
					<span
						className={cn(
							"type-mono-sm whitespace-nowrap text-tertiary",
							rule.text && "ml-2",
						)}
					>
						{rule.id}
					</span>
				) : null}
			</td>
			<td className={cn(td, "text-right type-mono-data")}>
				{count(f.connection_count)}
			</td>
			<td className={cn(td, "pr-4 text-right type-mono-data text-secondary")}>
				{since(f.last_seen)}
			</td>
			{canEdit ? <td className={cn(td, "text-right")}><FlowProposalButton flow={{ workload, workloadName, direction: f.direction, peer: f.peer, address: remoteAddress(f), service: f.service }} /></td> : null}
		</tr>
	);
}

// The table's header and body cells: the meta label over 40px rows on
// hairlines.
const th =
	"h-row-header border-b border-hairline px-3 text-left font-normal type-meta-label whitespace-nowrap text-tertiary";
const td = "h-row-pitch border-b border-hairline px-3 py-2 text-primary";
