import { afterEach, beforeEach, describe, it } from "vitest"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
	runInApp,
} from "./test-helpers"
import useApiKeyAPI from "./useApiKeyAPI"

const stubKey = {
	id: "key1",
	organizationId: "org1",
	userId: "u2",
	keyName: "architect",
	scopes: ["documents:read"],
	expiresAt: null,
	lastUsedAt: null,
	createdAt: "2026-11-24T10:00:00Z",
	createdBy: "u1",
}

describe("useApiKeyAPI", { concurrent: false }, () => {
	// the tests share the app-wide query cache and the test-time endpoint
	// registry, so they cannot interleave
	beforeEach(clearQueryCache)

	afterEach(disposeMockEndpoints)

	describe("fetchAPIKeys", () => {
		it("fetches the organization's keys", async ({ expect }) => {
			const listCalls = mockEndpoint("GET", "/api/api-keys", () => [stubKey])
			const api = makeAPI()

			const result = await api.fetchAPIKeys.refresh()

			expect(result.data).toEqual([stubKey])
			expect(listCalls).toHaveLength(1)
		})
	})

	describe("createAPIKey", () => {
		it("posts the key, returns its secret and refreshes the list", async ({
			expect,
		}) => {
			const createCalls = mockEndpoint("POST", "/api/api-keys", () => ({
				...stubKey,
				secret: "s3cret",
			}))
			const listCalls = mockEndpoint("GET", "/api/api-keys", () => [stubKey])
			const api = makeAPI()
			await api.fetchAPIKeys.refresh()

			const result = await api.createAPIKey.mutateAsync({
				userId: "u2",
				keyName: "architect",
				scopes: ["documents:read"],
				expiresAt: null,
			})

			expect(result.secret).toBe("s3cret")
			expect(createCalls).toHaveLength(1)
			expect(createCalls[0]?.body).toEqual({
				userId: "u2",
				keyName: "architect",
				scopes: ["documents:read"],
				expiresAt: null,
			})
			expect(listCalls).toHaveLength(2)
		})
	})

	describe("deleteAPIKey", () => {
		it("deletes the key and refreshes the list", async ({ expect }) => {
			const deleteCalls = mockEndpoint(
				"DELETE",
				"/api/api-keys/key1",
				() => null,
			)
			const listCalls = mockEndpoint("GET", "/api/api-keys", () => [])
			const api = makeAPI()
			await api.fetchAPIKeys.refresh()

			await api.deleteAPIKey.mutateAsync("key1")

			expect(deleteCalls).toHaveLength(1)
			expect(listCalls).toHaveLength(2)
		})
	})
})

function makeAPI() {
	return runInApp(() => useApiKeyAPI())
}
