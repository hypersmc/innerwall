import { matchPath, NavLink, useLocation } from "react-router";
import type { WorkloadCounts } from "@/api/schema";
import { syncStates } from "@/components/fleet/status";
import { Icon, type IconName } from "@/components/Icon";
import { StatusGlyph } from "@/components/StatusGlyph";
import {
	SidebarContent,
	SidebarFooter,
	SidebarGroup,
	SidebarHeader,
	SidebarMenu,
	SidebarMenuBadge,
	SidebarMenuButton,
	SidebarMenuItem,
	Sidebar as SidebarRail,
	SidebarTrigger,
	useSidebar,
} from "@/components/ui/sidebar";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";
import { LogoMark, Wordmark } from "./Logo";
import type { OpenWorkload } from "./Shell";

// Badge is a section's count, and what it counts when the number alone
// does not say.
export interface Badge {
	n: number;
	hint?: string;
}

// attentionBadge is the Workloads count: the workloads needing the
// operator, those pending, degraded, or offline, and those whose
// enforcement was removed on the host, from the control plane's counts.
// The control plane counts a removed workload in removed alone, so the
// sum counts no workload twice (issue #96). A retired workload is
// outside the attention ordering and counted in retired alone, so it
// needs no attention and is in no part of the sum. A fleet with none
// needing attention shows no count; a fleet with no active workloads
// shows its zero, the cue to enroll one.
export function attentionBadge(c: WorkloadCounts): Badge | null {
	if (c.total === 0) {
		return {
			n: 0,
			hint:
				c.retired === 0
					? "No workloads enrolled"
					: `No active workloads; ${c.retired} retired`,
		};
	}
	const s = c.by_sync_state;
	const n = s.pending + s.degraded + s.offline + c.removed;
	if (n === 0) return null;
	const parts = [
		[s.pending, "pending"],
		[s.degraded, "degraded"],
		[s.offline, "offline"],
		[c.removed, "enforcement removed"],
	]
		.filter(([k]) => (k as number) > 0)
		.map(([k, label]) => `${k} ${label}`);
	return {
		n,
		hint: `${n} ${n === 1 ? "workload needs" : "workloads need"} attention: ${parts.join(", ")}. Counts workloads whose sync state is pending, degraded, or offline, and those whose enforcement was removed on the host.`,
	};
}

// The four sections in product order, each with its Lucide icon. A
// count is shown only for a section that counts something, and only
// when the frame knows it exactly.
export const sections: {
	to: string;
	label: string;
	icon: IconName;
	counted: boolean;
}[] = [
	{
		to: "/simulation",
		label: "Simulation review",
		icon: "flask-conical",
		counted: false,
	},
	{ to: "/map", label: "Flow map", icon: "network", counted: false },
	{ to: "/workloads", label: "Workloads", icon: "server", counted: true },
	{ to: "/policy", label: "Policy", icon: "scroll-text", counted: true },
];

