import type { Workload } from "@/api/schema";

// The console's one vocabulary for a workload's effective state (ADR-0024
// decision 16): what the control plane wants each direction to enforce
// (desired) against what the agent read back from its kernel (effective).
// The fleet, the workload detail and the promote dialog all speak through
// these functions, and their words are the ones `innerwall workload
// status` prints: the state and activation names the surface sends,
// "revision N", and a set named by what it holds.

export type DirectionSync = Workload["sync"]["inbound"];
export type DesiredDirection = NonNullable<DirectionSync["desired"]>;
export type EffectiveDirection = NonNullable<DirectionSync["effective"]>;
export type Activation = EffectiveDirection["activation"];
export type SetBehindFloor = EffectiveDirection["sets_behind_floor"][number];
export type SetPeers = NonNullable<SetBehindFloor["peers"]>;

// activationLabel is an activation state as the console words it: the
// surface's name with its hyphen read as a space.
export const activationLabel: Record<Activation, string> = {
	committed: "committed",
	"not-activated": "not activated",
	unknown: "unknown",
};

// revision prints a revision number; zero means there is none.
export function revision(n: number | null | undefined): string {
	return n ? `revision ${n}` : "none";
}

// rev is a revision in a table cell: r5, or a dash for none.
export function rev(n: number | null | undefined): string {
	return n ? `r${n}` : "—";
}

// shortId is a set or segment id as the console and the command line
// show it: its first 12 hexadecimal characters.
export function shortId(id: string): string {
	return id.length > 12 ? id.slice(0, 12) : id;
}

// setPeersText is what a set holds, in the command line's phrase.
export function setPeersText(p: SetPeers | null): string {
	if (p === null) return "no longer persisted";
	switch (p.kind) {
		case "address-group":
			return p.address_group?.name
				? `address group ${p.address_group.name}`
				: "address group, since deleted";
		case "prefixes":
			return `prefixes ${p.prefixes.join(" ")}`;
		default:
			return `workloads ${selectorText(p.selector ?? {})}`;
	}
}

// selectorText writes a selector as key=value requirements, a key's
// values joined by |, in key order.
export function selectorText(s: Record<string, string[]>): string {
	return Object.keys(s)
		.sort()
		.map((k) => `${k}=${s[k].join("|")}`)
		.join(",");
}

// desired and effective are the inbound direction's two halves; only the
// inbound direction has rules in this release.
export function desired(w: Workload): DesiredDirection | null {
	return w.sync.inbound.desired;
}

export function effective(w: Workload): EffectiveDirection | null {
	return w.sync.inbound.effective;
}

// effectiveRevision is the revision the kernel enforces, 0 when it holds
// none or nothing has been reported.
export function effectiveRevision(w: Workload): number {
	return effective(w)?.revision ?? 0;
}

// waitingFor is the sets the inbound direction waits for.
export function waitingFor(w: Workload): SetBehindFloor[] {
	return effective(w)?.sets_behind_floor ?? [];
}

// missingSegments is the segments the inbound direction waits for.
export function missingSegments(w: Workload): string[] {
	return effective(w)?.missing_segment_ids ?? [];
}

// unreported says the desired revision has not been reported effective:
// the agent does not yet hold it, or its kernel does not yet enforce it.
export function unreported(w: Workload): boolean {
	const d = desired(w);
	if (d === null) return false;
	const e = effective(w);
	return e === null || e.held_revision < d.revision || e.revision < d.revision;
}

function plural(n: number, one: string, many: string): string {
	return `${n} ${n === 1 ? one : many}`;
}

// waitingText says what a waiting direction waits for.
export function waitingText(w: Workload): string {
	const sets = waitingFor(w).length;
	const segs = missingSegments(w).length;
	const parts = [
		sets > 0 ? plural(sets, "set", "sets") : "",
		segs > 0 ? plural(segs, "segment", "segments") : "",
	].filter(Boolean);
	return `waiting for ${parts.join(" and ")}`;
}

// stateDetail is the short phrase that says why a workload holds its sync
// state, from its effective state alone: what is waited for, what was not
// activated and why it is unknown, what was refused. Offline is said by
// the caller, which knows the channels.
export function stateDetail(w: Workload): string {
	const s = w.sync;
	const d = desired(w);
	const e = effective(w);
	if (s.refusal?.kind === "contract-version") return "contract version refused";
	if (s.refusal?.kind === "incompatible-policy")
		return "desired state refused as incompatible";
	if (e === null) return d ? `${revision(d.revision)} not yet reported` : "";
	if (e.activation === "unknown") return "effective state unknown";
	if (waitingFor(w).length > 0 || missingSegments(w).length > 0)
		return `${revision(e.held_revision)} ${waitingText(w)}`;
	if (e.activation === "not-activated")
		return `${revision(e.held_revision)} not activated`;
	if (d !== null && unreported(w))
		return `${revision(d.revision)} sent, not yet reported`;
	return `${revision(e.revision)} committed`;
}
