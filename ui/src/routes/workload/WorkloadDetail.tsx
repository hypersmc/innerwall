import { usePermissions } from "@/auth/permissions";
import { useEffect, useState } from "react";
import { createPortal } from "react-dom";
import { Link, useLocation, useParams } from "react-router";
import {
	getGaps,
	getRenderedPolicy,
	getRollup,
	getWorkload,
} from "@/api/fleet";
import { ProblemType, type Workload } from "@/api/schema";
import { EmptyState } from "@/components/EmptyState";
import { ModePill, syncStates } from "@/components/fleet/status";
import { Icon } from "@/components/Icon";
import { LoadingRow, ProblemNotice } from "@/components/Problem";
import { StatusGlyph } from "@/components/StatusGlyph";
import { TabList, UnderlineTab } from "@/components/Tabs";
import { ago } from "@/lib/format";
import { useResource } from "@/lib/resource";
import { useShell } from "@/shell/Shell";
import {
	enforcementRemoved,
	lastSeen,
	reconnecting,
	retired,
} from "../fleet/describe";
import { ModeChangeDialog } from "../fleet/ModeChangeDialog";
import { RetireDialog } from "../fleet/RetireDialog";
import { FlowsTab } from "./FlowsTab";
import { LabelsDialog } from "./LabelsDialog";
import { ListeningTab } from "./ListeningTab";
import { Overview } from "./Overview";
import { WorkloadTemplates } from "../policy/Templates";
import { PolicyTab } from "./PolicyTab";
import { ProtectionTab } from "./ProtectionTab";
import {
	defaultScreenRange,
	type ScreenRange,
	type ScreenRangeKey,
	screenRange,
} from "./range";
import { exceptionalStates, gapsShown, StateChips } from "./states";

export type Tab =
	| "overview"
	| "flows"
	| "outbound"
	| "services"
	| "policy"
	| "protection";

function tabOf(pathname: string): Tab {
	if (pathname.endsWith("/flows")) return "flows";
	if (pathname.endsWith("/outbound")) return "outbound";
	if (pathname.endsWith("/services")) return "services";
	if (pathname.endsWith("/policy")) return "policy";
	if (pathname.endsWith("/protection")) return "protection";
	return "overview";
}

// WorkloadRoute opens a fresh screen, and a fresh range, per workload.
export function WorkloadRoute() {
	const { id = "" } = useParams();
	return <WorkloadDetail key={id} />;
}