// Sidebar is the console's only global navigation, under the header:
// the sections, the workload a detail screen last showed, and in the
// footer only the fleet sync block (on a fresh install) and, at the
// foot, the collapse control. The operator's account is the header's.
// It collapses to an icon rail, where every entry keeps its accessible
// name and shows its name as a tooltip. The brand mark and name are the
// header's; the mobile sheet, which covers the header, repeats them.
export function Sidebar({
	counts = {},
	fleetEmpty = null,
	open = null,
}: {
	counts?: Partial<Record<string, Badge>>;
	fleetEmpty?: boolean | null;
	open?: OpenWorkload | null;
}) {
	// A workload's detail has its own entry; the fleet entry is the fleet's.
	const { pathname } = useLocation();
	const detail = matchPath("/workloads/:id/*", pathname);
	const onDetail = detail !== null && detail.params.id !== "tokens";
	const current = (to: string) =>
		matchPath({ path: to, end: false }, pathname) !== null &&
		!(to === "/workloads" && onDetail);
	const { isMobile } = useSidebar();
	return (
		<SidebarRail collapsible="icon">
			{isMobile ? (
				<SidebarHeader className="border-b border-hairline">
					<div className="flex items-center gap-2.5 px-[5px]">
						<LogoMark />
						<Wordmark className="truncate" />
					</div>
				</SidebarHeader>
			) : null}
			<SidebarContent>
				<SidebarGroup>
					<nav aria-label="Sections">
						<SidebarMenu>
							{sections.map((s) => {
								const badge = s.counted ? counts[s.to] : undefined;
								return (
									<SidebarMenuItem key={s.to}>
										<SidebarMenuButton
											asChild
											isActive={current(s.to)}
											tooltip={
												badge?.hint && badge.n > 0
													? `${s.label} · ${badge.n} needing attention`
													: s.label
											}
										>
											<NavLink to={s.to}>
												<Icon name={s.icon} />
												<span>{s.label}</span>
											</NavLink>
										</SidebarMenuButton>
										{badge === undefined ? null : badge.hint ? (
											<Tooltip>
												<TooltipTrigger asChild>
													<SidebarMenuBadge
														data-testid={`count-${s.label}`}
														className={cn(
															"pointer-events-auto cursor-default",
															badge.n > 0 && "text-status-warn-fg",
														)}
														tabIndex={0}
														aria-label={badge.hint}
													>
														{badge.n}
													</SidebarMenuBadge>
												</TooltipTrigger>
												<TooltipContent side="right" className="max-w-[260px]">
													{badge.hint}
												</TooltipContent>
											</Tooltip>
										) : (
											<SidebarMenuBadge data-testid={`count-${s.label}`}>
												{badge.n}
											</SidebarMenuBadge>
										)}
									</SidebarMenuItem>
								);
							})}
							{open ? (
								<SidebarMenuItem>
									<SidebarMenuButton
										asChild
										isActive={onDetail && detail?.params.id === open.id}
										tooltip={`${open.hostname} · ${openLabel(open)}`}
									>
										<NavLink to={`/workloads/${open.id}`}>
											{open.retired ? (
												// Retired is the operator's decision, not health:
												// a chrome icon, never a status glyph.
												<Icon name="circle-minus" label={openLabel(open)} />
											) : (
												<StatusGlyph
													status={
														open.removed
															? "error"
															: syncStates[open.state].status
													}
													size="md"
													label={openLabel(open)}
												/>
											)}
											<span>{open.hostname}</span>
										</NavLink>
									</SidebarMenuButton>
								</SidebarMenuItem>
							) : null}
						</SidebarMenu>
					</nav>
				</SidebarGroup>
			</SidebarContent>
			<SidebarFooter>
				{fleetEmpty ? <FleetSync /> : null}
				<SidebarMenu>
					<SidebarMenuItem>
						<SidebarMenuButton asChild isActive={current("/settings")} tooltip="Settings">
							<NavLink to="/settings">
								<Icon name="settings" />
								<span>Settings</span>
							</NavLink>
						</SidebarMenuButton>
					</SidebarMenuItem>
					<SidebarMenuItem>
						<SidebarTrigger />
					</SidebarMenuItem>
				</SidebarMenu>
			</SidebarFooter>
		</SidebarRail>
	);
}

// The fleet sync block above the sidebar's footer, in its fresh-install
// form: the track alone. Its populated form is not drawn in this
// version, so a fleet with workloads shows no block. The icon rail has
// no room for it.
function FleetSync() {
	return (
		<div className="-mx-2 mb-1 flex flex-col gap-1.5 border-t border-hairline px-4 pt-3 pb-2 group-data-[collapsible=icon]:hidden">
			<div className="type-control text-tertiary">Fleet sync</div>
			<div
				className="flex h-1.5 overflow-hidden rounded-full bg-wash-selected"
				role="presentation"
			/>
			<div className="type-mono-xs text-secondary">no workloads</div>
			<div className="type-caption text-tertiary">
				Enroll a workload to begin
			</div>
		</div>
	);
}

// openLabel names the open workload's state beside its glyph: a
// retirement outranks everything, and a removed table outranks the sync
// state it still holds (issue #64).
function openLabel(open: OpenWorkload): string {
	if (open.retired) return "Retired";
	if (open.removed) return "Enforcement removed on host";
	if (open.reconnecting) return "Reconnecting";
	return syncStates[open.state].label;
}
