import { usePermissions } from "@/auth/permissions";
import { useState } from "react";
import { Link } from "react-router";
import type { ProblemError } from "@/api/client";
import { resendSnapshot } from "@/api/fleet";
import { type EvidenceGaps, ProblemType, type Workload } from "@/api/schema";
import { modes, syncStates } from "@/components/fleet/status";
import { SeverityNote, StatusGlyph, tone } from "@/components/StatusGlyph";
import { Button } from "@/components/ui/button";
import {
	activationLabel,
	countsText,
	durationText,
	missingSegments,
	type Reconciliation as Pass,
	reconciliationLabel,
	revision,
	setPeersText,
	shortId,
	stateDetail,
	waitingFor,
} from "@/lib/effective";
import { ago, count, relative, since, stamp } from "@/lib/format";
import { type Resource, useWrite } from "@/lib/resource";
import { cn } from "@/lib/utils";
import {
	credentialTone,
	enforcementRemoved,
	lastContact,
	presented,
	reconnecting,
	retired,
	standing,
} from "../fleet/describe";
import type { ScreenRange } from "./range";
import { type ExceptionalState, gapsShown } from "./states";

type Outcome =
	| { kind: "idle" }
	| { kind: "sent"; before: string | null }
	| { kind: "offline"; lastSeen: string | null }
	| { kind: "failed"; message: string };

// StatusCard is the Overview's Status card: the workload's convergence
// with its desired state (the inbound desired revision against the
// effective state its agent read back from the kernel, the sets it waits
// for, the instants the surface records, and the error when there is
// one), the agent's channels and credential, the loss counters, the
// evidence-gap summary over the screen's range, and the snapshot action.
// It leads with the health line, unless an alert card above it already
// says the workload's state; a fact an alert card carries (an expired
// credential) is plain here, so the screen says each alarm once. A
// retired workload's card leads with the retirement instead: every fact
// below is what was last recorded before it, and the snapshot action,
// which nothing can receive, is gone.
export function StatusCard({
	w,
	gaps,
	range,
	alerts = [],
	onReread,
}: {
	w: Workload;
	gaps: Resource<EvidenceGaps>;
	range: ScreenRange;
	alerts?: readonly ExceptionalState["key"][];
	onReread: () => void;
}) {
	const { administrator, canEdit } = usePermissions();
	const s = w.sync;
	// A removed table outranks every sync state: whatever version the
	// agent acknowledged, the host holds none of it (issue #64).
	const removed = enforcementRemoved(w);
	const gone = retired(w);
	const cred = standing(w);
	const stated = alerts.some(
		(k) => k === "removed" || k === "offline" || k === "degraded",
	);
	const credStated = alerts.includes("credential");

	// Three cards in one row, as the design lays the Overview out: the
	// policy the workload runs (with the apply error and Resend), the
	// evidence its flows rest on, and its credential. The wrapper keeps
	// the status-card hook across the three.
	return (
		<div
			className="grid grid-cols-[repeat(auto-fit,minmax(230px,1fr))] items-start gap-4"
			data-testid="status-card"
		>
			<section aria-labelledby="policy-card-title" className={card}>
				<h2 id="policy-card-title" className={title}>
					Policy
				</h2>
				{gone ? (
					// The retirement is said once, above the cards; here only
					// how to read what follows.
					<div className="type-caption text-tertiary">
						As last recorded before the retirement; nothing here is live.
					</div>
				) : stated ? null : (
					<div
						className={cn(
							"flex items-center gap-2 type-dense-strong",
							removed ? tone.error : syncStates[s.state].cls,
						)}
					>
						<StatusGlyph
							status={removed ? "error" : syncStates[s.state].status}
							size="md"
						/>
						<span>{headline(w)}</span>
					</div>
				)}
				<dl className={rows}>
					<Direction w={w} />
					<dt className={field}>last report</dt>
					<dd className={value} data-testid="ack-instant">
						<LastAck s={s} />
					</dd>
					<dt className={field}>last snapshot</dt>
					<dd className={value} data-testid="snapshot-instant">
						{s.last_snapshot_sent_at ? (
							<time dateTime={s.last_snapshot_sent_at}>
								{ago(s.last_snapshot_sent_at)}
							</time>
						) : (
							<span className="text-tertiary">none recorded</span>
						)}
					</dd>
				</dl>
				{s.error ? (
					<div className="rounded-control border border-hairline bg-field-sunk px-2.5 py-2 type-mono-xs break-words whitespace-pre-wrap text-primary">
						{s.error}
					</div>
				) : null}
				{gone || !canEdit ? null : <Resend w={w} onReread={onReread} />}
			</section>
			<section aria-labelledby="evidence-card-title" className={card}>
				<h2 id="evidence-card-title" className={title}>
					Evidence
				</h2>
				<dl className={rows}>
					<dt className={field}>flow report</dt>
					<dd className={value} data-testid="last-flow-report">
						{w.health.last_flow_report_at
							? ago(w.health.last_flow_report_at)
							: "none received"}
					</dd>
					<dt className={field}>dropped flows</dt>
					<dd className={value}>
						<Counted n={w.health.dropped_flow_records} quiet={gone} />
						{w.health.dropped_flow_records > 0 ? (
							<div className={note}>
								Records the agent could not deliver; the flows shown are
								incomplete.
							</div>
						) : null}
					</dd>
					<dt className={field}>overruns</dt>
					<dd className={value}>
						<Counted n={w.health.source_overruns} quiet={gone} />
						{w.health.source_overruns > 0 ? (
							<div className={note}>
								Times the kernel dropped events because a flow source fell
								behind, since the agent started.
							</div>
						) : null}
					</dd>
					<dt className={field}>evidence gaps</dt>
					<dd className={value}>
						<GapSummary gaps={gaps} range={range} />
					</dd>
				</dl>
			</section>
			<section aria-labelledby="credential-card-title" className={card}>
				<h2 id="credential-card-title" className={title}>
					Credential
				</h2>
				<dl className={cn(rows, "grid-cols-[72px_minmax(0,1fr)]")}>
					<dt className={field}>credential</dt>
					<dd className={value} data-testid="credential-standing">
						{cred.tone === "ok" || cred.tone === "quiet" || credStated ? (
							<span
								className={
									credStated ? "text-primary" : credentialTone[cred.tone]
								}
							>
								{cred.text}
							</span>
						) : (
							<SeverityNote
								level={cred.tone === "bad" ? "error" : "alert"}
								size="sm"
								className={dense}
							>
								{cred.text}
							</SeverityNote>
						)}
						<div className={note}>{cred.note}</div>
						{w.health.credential.last_error && !gone ? (
							<div className={note}>{w.health.credential.last_error}</div>
						) : null}
						{administrator && cred.reenroll ? (
							<div className="mt-1 type-caption">
								<Link to="/workloads/tokens" className="link">
									Mint a provisioning token
								</Link>
								<span className="text-tertiary">
									{" "}
									and run{" "}
									<code className="type-mono-xs">innerwall-agent enroll</code>{" "}
									on the host.
								</span>
							</div>
						) : null}
					</dd>
					<Issued w={w} />
				</dl>
			</section>
		</div>
	);
}

