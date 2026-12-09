import { type ReactNode, useId } from "react";
import { useMe } from "@/auth/SessionProvider";
import { type Theme, useTheme } from "@/theme/ThemeProvider";

// Settings exposes existing console preferences and operator information.
// Authentication remains the single-operator model of ADR-0021.
export function Settings() {
	const me = useMe();
	const { theme, setTheme } = useTheme();
	const themeId = useId();

	return (
		<div className="mx-auto w-full max-w-[880px] space-y-6 px-4 py-5 sm:px-8">
			<div className="space-y-1">
				<h1 className="type-page-title text-primary">Settings</h1>
				<p className="text-secondary">
					Manage this browser's console preferences and view operator details.
				</p>
			</div>
			<Section title="Appearance" description="Preferences for this browser.">
				<Row label={<label htmlFor={themeId}>Theme</label>}>
					<select
						id={themeId}
						value={theme}
						onChange={(event) => setTheme(event.target.value as Theme)}
						className="h-control min-w-[112px] rounded-control border border-strong bg-control-raised px-2 text-primary focus-visible:focus-ring"
					>
						<option value="light">Light</option>
						<option value="dark">Dark</option>
					</select>
				</Row>
			</Section>
			<Section
				title="Operator"
				description="Identity returned by the control plane."
			>
				<Row label="Display name">{me.display_name ?? "Operator"}</Row>
				<Row label="Site">{me.site || "Not specified"}</Row>
				<Row label="Control plane version">
					<span className="type-mono-sm">{me.version || "Not reported"}</span>
				</Row>
			</Section>
			<Section
				title="Authentication"
				description="Current authentication capabilities."
			>
				<Row label="Sign-in method">Local operator password</Row>
				<Row label="Authorization">Single operator</Row>
				<Row label="Delegated sign-on (SSO)">Not supported</Row>
				<div className="space-y-2 px-4 py-3 text-secondary">
					<p>
						To change the operator password, run this command on the
						control-plane host with the required database access:
					</p>
					<code className="block overflow-x-auto rounded-control border border-hairline bg-field-sunk p-2 type-mono-sm text-primary">
						innerwall operator set-password
					</code>
				</div>
			</Section>
		</div>
	);
}

function Section({
	title,
	description,
	children,
}: {
	title: string;
	description: string;
	children: ReactNode;
}) {
	return (
		<section className="overflow-hidden rounded-panel border border-overlay bg-card">
			<div className="space-y-1 border-b border-hairline px-4 py-3">
				<h2 className="type-dense-strong text-primary">{title}</h2>
				<p className="type-caption text-secondary">{description}</p>
			</div>
			<div className="divide-y divide-hairline">{children}</div>
		</section>
	);
}

function Row({ label, children }: { label: ReactNode; children: ReactNode }) {
	return (
		<div className="flex min-h-row-pitch flex-wrap items-center justify-between gap-2 px-4 py-2">
			<span className="text-secondary">{label}</span>
			<div className="min-w-0 break-words text-primary">{children}</div>
		</div>
	);
}
