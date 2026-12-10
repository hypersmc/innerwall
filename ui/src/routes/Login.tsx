import { type FormEvent, useEffect, useId, useState } from "react";
import { Navigate, useLocation, useNavigate } from "react-router";
import { ProblemError } from "@/api/client";
import { getOIDCLoginStatus } from "@/api/oidc";
import { ProblemType } from "@/api/schema";
import { useSession } from "@/auth/SessionProvider";
import { Icon } from "@/components/Icon";
import { SeverityNote } from "@/components/StatusGlyph";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Lockup } from "@/shell/Logo";

// The login screen preserves local password authentication alongside the
// optional lab SSO flow; the surface's refusals are rendered inline, and
// the one that means "this control plane has no password yet" replaces
// the form with the instruction to set one on the host, since no
// endpoint can.
export function Login() {
	const { session, login } = useSession();
	const location = useLocation();
	const navigate = useNavigate();
	const [password, setPassword] = useState("");
	const [submitting, setSubmitting] = useState(false);
	const [problem, setProblem] = useState<ProblemError | null>(null);
	const [retryIn, setRetryIn] = useState<number | null>(null);
	const passwordId = useId();
	const problemId = useId();

	// A throttled attempt counts down the interval the surface named.
	useEffect(() => {
		if (retryIn === null || retryIn <= 0) return;
		const t = setTimeout(
			() => setRetryIn((s) => (s === null ? null : s - 1)),
			1000,
		);
		return () => clearTimeout(t);
	}, [retryIn]);

	if (session.status === "authenticated") {
		const from = (location.state as { from?: string } | null)?.from;
		return (
			<Navigate to={from && from !== "/login" ? from : "/simulation"} replace />
		);
	}

	async function submit(e: FormEvent) {
		e.preventDefault();
		if (submitting) return;
		setSubmitting(true);
		setProblem(null);
		try {
			await login(password);
			const from = (location.state as { from?: string } | null)?.from;
			navigate(from && from !== "/login" ? from : "/simulation", {
				replace: true,
			});
		} catch (err) {
			if (err instanceof ProblemError) {
				setProblem(err);
				setRetryIn(
					err.type === ProblemType.tooManyAttempts
						? (err.retryAfterSeconds ?? 60)
						: null,
				);
			} else {
				setProblem(
					new ProblemError({
						type: ProblemType.internal,
						title: "Sign in failed",
						status: 0,
						detail:
							err instanceof Error
								? err.message
								: "the control plane could not be reached",
					}),
				);
			}
			setPassword("");
		} finally {
			setSubmitting(false);
		}
	}

	const noPassword = problem?.type === ProblemType.noPassword;

	return (
		<div className="flex min-h-dvh items-center justify-center bg-canvas px-5 py-12 text-primary">
			<div className="w-full max-w-[360px] rounded-dialog border border-overlay bg-popover p-6 shadow-overlay">
				<div className="flex items-center gap-2.5">
					<Lockup />
					<span className="ml-auto type-caption text-tertiary first-letter:uppercase">
						operator console
					</span>
				</div>
				{noPassword ? (
					<FreshInstall onRetry={() => setProblem(null)} />
				) : (
					<form onSubmit={submit} className="mt-[22px]" noValidate>
						<Label htmlFor={passwordId}>Operator password</Label>
						<Input
							id={passwordId}
							name="password"
							type="password"
							autoComplete="current-password"
							autoFocus
							required
							value={password}
							onChange={(e) => setPassword(e.target.value)}
							aria-invalid={problem ? true : undefined}
							aria-describedby={problem ? problemId : undefined}
							className="mt-[7px] h-control-sm font-mono"
						/>
						{problem ? (
							<p id={problemId} role="alert" className="mt-2.5">
								<SeverityNote level="error" size="sm" className="type-caption">
									{describe(problem, retryIn)}
								</SeverityNote>
							</p>
						) : null}
						<Button
							type="submit"
							size="block"
							className="mt-3.5"
							disabled={
								submitting ||
								password === "" ||
								(retryIn !== null && retryIn > 0)
							}
						>
							{submitting ? "Signing in…" : "Sign in"}
						</Button>
					</form>
				)}
				<OIDCSignIn failed={new URLSearchParams(location.search).has("oidc_error")} />
			</div>
		</div>
	);
}

function OIDCSignIn({ failed }: { failed: boolean }) {
	const [enabled, setEnabled] = useState(false);
	useEffect(() => {
		let active = true;
		getOIDCLoginStatus().then(
			(result) => { if (active) setEnabled(result.enabled); },
			() => { if (active) setEnabled(false); },
		);
		return () => { active = false; };
	}, []);
	if (!enabled && !failed) return null;
	return (
		<div className="mt-4 space-y-3 border-t border-hairline pt-4">
			{failed ? <p role="alert" className="type-caption text-status-critical-fg">SSO sign-in failed. Check your application assignment or ask the administrator. Local sign-in remains available.</p> : null}
			{enabled ? (
				<Button asChild variant="secondary" size="block">
					<a href="/api/v1/oidc/start">Sign in with SSO</a>
				</Button>
			) : null}
		</div>
	);
}

// describe turns a refusal into the sentence beside the field. The
// throttle sentence carries the countdown; everything else is the
// surface's own detail.
export function describe(
	problem: ProblemError,
	retryIn: number | null,
): string {
	switch (problem.type) {
		case ProblemType.invalidCredentials:
			return "That password is not correct.";
		case ProblemType.tooManyAttempts:
			return retryIn !== null && retryIn > 0
				? `Too many attempts. Try again in ${retryIn}s.`
				: "Too many attempts. Try again.";
		case ProblemType.crossOrigin:
			return "The request was refused as cross-origin; open the console from the control plane's own address.";
		default:
			return problem.problem.detail ?? problem.problem.title;
	}
}

// FreshInstall is the no-password state: the control plane has no
// operator password and only the command line on its host can set one.
function FreshInstall({ onRetry }: { onRetry: () => void }) {
	return (
		<div className="mt-6" data-testid="fresh-install">
			<div className="flex gap-2.5 rounded-panel bg-wash-selected px-4 py-3">
				<Icon name="info" className="mt-0.5" />
				<div className="min-w-0 flex-1">
					<h1 className="type-dense-strong text-primary">
						No operator password has been set
					</h1>
					<p className="mt-1.5 type-dense text-secondary">
						This control plane is freshly installed. The password is set from
						the command line on the control-plane host, and nowhere else:
					</p>
					<pre className="mt-3 overflow-x-auto rounded-control border border-stronger bg-field-sunk px-3 py-2 type-mono-sm text-primary">
						innerwall operator set-password
					</pre>
					<p className="mt-3 type-caption text-tertiary">
						The command also takes the display name shown in this console. Once
						it has run, sign in here.
					</p>
				</div>
			</div>
			<Button
				variant="secondary"
				size="block"
				className="mt-3.5"
				onClick={onRetry}
			>
				Sign in
			</Button>
		</div>
	);
}