// Issued and Presented are the two credentials the record names: the one
// the control plane last issued, which the credential row describes, and
// the one the latest sync stream opened on. A stream keeps the credential
// it opened on until it reconnects, by five minutes before that
// credential expires, so after each renewal the two differ for a while;
// they also differ when the credential was renewed by hand under a
// running daemon that never loaded it, and when a second party holding a
// copy of the key renews the same identity. The divergence is marked so
// it is seen; which reading holds is the operator's to judge. The
// presented credential is in use only while the stream is up; otherwise
// it is what was presented last, and none is shown before a stream has
// opened since the control plane began recording it.
function Issued({ w }: { w: Workload }) {
	const c = w.health.credential;
	const p = presented(w);
	return (
		<>
			{c.serial ? (
				<>
					<dt className={field}>issued</dt>
					<dd className={value} data-testid="credential-issued">
						<span className="break-all type-mono-sm">{c.serial}</span>
						<div className={note}>
							Last issued; expires{" "}
							<time dateTime={c.expires_at} title={stamp(c.expires_at)}>
								{relative(c.expires_at)}
							</time>
							.
						</div>
					</dd>
				</>
			) : null}
			{p ? (
				<>
					<dt className={field}>{p.inUse ? "in use" : "presented"}</dt>
					<dd className={value} data-testid="credential-presented">
						{p.diverged && p.inUse ? (
							<SeverityNote level="alert" size="sm" className={dense}>
								<span className="break-all type-mono-sm">{p.serial}</span> · not
								the one issued
							</SeverityNote>
						) : (
							<span className="break-all type-mono-sm">{p.serial}</span>
						)}
						<div className={note}>
							{p.inUse
								? "On the live sync stream"
								: "What the last sync stream opened on"}
							; expires{" "}
							<time dateTime={p.expires_at} title={stamp(p.expires_at)}>
								{relative(p.expires_at)}
							</time>
							.
						</div>
						{p.diverged && p.inUse ? (
							<div className={note} data-testid="credential-diverged">
								The stream opened on a credential other than the one last
								issued. After a renewal it keeps that credential until it
								reconnects, by five minutes before it expires; a hand renewal
								the running daemon never loaded reads the same. If they still
								differ after that reconnect, a second party may be renewing this
								identity with a copy of its key: retire it and enroll the host
								again.
							</div>
						) : p.diverged ? (
							<div className={note}>Not the credential last issued.</div>
						) : null}
					</dd>
				</>
			) : null}
		</>
	);
}

