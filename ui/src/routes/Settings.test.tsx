import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { storageKey, ThemeProvider } from "@/theme/ThemeProvider";
import { Settings } from "./Settings";

vi.mock("@/api/externalOperators", () => ({
	listExternalUsers: async () => ({items: [], has_more: false}),
	listExternalSessions: async () => ({items: [], has_more: false}),
	listExternalAudit: async () => ({items: [], has_more: false}),
	setExternalUserStatus: vi.fn(), revokeExternalSession: vi.fn(),
}));

vi.mock("@/api/oidc", () => ({
	getOIDCConfig: async () => ({ configured: false, issuer: "", client_id: "", configuration_error: "OIDC issuer is not configured", login_enabled: false }),
	testOIDCDiscovery: vi.fn(),
}));

vi.mock("@/auth/SessionProvider", () => ({
	useSession: () => ({ expire: vi.fn() }),
	useMe: () => ({
		display_name: "Test operator",
		site: "lab",
		version: "test-version",
	}),
}));

afterEach(() => {
	cleanup();
	localStorage.removeItem(storageKey);
});

function renderSettings(path = "/settings") {
	return render(
		<ThemeProvider>
			<MemoryRouter initialEntries={[path]}>
				<Routes>
					<Route path="/settings/:section?" element={<Settings />} />
				</Routes>
			</MemoryRouter>
		</ThemeProvider>,
	);
}

describe("Settings", () => {
	it("renders actual operator metadata on the general page", () => {
		renderSettings();
		expect(screen.getByText("Test operator")).toBeTruthy();
		expect(screen.getByText("lab")).toBeTruthy();
		expect(screen.getByText("test-version")).toBeTruthy();
	});

	it("navigates to authentication and describes the SSO limitation", async () => {
		renderSettings();
		fireEvent.click(screen.getByRole("link", { name: "Authentication" }));
		expect(screen.getByText("Enabled (lab)")).toBeTruthy();
		expect(await screen.findByText("OIDC issuer is not configured")).toBeTruthy();
	});

	it("changes the existing persisted console theme", () => {
		localStorage.setItem(storageKey, "light");
		renderSettings("/settings/appearance");
		fireEvent.change(screen.getByLabelText("Theme"), {
			target: { value: "dark" },
		});
		expect(localStorage.getItem(storageKey)).toBe("dark");
		expect(document.documentElement.dataset.theme).toBe("dark");
	});

	it("shows available application roles and user directory", async () => {
		renderSettings("/settings/users");
		expect(screen.getByText("Innerwall.Admin")).toBeTruthy();
		expect(screen.getByText("Innerwall.PolicyOperator")).toBeTruthy();
		expect(screen.getByText("Innerwall.Viewer")).toBeTruthy();
		expect(await screen.findByText("No external users have signed in yet.")).toBeTruthy();
	});
});
