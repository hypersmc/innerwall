import { Link } from "react-router";
import type { RenderedPolicy, RenderedRule, Workload } from "@/api/schema";
import { verdicts } from "@/components/fleet/status";
import { LoadingRow, ProblemNotice } from "@/components/Problem";
import { SeverityNote } from "@/components/StatusGlyph";
import { revision, setPeersText, shortId } from "@/lib/effective";
import { ago } from "@/lib/format";
import type { Resource } from "@/lib/resource";
import { cn } from "@/lib/utils";
import { peersText, portsText, ruleId } from "./rules";

// PolicyTab is the workload's persisted desired state read as rules: the
// resolved rules its agent is sent, each traced to the authored rule and
// ruleset it came from, with that rule's own instants and the sets its
// peers are held in. The surface persists the desired state only, so when
// the report differs or cannot be confirmed the header says so. The
// rules shown are always desired, never a kernel rule readback.
export function PolicyTab({
	w,
	policy,
}: {
	w: Workload;
	policy: Resource<RenderedPolicy>;
}) {
	if (policy.status === "loading") return <LoadingRow what="policy" />;
	if (policy.status === "error") {
		return <ProblemNotice what="the rendered policy" error={policy.error} />;
	}
	const p = policy.data;
	const reported = w.sync.inbound.effective;
	const behind =
		reported === null ||
		p.version !== reported.revision ||
		p.mode !== reported.mode ||
		reported.activation !== "committed" ||
		reported.sets_behind_floor.length > 0 ||
		reported.missing_segment_ids.length > 0 ||
		w.sync.state !== "synced" ||
		w.health.owned_table.state !== "present" ||
		w.lifecycle === "retired";

	if (p.version === 0) {
		return (
			<p className="py-6 type-dense text-tertiary">
				No policy has been rendered for this workload yet.
			</p>
		);
	}

	return (
		<div>
			<div className="mb-4 flex flex-wrap items-center gap-x-3 gap-y-1.5">
				<span className="type-dense text-secondary">
					Desired policy
				</span>
				<span className="inline-flex h-[22px] items-center rounded-full border border-overlay px-2 type-mono-sm text-primary">
					{revision(p.version)}
				</span>
				{behind ? (
					<SeverityNote level="alert" className="type-dense">
						rendered{p.rendered_at ? ` ${ago(p.rendered_at)}` : ""} — agent state differs or is unconfirmed.{" "}
						{reported ? `Last reported ${revision(reported.revision)}` : "No effective report"}
					</SeverityNote>
				) : null}
			</div>
			{p.rules.length === 0 ? (
				<p className="py-4 type-dense text-tertiary">
					No inbound allow rules in desired policy.
				</p>
			) : (
				<div className="flex flex-col gap-2">
					{p.rules.map((r) => (
						<RuleCard key={r.id} r={r} />
					))}
				</div>
			)}
			<p className="mt-4 type-caption text-tertiary">These are controller desired rules, not a readback of installed rules. <Link className="link" to={`/workloads/${w.id}/protection`}>View protection evidence</Link>.</p>
			<p className="mt-4 max-w-[720px] type-caption text-tertiary">
				Agents receive resolved rules whose peers are held in sets of concrete
				addresses; selectors are resolved by the control plane, and each set's
				generation advances when its members change. Rule ids carry the authored
				rule for provenance. Traffic no rule admits is{" "}
				<span
					className={cn(
						"inline-flex items-center gap-1 align-top type-control",
						verdicts[p.terminal_verdict].text,
					)}
				>
					{verdicts[p.terminal_verdict].glyph}{" "}
					{verdicts[p.terminal_verdict].label}
				</span>{" "}
				in {p.mode}.
			</p>
		</div>
	);
}

function RuleCard({ r }: { r: RenderedRule }) {
	return (
		<article
			className="grid grid-cols-[1fr_auto] items-baseline gap-x-4 gap-y-1 rounded-panel border border-overlay bg-card px-4 py-3"
			aria-label={r.description || ruleId(r)}
		>
			<div className="flex items-center gap-2">
				<span className="type-mono-data text-primary">{ruleId(r)}</span>
				{r.ruleset ? (
					<>
						<span className="type-caption text-tertiary">from ruleset</span>
						<Link to="/policy" className="type-dense link">
							{r.ruleset.name}
						</Link>
					</>
				) : (
					<span className="type-caption text-tertiary">
						authored rule since removed
					</span>
				)}
			</div>
			<div className="text-right type-mono-data text-primary">
				{portsText(r)}
			</div>
			<div className="type-dense text-secondary">{r.description || "—"}</div>
			<div className="text-right type-mono-xs text-tertiary">
				{peersText(r)}
			</div>
			<div
				className="col-span-2 mt-1 type-mono-xs text-tertiary"
				data-testid="rule-sets"
			>
				{r.sets.length === 0
					? "no sets"
					: r.sets
							.map(
								(set) =>
									`${setPeersText(set.peers)} (set ${shortId(set.id)}, generation ${set.generation ?? "new"})`,
							)
							.join(" · ")}
			</div>
			<div
				className="col-span-2 type-mono-xs text-tertiary"
				data-testid="rule-instants"
			>
				{instants(r)}
			</div>
		</article>
	);
}

// instants is when the authored rule was written and last changed.
function instants(r: RenderedRule): string {
	if (!r.created_at || !r.updated_at) return "authored rule no longer exists";
	if (r.created_at === r.updated_at) return `added ${ago(r.created_at)}`;
	return `changed ${ago(r.updated_at)} · added ${ago(r.created_at)}`;
}
