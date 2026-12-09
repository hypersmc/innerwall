import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { storageKey, ThemeProvider } from "@/theme/ThemeProvider";
import { Settings } from "./Settings";

vi.mock("@/auth/SessionProvider", () => ({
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

describe("Settings", () => {
	it("renders actual operator metadata and the current authentication limitation", () => {
		render(
			<ThemeProvider>
				<Settings />
			</ThemeProvider>,
		);
		expect(screen.getByText("Test operator")).toBeTruthy();
		expect(screen.getByText("lab")).toBeTruthy();
		expect(screen.getByText("test-version")).toBeTruthy();
		expect(screen.getByText("Not supported")).toBeTruthy();
	});

	it("changes the existing persisted console theme", () => {
		localStorage.setItem(storageKey, "light");
		render(
			<ThemeProvider>
				<Settings />
			</ThemeProvider>,
		);
		fireEvent.change(screen.getByLabelText("Theme"), {
			target: { value: "dark" },
		});
		expect(localStorage.getItem(storageKey)).toBe("dark");
		expect(document.documentElement.dataset.theme).toBe("dark");
	});
});
