import { useEffect, useRef } from "react";
import { verdicts } from "@/components/fleet/status";
import { StatusGlyph } from "@/components/StatusGlyph";
import { short } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { Layout } from "./layout";
import type { MapEdge, MapModel, MapNode, Selection } from "./model";

// The matrix take: sources down, destination groups across, one cell per
// edge carrying its decision glyph and connections. Rows and columns
// follow the graph's reading order, so the two takes read alike, and
// selection is shared: a cell is an edge, a header is a node.

const unmanaged = new Set(["address-group", "unknown"]);

// A filled cell takes its decision's tint; the glyph carries the tone,
// and the count, which is clickable, stays in the text color.
const cellTone = {
	observed: "bg-status-neutral-bg",
	allowed: "bg-status-ok-bg",
	would_block: "bg-status-warn-bg",
	blocked: "bg-status-critical-bg",
} as const;

function rowEdge(n: MapNode): string {
	if (unmanaged.has(n.kind))
		return "border-l-2 border-dashed border-l-(--border-strong)";
	if (n.kind === "unlabeled")
		return "border-l-2 border-dotted border-l-(--status-warn-mark)";
	return "border-l-2 border-solid border-l-(--border-overlay)";
}

export function Matrix({
	model,
	layout,
	selection,
	onSelect,
}: {
	model: MapModel;
	layout: Layout;
	selection: Selection;
	onSelect: (s: Selection) => void;
}) {
	const byId = new Map(model.nodes.map((n) => [n.id, n]));
	const ordered = layout.order
		.map((id) => byId.get(id))
		.filter((n): n is MapNode => n !== undefined);
	const rows = ordered.filter((n) =>
		model.edges.some((e) => e.source === n.id),
	);
	const cols = ordered.filter((n) => !unmanaged.has(n.kind) || model.edges.some((e) => e.target === n.id));
	const edges = new Map<string, MapEdge>(model.edges.map((e) => [e.id, e]));
	const nodeSelected = (id: string) =>
		selection?.kind === "node" && selection.id === id;
	const pickNode = (id: string) =>
		onSelect(nodeSelected(id) ? null : { kind: "node", id });

	// A selection made in the graph, or carried in the address, may name
	// a cell outside the scrolled view; bring it into view.
	const box = useRef<HTMLDivElement>(null);
	const selected = selection ? `${selection.kind}:${selection.id}` : null;
	useEffect(() => {
		if (!selected) return;
		const el = box.current?.querySelector<HTMLElement>('[aria-pressed="true"]');
		el?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
	}, [selected]);

	return (
		<div
			className={cn(
				"flex min-h-0 flex-col",
				selection ? "pr-[368px]" : undefined,
			)}
			data-testid="flow-matrix"
		>
			<div ref={box} className="min-h-0 overflow-auto">
				{/* The grid is the table's own spacing over the grid color, so
			    each 1px gap is a grid line; a filled cell's tint sits on that
			    color, as the design draws it, and an empty cell is opaque. */}
				<table
					className="w-full border-separate border-spacing-px bg-(--border-hairline)"
					style={{ minWidth: 150 + cols.length * 84 }}
				>
					<caption className="sr-only">
						Connections by source and destination group
					</caption>
					<colgroup>
						<col style={{ width: 150 }} />
						{cols.map((c) => (
							<col key={c.id} style={{ minWidth: 84 }} />
						))}
					</colgroup>
					<thead>
						<tr>
							<th
								scope="col"
								className="sticky left-0 bg-canvas px-3 py-2 text-left align-top type-control text-tertiary"
							>
								Source ↓ · destination →
							</th>
							{cols.map((c) => (
								<th
									key={c.id}
									scope="col"
									className={cn(
										"p-0 align-top font-normal",
										nodeSelected(c.id) ? "bg-wash-selected" : "bg-canvas",
									)}
								>
									<button
										type="button"
										aria-pressed={nodeSelected(c.id)}
										onClick={() => pickNode(c.id)}
										className={cn(
											"w-full cursor-pointer px-1.5 py-2 text-center type-mono-xs break-words",
											nodeSelected(c.id)
												? "text-primary"
												: "text-secondary hover:bg-wash-hover hover:text-primary",
										)}
									>
										{c.title}
									</button>
								</th>
							))}
						</tr>
					</thead>
					<tbody>
						{rows.map((r) => (
							<tr key={r.id}>
								<th
									scope="row"
									className={cn(
										"sticky left-0 p-0 text-left font-normal",
										rowEdge(r),
										nodeSelected(r.id) ? "bg-wash-selected" : "bg-canvas",
									)}
								>
									<button
										type="button"
										aria-pressed={nodeSelected(r.id)}
										onClick={() => pickNode(r.id)}
										className={cn(
											"w-full cursor-pointer truncate px-2.5 py-1.5 text-left type-mono-sm whitespace-nowrap",
											nodeSelected(r.id)
												? "text-primary"
												: "text-secondary hover:bg-wash-hover hover:text-primary",
										)}
									>
										{r.title}
									</button>
								</th>
								{cols.map((c) => {
									const e = edges.get(`${r.id}>${c.id}`);
									if (!e) {
										return <td key={c.id} className="bg-canvas" />;
									}
									const selected =
										selection?.kind === "edge" && selection.id === e.id;
									const v = verdicts[e.decision];
									const shown =
										e.byDecision[e.decision]?.connections ?? e.connections;
									return (
										<td key={c.id} className="p-0">
											<button
												type="button"
												aria-pressed={selected}
												aria-label={`${r.title} to ${c.title}: ${v.label} ${shown} connections`}
												title={e.outboundPairs?.length ? (e.pairs.length ? "Destination-side count; source-side observations shown separately in details." : "Source-side observations only.") : undefined}
												data-edge={e.id}
												onClick={() =>
													onSelect(selected ? null : { kind: "edge", id: e.id })
												}
												className={cn(
													"inline-flex size-full cursor-pointer items-center justify-center gap-1.5 px-1.5 py-1.5 type-mono-sm whitespace-nowrap text-primary",
													selected
														? "bg-wash-selected"
														: cn(cellTone[e.decision], "hover:bg-wash-hover"),
												)}
											>
												<StatusGlyph status={v.status} size="md" />
												{short(shown)}
											</button>
										</td>
									);
								})}
							</tr>
						))}
					</tbody>
				</table>
			</div>
			<p className="mt-3 px-5 type-caption text-tertiary">
				Glyph encodes decision (
				<Key status="observed" word="observed" /> ·{" "}
				<Key status="allowed" word="allowed" /> ·{" "}
				<Key status="would-block" word="would block" /> ·{" "}
				<Key status="blocked" word="blocked" />
				); number is connections under that decision, the one that takes
				precedence among the cell's pairs. Row headers with dashed border are
				unmanaged peers.
			</p>
		</div>
	);
}

// Key is one decision in the legend line: its glyph, then its word.
function Key({
	status,
	word,
}: {
	status: "observed" | "allowed" | "would-block" | "blocked";
	word: string;
}) {
	return (
		<span className="inline-flex items-center gap-1 whitespace-nowrap align-[-3px]">
			<StatusGlyph status={status} size="lg" />
			{word}
		</span>
	);
}