// WorkloadDetail is one workload. Its identity is in the header strip
// (the way back to Workloads, the health glyph, the name, the mode, and
// when it was last seen); its pages are tabs, the Overview first, and
// its exceptional states are chips at the right of the tab row on every
// page. Every read on the screen covers one range (range.ts).
export function WorkloadDetail() {
	const { id = "" } = useParams();
	const { pathname } = useLocation();
	const tab = tabOf(pathname);
	const { administrator, canEdit } = usePermissions();
	const shell = useShell();
	const [range, setRange] = useState<ScreenRange>(() =>
		screenRange(defaultScreenRange),
	);
	const [changing, setChanging] = useState(false);
	const [editingLabels, setEditingLabels] = useState(false);
	const [retiring, setRetiring] = useState(false);
	const { resource: wl, reload } = useResource(() => getWorkload(id), [id]);
	const { resource: policy, reload: reloadPolicy } = useResource(
		() => getRenderedPolicy(id),
		[id],
	);
	const { resource: flowTotals, reload: reloadFlowTotals } = useResource(
		() =>
			getRollup({ group_by: "rule", direction: "inbound", workload: id, from: range.from, limit: 1 }),
		[id, range.from],
	);
	const { resource: outboundTotals, reload: reloadOutboundTotals } = useResource(
		() =>
			getRollup({ group_by: "rule", direction: "outbound", workload: id, from: range.from, limit: 1 }),
		[id, range.from],
	);
	const { resource: gaps, reload: reloadGaps } = useResource(
		() => getGaps({ workload: id, from: range.from, limit: gapsShown + 1 }),
		[id, range.from],
	);

	useEffect(() => {
		if (wl.status === "ready") {
			shell.openWorkload({
				id: wl.data.id,
				hostname: wl.data.hostname,
				state: wl.data.sync.state,
				removed: enforcementRemoved(wl.data),
				reconnecting: reconnecting(wl.data),
				retired: retired(wl.data),
			});
		}
	}, [wl, shell]);

	if (wl.status === "loading") {
		return (
			<div className="px-8">
				<LoadingRow what="workload" />
			</div>
		);
	}
	if (wl.status === "error") {
		return (
			<div className="px-8 pt-5">
				{wl.error.type === ProblemType.notFound ? (
					<EmptyState title="No such workload" icon="server" width={480}>
						No workload is enrolled with this identity.{" "}
						<Link to="/workloads" className="link">
							Back to the fleet
						</Link>
					</EmptyState>
				) : (
					<ProblemNotice what="workload" error={wl.error} onRetry={reload} />
				)}
			</div>
		);
	}

	const w = wl.data;
	const rendered = policy.status === "ready" ? policy.data : null;
	const states = exceptionalStates(w, gaps, range).map((s) => (s.key === "credential" ? administrator : canEdit) ? s : { ...s, action: undefined });
	const onRange = (key: ScreenRangeKey) => setRange(screenRange(key));
	return (
		<section className="flex min-h-0 flex-1 flex-col overflow-hidden">
			{shell.strip
				? createPortal(
						<Identity w={w} onChangeMode={() => setChanging(true)} />,
						shell.strip,
					)
				: null}
			<TabList aside={<StateChips states={states} />}>
				<UnderlineTab to={`/workloads/${w.id}`} label="Overview" end />
				<UnderlineTab to={`/workloads/${w.id}/protection`} label="Protection" />
				<UnderlineTab
					to={`/workloads/${w.id}/flows`}
					label="Inbound flows"
					count={
						flowTotals.status === "ready"
							? flowTotals.data.totals.flow_count
							: undefined
					}
				/>
				<UnderlineTab
					to={`/workloads/${w.id}/outbound`}
					label="Outbound flows"
					count={
						outboundTotals.status === "ready"
							? outboundTotals.data.totals.flow_count
							: undefined
					}
				/>
				<UnderlineTab
					to={`/workloads/${w.id}/services`}
					label="Listening services"
					count={w.listening_services.length}
				/>
				<UnderlineTab
					to={`/workloads/${w.id}/policy`}
					label="Desired policy"
					count={rendered ? rendered.rules.length : undefined}
				/>
			</TabList>
			{tab === "overview" ? (
				<Overview
					w={w}
					gaps={gaps}
					range={range}
					states={states}
					onReread={reload}
					onEditLabels={() => setEditingLabels(true)}
					onRetire={() => setRetiring(true)}
				/>
			) : null}
			{tab === "protection" ? (
				<ProtectionTab
					w={w}
					policy={policy}
					inboundFlows={flowTotals.status === "ready" ? flowTotals.data.totals.flow_count : null}
					outboundFlows={outboundTotals.status === "ready" ? outboundTotals.data.totals.flow_count : null}
					rangeLabel={range.text}
					rangeFrom={range.from}
					gaps={gaps}
					onRefresh={() => {
						reload();
						reloadPolicy();
						reloadFlowTotals();
						reloadOutboundTotals();
						reloadGaps();
					}}
				/>
			) : null}
			{tab === "flows" ? (
				<FlowsTab
					key="inbound"
					direction="inbound"
					workload={w.id}
					range={range}
					onRange={onRange}
					total={
						flowTotals.status === "ready"
							? flowTotals.data.totals.flow_count
							: undefined
					}
					policy={rendered}
				/>
			) : null}
			{tab === "outbound" ? (
				<FlowsTab
					key="outbound"
					direction="outbound"
					workload={w.id}
					range={range}
					onRange={onRange}
					total={
						outboundTotals.status === "ready"
							? outboundTotals.data.totals.flow_count
							: undefined
					}
					policy={null}
				/>
			) : null}
			{tab === "services" ? (
				<ListeningTab w={w} range={range} onRange={onRange} policy={rendered} />
			) : null}
			{tab === "policy" ? (
				<div className="min-h-0 flex-1 overflow-auto px-8 pt-5 pb-6">
					<WorkloadTemplates id={w.id} />
					<PolicyTab w={w} policy={policy} />
				</div>
			) : null}
			<LabelsDialog
				workload={w}
				open={canEdit && editingLabels}
				onOpenChange={setEditingLabels}
				onSaved={() => {
					setEditingLabels(false);
					reload();
					reloadPolicy();
					shell.fleetChanged();
				}}
			/>
			<RetireDialog
				open={canEdit && retiring}
				workloads={[w]}
				onOpenChange={setRetiring}
				onRetired={() => {
					reload();
					reloadPolicy();
					shell.fleetChanged();
				}}
			/>
			<ModeChangeDialog
				title="Change mode"
				open={canEdit && changing}
				workloads={[w]}
				onOpenChange={setChanging}
				onChanged={() => {
					setChanging(false);
					reload();
					reloadPolicy();
					shell.fleetChanged();
				}}
				onReload={() => {
					setChanging(false);
					reload();
					shell.fleetChanged();
				}}
			/>
		</section>
	);
}

