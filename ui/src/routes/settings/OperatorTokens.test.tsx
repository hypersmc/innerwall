import {
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { OperatorToken } from "@/api/operatorTokens";
import { OperatorTokens } from "./OperatorTokens";

const mocks = vi.hoisted(() => ({
	list: vi.fn(),
	mint: vi.fn(),
	revoke: vi.fn(),
	expire: vi.fn(),
}));

vi.mock("@/api/operatorTokens", () => ({
	listOperatorTokens: mocks.list,
	mintOperatorToken: mocks.mint,
	revokeOperatorToken: mocks.revoke,
}));

vi.mock("@/auth/SessionProvider", () => ({
	useSession: () => ({ expire: mocks.expire }),
}));

const token: OperatorToken = {
	id: "test-id",
	name: "Automation",
	prefix: "iwo_test",
	state: "valid",
	created_at: "2026-12-01T10:00:00Z",
	last_used_at: null,
	expires_at: null,
	revoked_at: null,
};

beforeEach(() => {
	vi.resetAllMocks();
	mocks.list.mockResolvedValue({ tokens: [token] });
});

afterEach(cleanup);

describe("OperatorTokens", () => {
	it("lists metadata without displaying a secret", async () => {
		render(<OperatorTokens />);
		expect(await screen.findByText("Automation")).toBeTruthy();
		expect(screen.getByText("iwo_test…")).toBeTruthy();
		expect(screen.queryByLabelText("Token secret")).toBeNull();
	});

	it("mints a token with a default lifetime and removes the secret when closed", async () => {
		mocks.mint.mockResolvedValue({ ...token, token: "iwo_fake_secret_for_test" });
		render(<OperatorTokens />);
		await screen.findByText("Automation");
		fireEvent.click(screen.getByRole("button", { name: "Mint token" }));
		const dialog = await screen.findByRole("dialog");
		fireEvent.change(within(dialog).getByLabelText("Name"), {
			target: { value: "Automation" },
		});
		fireEvent.click(within(dialog).getByRole("button", { name: "Mint token" }));
		const secret = await within(dialog).findByLabelText("Token secret");
		expect((secret as HTMLTextAreaElement).value).toBe("iwo_fake_secret_for_test");
		expect(mocks.mint).toHaveBeenCalledWith({
			name: "Automation",
			ttl_seconds: 2592000,
		});
		fireEvent.click(within(dialog).getByRole("button", { name: "Done" }));
		await waitFor(() => expect(screen.queryByLabelText("Token secret")).toBeNull());
		expect(mocks.list).toHaveBeenCalledTimes(2);
	});

	it("does not revoke until the operator explicitly confirms", async () => {
		mocks.revoke.mockResolvedValue(undefined);
		render(<OperatorTokens />);
		fireEvent.click(await screen.findByRole("button", { name: "Revoke Automation" }));
		const dialog = await screen.findByRole("dialog");
		expect(mocks.revoke).not.toHaveBeenCalled();
		fireEvent.click(within(dialog).getByRole("button", { name: "Revoke token" }));
		await waitFor(() => expect(mocks.revoke).toHaveBeenCalledWith("test-id"));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		expect(mocks.list).toHaveBeenCalledTimes(2);
	});
});
