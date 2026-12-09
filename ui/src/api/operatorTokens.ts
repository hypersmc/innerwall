import { request } from "./client";
import type { components, operations } from "./generated";

export type OperatorToken = components["schemas"]["OperatorToken"];
export type MintOperatorTokenRequest =
	operations["mintOperatorToken"]["requestBody"]["content"]["application/json"];
export type MintedOperatorToken =
	operations["mintOperatorToken"]["responses"][201]["content"]["application/json"];

export function listOperatorTokens(): Promise<
	operations["listOperatorTokens"]["responses"][200]["content"]["application/json"]
> {
	return request("GET", "/operator-tokens");
}

export function mintOperatorToken(
	body: MintOperatorTokenRequest,
): Promise<MintedOperatorToken> {
	return request("POST", "/operator-tokens", body);
}

export function revokeOperatorToken(id: string): Promise<void> {
	return request("DELETE", `/operator-tokens/${encodeURIComponent(id)}`);
}
