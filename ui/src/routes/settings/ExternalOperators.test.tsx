import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ExternalOperators } from "./ExternalOperators";

const mocks = vi.hoisted(() => ({ users: vi.fn(), sessions: vi.fn(), disable: vi.fn(), revoke: vi.fn() }));

vi.mock("@/api/externalOperators", () => ({
	listExternalUsers: mocks.users,
	listExternalSessions: mocks.sessions,
	setExternalUserStatus: mocks.disable,
	revokeExternalSession: mocks.revoke,
	listExternalAudit: vi.fn(),
}));

vi.mock("@/auth/SessionProvider", () => ({
	useMe: () => ({ issuer: "https://issuer.example", subject: "admin", role: "administrator" }),
	useSession: () => ({ expire: vi.fn() }),
}));

const now = "2026-12-15T09:00:00Z";
const user = {
	id: "user-1", issuer: "https://issuer.example", subject: "viewer",
	display_name: "Viewer test", role: "viewer", disabled: false,
	created_at: now, last_login_at: now, active_sessions: 1,
};
const session = {
	id: "session-1", user_id: user.id, display_name: user.display_name,
	role: "viewer", created_at: now, expires_at: "2026-12-15T09:30:00Z",
};

beforeEach(() => {
	vi.resetAllMocks();
	mocks.users.mockResolvedValue({ items: [user], has_more: false });
	mocks.sessions.mockResolvedValue({ items: [session], has_more: false });
	mocks.disable.mockResolvedValue(undefined);
	mocks.revoke.mockResolvedValue(undefined);
});
afterEach(cleanup);

describe("ExternalOperators", () => {
	it("requires explicit confirmation before disabling a user", async () => {
		render(<ExternalOperators />);
		fireEvent.click(await screen.findByRole("button", { name: "Disable" }));
		const dialog = await screen.findByRole("dialog");
		expect(mocks.disable).not.toHaveBeenCalled();
		fireEvent.click(within(dialog).getByRole("button", { name: "Disable user" }));
		await waitFor(() => expect(mocks.disable).toHaveBeenCalledWith(user.id, true));
		await waitFor(() => expect(mocks.users).toHaveBeenCalledTimes(2));
	});

	it("revokes an individual session only after confirmation", async () => {
		render(<ExternalOperators />);
		fireEvent.click(await screen.findByRole("button", { name: "Revoke" }));
		const dialog = await screen.findByRole("dialog");
		expect(mocks.revoke).not.toHaveBeenCalled();
		fireEvent.click(within(dialog).getByRole("button", { name: "Revoke session" }));
		await waitFor(() => expect(mocks.revoke).toHaveBeenCalledWith(session.id));
		await waitFor(() => expect(mocks.sessions).toHaveBeenCalledTimes(2));
	});
});
