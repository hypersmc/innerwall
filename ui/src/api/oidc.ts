import { request } from "./client";
import type { operations } from "./generated";

export type OIDCConfig =
	operations["getOIDCConfig"]["responses"][200]["content"]["application/json"];
export type DiscoveryResult =
	operations["testOIDCDiscovery"]["responses"][200]["content"]["application/json"];

export function getOIDCLoginStatus(): Promise<
	operations["getOIDCLoginStatus"]["responses"][200]["content"]["application/json"]
> {
	return request("GET", "/oidc/status");
}

export function getOIDCConfig(): Promise<OIDCConfig> {
	return request("GET", "/oidc/config");
}

export function testOIDCDiscovery(): Promise<DiscoveryResult> {
	return request("POST", "/oidc/discovery");
}