// GapSummary is the evidence-gap fact: how many intervals in the
// screen's range the agent knows it lost evidence in, the Overview's
// history listing them.
function GapSummary({
	gaps,
	range,
}: {
	gaps: Resource<EvidenceGaps>;
	range: ScreenRange;
}) {
	if (gaps.status === "loading") {
		return <span className="text-tertiary">…</span>;
	}
	if (gaps.status === "error") {
		return (
			<span className="type-caption text-tertiary">could not be read</span>
		);
	}
	const n = gaps.data.gaps.length;
	const more = gaps.data.truncated || n > gapsShown;
	return (
		<span>
			{n === 0 ? "none" : `${count(n)}${more ? "+" : ""}`}{" "}
			<span className="type-caption text-tertiary">in {range.text}</span>
		</span>
	);
}

// Counted is a loss counter: plain at zero, an alert past it, and plain
// when quiet, a retired workload's history rather than an alarm.
function Counted({ n, quiet = false }: { n: number; quiet?: boolean }) {
	if (n === 0 || quiet) return <span>{count(n)}</span>;
	return (
		<SeverityNote level="alert" size="sm" className={dense}>
			{count(n)}
		</SeverityNote>
	);
}

// LastAck is the agent's most recent answer to what it was sent: "4m
// ago · FAILED" when the last thing it reported was an activation that
// failed on the kernel, "· reported" when it was effective state. The two
// instants are kept separately; whichever is later is the last answer.
function LastAck({ s }: { s: Workload["sync"] }) {
	const acked = s.last_acked_at ? Date.parse(s.last_acked_at) : null;
	const failed = s.last_apply_failed_at
		? Date.parse(s.last_apply_failed_at)
		: null;
	if (acked === null && failed === null) {
		return <span className="text-tertiary">none recorded</span>;
	}
	const lastFailed = failed !== null && (acked === null || failed > acked);
	const at = (lastFailed ? s.last_apply_failed_at : s.last_acked_at) as string;
	return (
		<>
			<time dateTime={at}>{ago(at)}</time>
			{lastFailed ? (
				<span className="text-status-warn-fg"> · FAILED</span>
			) : (
				<span className="text-tertiary"> · reported</span>
			)}
		</>
	);
}

// The card's field rows: the meta label beside a mono value, and the
// caption that explains a value under it.
const card =
	"flex min-w-0 flex-col gap-3 rounded-panel border border-overlay bg-card px-[18px] pt-[18px] pb-5";
const title = "type-meta-label font-normal text-tertiary";
const rows =
	"grid grid-cols-[96px_minmax(0,1fr)] items-baseline gap-x-0 gap-y-2.5";
const field = "type-dense text-tertiary first-letter:uppercase";
// Values in the sans with tabular figures, as the design sets them;
// addresses, identities and serials stay mono.
const value = "min-w-0 type-dense break-words text-primary tabular-nums";
const note = "mt-0.5 type-caption text-tertiary";
// A severity note in the card's 16px lines centres its glyph on them.
const dense = "type-dense";

