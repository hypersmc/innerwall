import "@xyflow/react/dist/base.css";
import {
	BaseEdge,
	type Edge,
	EdgeLabelRenderer,
	type EdgeProps,
	getViewportForBounds,
	Handle,
	type Node,
	type NodeProps,
	Position,
	ReactFlow,
	useReactFlow,
	useStore,
} from "@xyflow/react";
import { memo, useEffect, useMemo } from "react";
import { modes, verdicts } from "@/components/fleet/status";
import { Icon } from "@/components/Icon";
import { SeverityNote, StatusGlyph } from "@/components/StatusGlyph";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "@/components/ui/tooltip";
import { short } from "@/lib/format";
import { cn } from "@/lib/utils";
import { type EdgeShape, shapeEdges } from "./geometry";
import { type Layout, nodeHeight, nodeWidth } from "./layout";
import {
	edgeCap,
	edgeColor,
	edgeDash,
	edgeEmphasis,
	edgeWidth,
	type MapEdge,
	type MapModel,
	type MapNode,
	modeSummary,
	nodeDimmed,
	precedence,
	type Selection,
} from "./model";

// The graph take: label groups as nodes, laid out in layers, and one
// edge per source and destination group, drawn by the decision that
// takes precedence among its pairs. Rendering is the graph library's
// (pan, zoom, and only the elements in view are mounted); the look is
// the tokens' throughout.

type GroupData = {
	node: MapNode;
	dimmed: boolean;
	selected: boolean;
	onSelect: (s: Selection) => void;
};
type FlowData = {
	edge: MapEdge;
	// The groups' titles, as the edge's accessible name reads them.
	from: string;
	to: string;
	shape: EdgeShape;
	// The stroke width, a calc() over the edge-width tokens, and the dash
	// at that width.
	width: string;
	dash: string;
	selected: boolean;
	dimmed: boolean;
	onSelect: (s: Selection) => void;
};
type GroupNode = Node<GroupData, "group">;
type FlowEdge = Edge<FlowData, "flow">;

const nodeTypes = { group: memo(GroupNodeView) };
const edgeTypes = { flow: memo(FlowEdgeView) };

