export const settingsGroups = [
	{
		label: "General",
		items: [
			{ id: "general", label: "General" },
			{ id: "appearance", label: "Appearance" },
		],
	},
	{
		label: "Access & security",
		items: [
			{ id: "authentication", label: "Authentication" },
			{ id: "users", label: "Users & roles" },
			{ id: "api-tokens", label: "API tokens" },
			{ id: "certificates", label: "Certificates" },
		],
	},
	{
		label: "System",
		items: [
			{ id: "retention", label: "Data retention" },
			{ id: "notifications", label: "Notifications" },
			{ id: "audit", label: "Audit logs" },
			{ id: "system", label: "System information" },
		],
	},
] as const;

export const settingsSections = settingsGroups.flatMap<{ id: string; label: string }>((group) => [
	...group.items,
]);

export function settingsPath(id: string): string {
	return id === "general" ? "/settings" : `/settings/${id}`;
}

export function settingsLabel(id: string): string | undefined {
	return settingsSections.find((section) => section.id === id)?.label;
}
