import { createContext, type ReactNode, useContext } from "react";
import type { Me } from "@/api/schema";

export function permissionsFor(me: Pick<Me, "role" | "issuer" | "subject">) {
	const administrator =
		me.role === "administrator" ||
		(!me.role && !me.issuer && !me.subject);
	return {
		administrator,
		canEdit: administrator || me.role === "policy_operator",
	};
}

const PermissionsContext = createContext({
	administrator: false,
	canEdit: false,
});

export function PermissionsProvider({ me, children }: { me: Me; children: ReactNode }) {
	return (
		<PermissionsContext.Provider value={permissionsFor(me)}>
			{children}
		</PermissionsContext.Provider>
	);
}

// Presentation only: the API independently authorizes every write.
export function usePermissions() {
	return useContext(PermissionsContext);
}