function headline(w: Workload): string {
	const s = w.sync;
	if (enforcementRemoved(w)) return "Enforcement removed on host";
	switch (s.state) {
		case "degraded":
			return `Degraded — ${stateDetail(w)}`;
		case "pending":
			return `Pending — ${stateDetail(w)}`;
		case "offline": {
			if (reconnecting(w)) {
				return "Reconnecting — control channel down, flow reports arriving";
			}
			const contact = lastContact(w);
			return contact
				? `Offline — no contact for ${since(contact)}`
				: "Offline — never connected";
		}
		default:
			return `Synced — ${stateDetail(w)}`;
	}
}

// Direction is the inbound direction's rows: the desired state against
// the effective state the agent last reported, its activation with the
// reason, the desired revision the agent holds when it is not the one
// enforced, each set the direction waits for, named by what it holds
// with the generation it needs and the one held, and the reconciliation
// pass reported with the effective state. Only the inbound direction has
// rules in this release.
function Direction({ w }: { w: Workload }) {
	const d = w.sync.inbound.desired;
	const e = w.sync.inbound.effective;
	const waits = waitingFor(w);
	const segments = missingSegments(w);
	return (
		<>
			<dt className={field}>desired</dt>
			<dd className={value} data-testid="desired-state">
				{d ? (
					<>
						{revision(d.revision)} · {modes[d.mode].label.toLowerCase()}
						<div className={note}>
							rendered{" "}
							<time dateTime={d.rendered_at}>{ago(d.rendered_at)}</time>
						</div>
					</>
				) : (
					<span className="text-tertiary">none rendered</span>
				)}
			</dd>
			<dt className={field}>effective</dt>
			<dd className={value} data-testid="effective-state">
				{e === null ? (
					<span className="text-tertiary">none reported</span>
				) : e.revision === 0 ? (
					<span>none enforced</span>
				) : (
					<>
						{revision(e.revision)}
						{e.mode ? ` · ${modes[e.mode].label.toLowerCase()}` : null}
						{e.activated_at ? (
							<div className={note}>
								activated{" "}
								<time dateTime={e.activated_at}>{ago(e.activated_at)}</time>
							</div>
						) : null}
					</>
				)}
			</dd>
			{e ? (
				<>
					<dt className={field}>activation</dt>
					<dd className={value} data-testid="activation">
						<span
							className={
								e.activation === "committed" ? undefined : "text-status-warn-fg"
							}
						>
							{activationLabel[e.activation]}
						</span>
						{e.reason && e.reason !== w.sync.error ? (
							<div className={note}>{e.reason}</div>
						) : null}
						{e.held_revision !== e.revision ? (
							<div className={note}>
								the agent holds {revision(e.held_revision)}
							</div>
						) : null}
					</dd>
				</>
			) : null}
			{waits.length > 0 || segments.length > 0 ? (
				<>
					<dt className={field}>waiting for</dt>
					<dd className={value} data-testid="waiting-for">
						<ul className="flex flex-col gap-1.5">
							{waits.map((b) => (
								<li key={b.set_id}>
									<span>{setPeersText(b.peers)}</span>
									<div className={note}>
										set{" "}
										<span className="type-mono-xs">{shortId(b.set_id)}</span> ·
										needs generation {b.floor}, holds {b.held_generation}
									</div>
								</li>
							))}
							{segments.map((id) => (
								<li key={id}>
									segment <span className="type-mono-xs">{shortId(id)}</span>
								</li>
							))}
						</ul>
					</dd>
				</>
			) : null}
			{e ? (
				<>
					<dt className={field}>reconciliation</dt>
					<dd className={value} data-testid="reconciliation">
						<ReconciliationValue r={w.sync.inbound.reconciliation} />
					</dd>
				</>
			) : null}
		</>
	);
}

