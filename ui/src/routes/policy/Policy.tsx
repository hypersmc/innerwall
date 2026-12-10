import { useEffect, useMemo, useState } from "react";
import { Link, useLocation, useSearchParams } from "react-router";
import type { Ruleset } from "@/api/schema";
import { usePermissions } from "@/auth/permissions";
import { EmptyState } from "@/components/EmptyState";
import { LoadingRow, ProblemNotice } from "@/components/Problem";
import { Button } from "@/components/ui/button";
import { useResource } from "@/lib/resource";
import { useShell } from "@/shell/Shell";
import { Definitions, definitionViews } from "./Definitions";
import { type EditorData, loadEditor } from "./data";
import { carried, pairSuggestion, suggestedScope } from "./link";
import type { Unknown } from "./model";
import { NewRuleset } from "./NewRuleset";
import { Rail } from "./Rail";
import { RulesetEditor } from "./RulesetEditor";

// Policy is the policy editor (design 12): the rulesets down the rail,
// and the ruleset the address names, edited live. There is no draft and
// nothing staged: every save is a write the control plane admits or
// refuses at once, conditioned on the version the editor read. What the
// address holds is the ruleset shown (`ruleset`) or the new one being
// started (`new`), so a link can open the editor at either. Beside the
// rulesets, the definitions rules reference have a list each, at their
// own address.
export function Policy() {
	const { canEdit } = usePermissions();
	const { pathname } = useLocation();
	const section: Unknown["kind"] | null =
		pathname === definitionViews.service.path
			? "service"
			: pathname === definitionViews.group.path
				? "group"
				: null;
	const [params, setParams] = useSearchParams();
	const name = params.get("ruleset");
	const creating = canEdit && params.has("new");
	// A pair of observed traffic a drawer linked here with: the rule it
	// suggests, and for a new ruleset the scope it starts from.
	const suggestion = useMemo(() => canEdit ? pairSuggestion(params) : null, [params, canEdit]);
	const shell = useShell();
	const { resource, reload } = useResource(loadEditor, []);
	const data = resource.status === "ready" ? resource.data : null;
	// A ruleset created or renamed here is followed by its id: the listing
	// read before the write does not hold it under its new name, and the
	// one read after it does, which the address then moves to. Until that
	// listing lands the editor does not fall back to the first ruleset (a
	// created one is not in the older listing at all). Navigating
	// elsewhere first stops following it.
	const [following, setFollowing] = useState<{
		id: string;
		from: string | null;
		listing: EditorData;
	} | null>(null);
	const settling = following !== null && data === following.listing;
	const followed =
		following && data && !settling && name === following.from
			? data.rulesets.find((rs) => rs.id === following.id)
			: undefined;
	const current: Ruleset | null =
		data && section === null
			? (followed ??
				(creating
					? null
					: (data.rulesets.find((rs) => rs.name === name) ??
						(settling ? null : data.rulesets[0]) ??
						null)))
			: null;

	// The address names what is shown: the first ruleset when none was
	// named, or when the one named no longer exists. A followed ruleset
	// (created or renamed here) keeps the rest of the address, so a pair a
	// link carried into the new-ruleset form goes on to the created
	// ruleset.
	useEffect(() => {
		if (current && current.name !== name) {
			setParams(
				following?.id === current.id
					? carried(params, current.name)
					: { ruleset: current.name },
				{ replace: true },
			);
		} else if (
			following &&
			(name !== following.from || data !== following.listing)
		) {
			setFollowing(null);
		}
	}, [current, name, params, setParams, following, data]);

	return (
		<div className="flex min-h-0 flex-1">
			<Rail
				rulesets={data?.rulesets ?? null}
				current={current?.name ?? null}
				creating={creating && section === null}
				section={section}
				services={data?.services.length ?? null}
				groups={data?.groups.length ?? null}
			/>
			<div className="flex min-w-0 flex-1 flex-col gap-5 overflow-auto px-8 pt-5 pb-8">
				{resource.status === "loading" ? (
					<LoadingRow what="the policy" />
				) : resource.status === "error" ? (
					<ProblemNotice
						what="the policy"
						error={resource.error}
						onRetry={reload}
					/>
				) : section && data ? (
					<Definitions kind={section} data={data} reload={reload} />
				) : current && data ? (
					<RulesetEditor
						key={current.id}
						data={data}
						ruleset={current}
						reload={reload}
						onChanged={shell.policyChanged}
						suggestion={suggestion}
						onSuggestionDone={() =>
							setParams({ ruleset: current.name }, { replace: true })
						}
						onRenamed={(saved) => {
							if (data && saved.id) {
								setFollowing({ id: saved.id, from: name, listing: data });
							}
						}}
					/>
				) : settling ? (
					<LoadingRow what="the new ruleset" />
				) : creating && data ? (
					<NewRuleset
						data={data}
						scope={suggestedScope(params)}
						suggestion={suggestion}
						onCreated={(rs) => {
							shell.policyChanged();
							reload();
							if (rs.id) {
								setFollowing({ id: rs.id, from: name, listing: data });
							} else {
								setParams({ ruleset: rs.name });
							}
						}}
					/>
				) : (
					<FirstRuleset />
				)}
			</div>
		</div>
	);
}

// FirstRuleset is the fresh state (design 19): no ruleset yet, and the
// invitation to author the first.
function FirstRuleset() {
	const { canEdit } = usePermissions();
	return (
		<EmptyState
			title={canEdit ? "Create your first ruleset" : "No rulesets yet"}
			icon="scroll-text"
			width={560}
			className="mx-auto my-10"
			actions={canEdit ? (
				<Button className="self-start" asChild>
					<Link to="/policy?new=1">New ruleset</Link>
				</Button>
			) : null}
		>
			A ruleset has a scope (which workloads it protects) and inbound rules (who
			may reach them, on what). New rules render immediately, but workloads in
			visibility mode ignore policy — nothing is blocked until you switch a
			workload to simulation, then enforced.
		</EmptyState>
	);
}