// Identity is the workload in the header strip, in its one register:
// "Workloads /" in text-secondary, the page's own way back; the health
// glyph and the name in text-primary, the page's title; the mode pill
// with the way to change it; and, at the right, when it was last seen
// on its control channel, in text-tertiary. A retired workload's strip
// says so in place of its health, with when, and its mode is frozen, so
// there is no way to change it.
function Identity({
	w,
	onChangeMode,
}: {
	w: Workload;
	onChangeMode: () => void;
}) {
	const { canEdit } = usePermissions();
	const gone = retired(w);
	const removed = enforcementRemoved(w);
	const health = removed
		? { status: "error" as const, label: "Enforcement removed on host" }
		: reconnecting(w)
			? { status: "offline" as const, label: "Reconnecting" }
			: {
					status: syncStates[w.sync.state].status,
					label: syncStates[w.sync.state].label,
				};
	return (
		<div className="flex min-w-0 flex-1 items-center gap-3">
			<nav
				aria-label="Breadcrumb"
				className="flex min-w-0 items-center gap-2.5 text-tertiary"
			>
				<Link to="/workloads" className="hover:text-primary">
					Workloads
				</Link>
				<span className="text-disabled" aria-hidden="true">
					/
				</span>
				{gone ? (
					// Retired is the operator's decision, not health: the
					// chrome icon, never a status glyph.
					<Icon name="circle-minus" label="Retired" className="ml-0.5" />
				) : (
					<StatusGlyph
						status={health.status}
						size="md"
						label={health.label}
						className="ml-0.5"
					/>
				)}
				<h1 className="min-w-16 truncate font-normal text-primary">
					{w.hostname}
				</h1>
			</nav>
			<ModePill mode={w.mode} />
			{gone ? (
				<span
					className="shrink-0 type-control text-status-neutral-fg"
					data-testid="retired-strip"
				>
					Retired
					{w.retired_at ? (
						<>
							{" "}
							<time dateTime={w.retired_at} className="type-mono-sm">
								{ago(w.retired_at)}
							</time>
						</>
					) : null}
				</span>
			) : (
				<button
					type="button"
					disabled={!canEdit}
				onClick={onChangeMode}
					className="shrink-0 type-caption link"
				>
					change…
				</button>
			)}
			<span
				className="ml-auto shrink-0 pr-2 text-tertiary"
				title="On the control channel, the sync stream."
			>
				last seen{" "}
				<span className="type-mono-sm">
					{w.health.last_seen_at ? `${lastSeen(w)} ago` : "never"}
				</span>
			</span>
		</div>
	);
}