// ReconciliationValue is the reconciliation pass over tracked connections
// that follows a restrictive change on an enforced direction, in the
// command line's words: its state against the revision it judged, when it
// ran and for how long, the agent's reason when it is incomplete, and its
// counts. It is reported apart from activation and never changes the
// sync state, so it carries no alarm; an incomplete pass is marked, not
// raised. The pass is best effort, and the wording says so: it targets
// matching connections and never claims that sessions ended.
function ReconciliationValue({ r }: { r: Pass | null }) {
	if (r === null) {
		return <span className="text-tertiary">none reported</span>;
	}
	const marked = r.state === "incomplete" || r.state === "unknown";
	return (
		<>
			<span className={marked ? "text-status-warn-fg" : undefined}>
				{reconciliationLabel[r.state]}
			</span>
			<div className={note}>
				against {revision(r.revision)}
				{r.finished_at ? (
					<>
						{" "}
						· finished{" "}
						<time dateTime={r.finished_at}>{ago(r.finished_at)}</time>
						{r.duration_ms !== null
							? ` · took ${durationText(r.duration_ms)}`
							: null}
					</>
				) : r.started_at ? (
					<>
						{" "}
						· started <time dateTime={r.started_at}>{ago(r.started_at)}</time>
					</>
				) : null}
			</div>
			{r.reason ? <div className={note}>{r.reason}</div> : null}
			{r.state === "pending" ? (
				<div className={note}>
					Connections already open continue until the pass runs.
				</div>
			) : null}
			{r.finished_at && (r.state === "complete" || r.state === "incomplete") ? (
				<>
					<div className={note} data-testid="reconciliation-counts">
						{/* countsText's words, each count and its comma kept on one line */}
						{r.counts.map((c, i) => (
							<span key={c.name}>
								<span className="whitespace-nowrap">
									{countsText([c])}
									{i < r.counts.length - 1 ? "," : null}
								</span>
								{i < r.counts.length - 1 ? " " : null}
							</span>
						))}
					</div>
					<div className={note}>
						Best effort: matching connections were targeted, not confirmed
						ended.
					</div>
				</>
			) : null}
		</>
	);
}

// Resend directs the workload's agent to reconnect, so its new stream
// begins with a snapshot. The acknowledgement says the directive was
// fired, never that it arrived; the outcome is the snapshot instant
// moving on a later read. An agent the control plane last recorded as
// offline is refused with the instant it was last heard from.
function Resend({ w, onReread }: { w: Workload; onReread: () => void }) {
	const write = useWrite();
	const [sending, setSending] = useState(false);
	const [outcome, setOutcome] = useState<Outcome>({ kind: "idle" });
	const current = w.sync.last_snapshot_sent_at;
	const moved =
		outcome.kind === "sent" &&
		current !== null &&
		(outcome.before === null ||
			Date.parse(current) > Date.parse(outcome.before));

	async function send() {
		setSending(true);
		try {
			const ack = await write(() => resendSnapshot(w.id));
			setOutcome({ kind: "sent", before: ack.last_snapshot_sent_at });
			onReread();
		} catch (err) {
			const p = err as ProblemError;
			if (p.type === ProblemType.agentOffline) {
				setOutcome({
					kind: "offline",
					lastSeen: p.problem.last_seen_at ?? null,
				});
			} else {
				setOutcome({
					kind: "failed",
					message: p.problem.detail ?? p.problem.title,
				});
			}
		} finally {
			setSending(false);
		}
	}

	return (
		<div className="flex flex-col gap-2 border-t border-hairline pt-3">
			<div className="flex items-center gap-2">
				<Button variant="secondary" size="sm" disabled={sending} onClick={send}>
					{sending ? "Sending…" : "Resend snapshot"}
				</Button>
				{outcome.kind === "sent" && !moved ? (
					<button
						type="button"
						onClick={onReread}
						className="cursor-pointer type-caption link"
					>
						Read again
					</button>
				) : null}
			</div>
			{outcome.kind === "sent" ? (
				<p role="status" className="type-caption text-secondary">
					{moved
						? "The agent reconnected and was sent a fresh snapshot."
						: "Reconnect requested. The snapshot instant above moves once the agent has reconnected."}
				</p>
			) : null}
			{outcome.kind === "offline" ? (
				<SeverityNote
					level="alert"
					role="alert"
					size="sm"
					prose
					className="type-caption"
				>
					The agent is offline, so nothing was sent.{" "}
					{outcome.lastSeen ? (
						<>
							Last heard from{" "}
							<time dateTime={outcome.lastSeen} className="type-mono-sm">
								{ago(outcome.lastSeen)}
							</time>{" "}
							({new Date(outcome.lastSeen).toISOString().replace(".000Z", "Z")}
							).
						</>
					) : (
						"It has never been heard from."
					)}
				</SeverityNote>
			) : null}
			{outcome.kind === "failed" ? (
				<SeverityNote
					level="error"
					role="alert"
					size="sm"
					prose
					className="type-caption"
				>
					{outcome.message}
				</SeverityNote>
			) : null}
		</div>
	);
}