export function Graph({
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
	const nodes = useMemo<GroupNode[]>(
		() =>
			model.nodes.map((n) => ({
				id: n.id,
				type: "group",
				position: layout.positions.get(n.id) ?? { x: 0, y: 0 },
				width: nodeWidth,
				height: nodeHeight,
				// Nodes are neither dragged nor selected by the library, which
				// would leave them deaf to the pointer; each is a button that
				// selects itself.
				style: { pointerEvents: "all" },
				// The handles' places are known, so edges draw without first
				// measuring the nodes.
				handles: [
					{
						type: "target",
						position: Position.Left,
						x: 0,
						y: nodeHeight / 2,
						width: 1,
						height: 1,
					},
					{
						type: "source",
						position: Position.Right,
						x: nodeWidth - 1,
						y: nodeHeight / 2,
						width: 1,
						height: 1,
					},
				],
				data: {
					node: n,
					dimmed: nodeDimmed(model, n.id, selection),
					selected: selection?.kind === "node" && selection.id === n.id,
					onSelect,
				},
			})),
		[model, layout, selection, onSelect],
	);
	const edges = useMemo<FlowEdge[]>(() => {
		const shapes = shapeEdges(model, layout);
		const titles = new Map(model.nodes.map((n) => [n.id, n.title]));
		return model.edges.map((e) => {
			const { selected, dimmed } = edgeEmphasis(e, selection);
			return {
				id: e.id,
				type: "flow",
				source: e.source,
				target: e.target,
				// The selected edge draws over the others.
				zIndex: selected ? 1 : 0,
				data: {
					edge: e,
					from: titles.get(e.source) ?? e.source,
					to: titles.get(e.target) ?? e.target,
					shape: shapes.get(e.id) as EdgeShape,
					width: edgeWidth,
					dash: edgeDash[e.decision],
					selected,
					dimmed,
					onSelect,
				},
			};
		});
	}, [model, layout, selection, onSelect]);

	return (
		<div
			className="absolute inset-0 bg-[radial-gradient(var(--border-overlay)_1px,transparent_1.2px)] bg-size-[20px_20px]"
			data-testid="flow-graph"
		>
			<Markers />
			<ReactFlow
				nodes={nodes}
				edges={edges}
				nodeTypes={nodeTypes}
				edgeTypes={edgeTypes}
				minZoom={minZoom}
				maxZoom={2.5}
				onlyRenderVisibleElements
				nodesDraggable={false}
				nodesConnectable={false}
				elementsSelectable={false}
				edgesFocusable={false}
				nodesFocusable={false}
				onPaneClick={() => onSelect(null)}
				proOptions={{ hideAttribution: true }}
			>
				<Refit layout={layout} />
			</ReactFlow>
			<Legend />
		</div>
	);
}

// The view fits the whole map, clear of the legend strip below it.
const minZoom = 0.1;
const labelZoom = 0.5;
const loopRise = 40;
const fitOptions = {
	padding: { top: "32px", bottom: "68px", left: "24px", right: "24px" },
	maxZoom: 1.25,
} as const;

// Refit fits the view again when the map is regrouped or rescoped, and
// when the canvas changes size (the drawer opening or closing, the
// window resizing); panning and zooming in between are the operator's.
// The bounds come from the layout, which knows every node's box and
// every edge's lane, so the fit never waits on measuring nodes that are
// not mounted.
function Refit({ layout }: { layout: Layout }) {
	const { setViewport } = useReactFlow();
	const width = useStore((s) => s.width);
	const height = useStore((s) => s.height);
	useEffect(() => {
		if (width <= 0 || height <= 0 || layout.positions.size === 0) return;
		const b = layout.bounds;
		// A loop rises above its node; leave room for one on the top row.
		const bounds = {
			x: b.x,
			y: b.y - loopRise,
			width: b.width,
			height: b.height + loopRise,
		};
		void setViewport(
			getViewportForBounds(
				bounds,
				width,
				height,
				minZoom,
				fitOptions.maxZoom,
				fitOptions.padding,
			),
		);
	}, [layout, width, height, setViewport]);
	return null;
}

// Markers are the arrowheads, one per decision, filled with the edge's
// own token. They are sized in the canvas's units, not the stroke's.
function Markers() {
	return (
		<svg aria-hidden="true" className="absolute size-0">
			<defs>
				{precedence.map((d) => (
					<marker
						key={d}
						id={`iw-arrow-${d}`}
						viewBox="0 0 10 10"
						refX="9"
						refY="5"
						markerUnits="userSpaceOnUse"
						markerWidth="9"
						markerHeight="9"
						orient="auto-start-reverse"
					>
						<path d="M0 0L10 5L0 10z" style={{ fill: edgeColor[d] }} />
					</marker>
				))}
			</defs>
		</svg>
	);
}

const unmanagedKinds = new Set(["address-group", "unknown"]);

// frame is a node's fill and outline: a managed group on the control
// fill behind the border, an unmanaged peer on the ground behind a
// dashed text-4 border, the unlabeled workloads outlined in the warning
// mark; selection is a text-1 border in every kind (neutral, never the
// accent).
function frame(n: MapNode, selected: boolean): string {
	const dashed = unmanagedKinds.has(n.kind) ? "border-dashed" : "";
	if (selected)
		return cn(
			dashed,
			unmanagedKinds.has(n.kind) ? "bg-canvas" : "bg-control-raised",
			"border-(--text-primary)",
		);
	if (unmanagedKinds.has(n.kind))
		return "border-dashed bg-canvas border-stronger";
	if (n.kind === "unlabeled")
		return "bg-control-raised border-status-warn-mark";
	return "bg-control-raised border-strong";
}

// subtitle is a node's second line: how many workloads, or what the
// unmanaged peer is.
export function subtitle(n: MapNode): string {
	switch (n.kind) {
		case "address-group": {
			const cidrs = n.cidrs ?? [];
			if (cidrs.length === 0) return "no CIDRs";
			return cidrs.length > 1 ? `${cidrs[0]} (+${cidrs.length - 1})` : cidrs[0];
		}
		case "unknown": {
			const parts = [];
			if (n.addresses.length > 0)
				parts.push(
					`${n.addresses.length} ${n.addresses.length === 1 ? "address" : "addresses"}`,
				);
			if (n.unrecognized.length > 0)
				parts.push(`${n.unrecognized.length} unrecognized`);
			return parts.join(" · ");
		}
		default: {
			const c = n.workloadIds.length;
			return `${c} ${c === 1 ? "workload" : "workloads"}`;
		}
	}
}

// ModeLine is a node's third line: the managed group's mode, the
// unlabeled warning, or what kind of unmanaged peer it is.
export function ModeLine({ n }: { n: MapNode }) {
	if (n.kind === "unlabeled") {
		return (
			<SeverityNote
				level="alert"
				size="sm"
				className="max-w-full [&>span]:truncate"
			>
				no labels — matches no scope
			</SeverityNote>
		);
	}
	// What kind of unmanaged peer a node is reads as words, set in the
	// sans so the line fits the node, and never clipped mid-word.
	if (n.kind === "address-group" || n.kind === "unknown") {
		const text =
			n.kind === "unknown"
				? "unmanaged · no address group"
				: "unmanaged · address group";
		return (
			<span
				className="block min-w-0 truncate font-sans text-[11px] leading-4 text-tertiary"
				title={text}
			>
				{text}
			</span>
		);
	}
	const m = modeSummary(n);
	if (!m) {
		return <span className="text-tertiary">outside scope</span>;
	}
	if ("mode" in m) {
		const d = modes[m.mode];
		return (
			<span className="inline-flex items-center gap-1 text-secondary">
				<span aria-hidden="true" className="inline-flex text-icon-default">
					{d.glyph}
				</span>{" "}
				{d.label.toLowerCase()}
			</span>
		);
	}
	return (
		<span className="inline-flex items-center gap-1 text-tertiary">
			{m.mixed.map(([mode, c], i) => (
				<span key={mode} className="inline-flex items-center gap-0.5">
					{i > 0 ? " " : ""}
					<span aria-hidden="true" className="inline-flex text-icon-default">
						{modes[mode].glyph}
					</span>
					{c}
				</span>
			))}{" "}
			mixed
		</span>
	);
}

function GroupNodeView({ data }: NodeProps<GroupNode>) {
	const { node: n, dimmed, selected, onSelect } = data;
	return (
		<button
			type="button"
			aria-label={`${n.title}, ${subtitle(n)}`}
			aria-pressed={selected}
			onClick={(ev) => {
				ev.stopPropagation();
				onSelect(selected ? null : { kind: "node", id: n.id });
			}}
			className={cn(
				"nodrag nopan relative flex cursor-pointer flex-col justify-center rounded-[7px] border px-2 text-left focus-visible:focus-ring",
				frame(n, selected),
			)}
			style={{
				width: nodeWidth,
				height: nodeHeight,
				opacity: dimmed ? "var(--opacity-dimmed)" : 1,
			}}
		>
			<span className="flex min-w-0 items-center gap-1.5">
				<Icon
					name={unmanagedKinds.has(n.kind) ? "globe" : "boxes"}
					className="size-3.5"
				/>
				<span className="truncate type-dense text-primary">{n.title}</span>
			</span>
			<span className="truncate type-mono-xs text-tertiary">{subtitle(n)}</span>
			<span className="flex min-w-0 truncate type-mono-xs">
				<ModeLine n={n} />
			</span>
			<Handle
				type="target"
				position={Position.Left}
				isConnectable={false}
				className="!min-h-0 !min-w-0 !size-px !border-0 !opacity-0"
			/>
			<Handle
				type="source"
				position={Position.Right}
				isConnectable={false}
				className="!min-h-0 !min-w-0 !size-px !border-0 !opacity-0"
			/>
		</button>
	);
}

// FlowEdgeView draws an edge from its precomputed shape: the path and
// label place follow from the layout (geometry.ts), which puts the ends
// exactly where the nodes' handles are.
function FlowEdgeView({ data }: EdgeProps<FlowEdge>) {
	// Below half size a chip's count cannot be read, and hundreds of them
	// cost every frame of a pan; the edge stays, drawn and selectable,
	// and the chips return as the view zooms in. The selector answers
	// only when the threshold is crossed, so zooming redraws no edge.
	const legible = useStore((s) => s.transform[2] >= labelZoom);
	if (!data) return null;
	const { edge: e, width, dash, selected, dimmed, onSelect } = data;
	const { path, lx, ly } = data.shape;
	const color = edgeColor[e.decision];
	const opacity = dimmed ? "var(--opacity-dimmed)" : 1;
	const v = verdicts[e.decision];
	const shown = e.byDecision[e.decision]?.connections ?? e.connections;
	const select = () => onSelect(selected ? null : { kind: "edge", id: e.id });
	return (
		<>
			{selected ? (
				// The selected edge's halo, in the hovered-control border
				// tone, under the edge itself.
				<path
					d={path}
					style={{
						pointerEvents: "none",
						fill: "none",
						stroke: "var(--border-control-hover)",
						strokeWidth: `calc(${width} + 5px)`,
						strokeLinecap: "round",
					}}
				/>
			) : null}
			<BaseEdge
				path={path}
				markerEnd={`url(#iw-arrow-${e.decision})`}
				interactionWidth={14}
				style={{
					stroke: color,
					strokeWidth: width,
					strokeDasharray: dash,
					strokeLinecap: edgeCap[e.decision],
					opacity,
					cursor: "pointer",
				}}
				onClick={select}
			/>
			{legible || selected ? (
				<EdgeLabelRenderer>
					<button
						type="button"
						aria-pressed={selected}
						aria-label={`${data.from} to ${data.to}: ${v.label} ${shown} connections`}
						title={e.outboundPairs?.length ? (e.pairs.length ? "Destination-side count; source-side observations are shown separately in details." : "Source-side observations only; no destination policy verdict.") : undefined}
						data-edge={e.id}
						onClick={select}
						className={cn(
							"nodrag nopan pointer-events-auto absolute flex h-[18px] cursor-pointer items-center gap-1 rounded-inner border px-1 type-mono-xs text-primary",
							selected
								? "border-control-hover bg-overlay"
								: "border-overlay bg-card",
						)}
						style={{
							transform: `translate(-50%, -50%) translate(${lx}px, ${ly}px)`,
							opacity,
							zIndex: selected ? 1 : 0,
						}}
					>
						<StatusGlyph status={v.status} size="sm" />
						{short(shown)}
					</button>
				</EdgeLabelRenderer>
			) : null}
		</>
	);
}

// Legend is the floating key on the popover surface: each decision with
// its glyph and a line sample in the tokens' own color, dash and width,
// and the node kinds by their icons, in short labels; what an unmanaged
// peer is, is that entry's tooltip. Volume has no line in it: every edge
// is one width.
function Legend() {
	const sample = (d: keyof typeof edgeDash) => (
		<svg width="32" height="8" aria-hidden="true" className="shrink-0">
			<line
				x1="2"
				y1="4"
				x2="30"
				y2="4"
				style={{
					stroke: edgeColor[d],
					strokeWidth: edgeWidth,
					strokeDasharray: edgeDash[d],
					strokeLinecap: edgeCap[d],
				}}
			/>
		</svg>
	);
	const entry = (d: keyof typeof edgeDash, words: string) => (
		<span className="flex items-center gap-1.5">
			{sample(d)}
			<StatusGlyph status={verdicts[d].status} size="md" />
			{words}
		</span>
	);
	return (
		<div
			className="pointer-events-none absolute inset-x-0 bottom-0 flex h-9 items-center justify-center gap-[22px] overflow-hidden border-t border-hairline bg-canvas px-5 type-caption whitespace-nowrap"
			data-testid="map-legend"
		>
			<div className="flex items-center gap-x-[22px] text-secondary">
				{entry("observed", "observed · no policy evaluated")}
				{entry("allowed", "allowed")}
				{entry("would_block", "would block · simulation")}
				{entry("blocked", "blocked · dropped")}
			</div>
			<div className="flex items-center gap-x-[22px] text-tertiary">
				<span className="flex items-center gap-1.5">
					<Icon name="boxes" className="size-3.5" />
					managed label group
				</span>
				<Tooltip>
					<TooltipTrigger asChild>
						<span
							// biome-ignore lint/a11y/noNoninteractiveTabindex: the entry's explanation is its tooltip, reached by keyboard too
							tabIndex={0}
							className="pointer-events-auto flex cursor-default items-center gap-1.5 rounded-inner focus-visible:focus-ring"
						>
							<Icon name="globe" className="size-3.5" />
							unmanaged peer
						</span>
					</TooltipTrigger>
					<TooltipContent side="top" className="max-w-[320px]">
						unmanaged peer (address group / unknown) — may be a source or destination;
						no agent reports its own observations
					</TooltipContent>
				</Tooltip>
			</div>
		</div>
	);
}
