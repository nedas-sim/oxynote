import { mountSuspended } from "@nuxt/test-utils/runtime"
import type { VueWrapper } from "@vue/test-utils"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
	seedQueryData,
} from "~/composables/api/test-helpers"
import ApiKeySection from "./ApiKeySection.vue"
import {
	at,
	clearTeleportedOverlays,
	findButtonByText,
	raisedToasts,
	seedAuthOrganization,
	settleMutations,
	t,
} from "../test-helpers"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

// the query cache, the vue-sonner module mock and the teleported select
// options are app-wide singletons every mount in the file shares
describe("<ApiKeySection>", { concurrent: false }, () => {
	beforeEach(() => {
		clearTeleportedOverlays()
		clearQueryCache()
		vi.mocked(toast.custom).mockReset()
		seedAuthOrganization({
			id: "org1",
			name: "Acme",
			slug: "acme",
			logo: "",
			members: [member("u1", "ada"), member("u2", "architect-bot")],
			invitations: [],
		})
	})

	afterEach(disposeMockEndpoints)

	it("says there are no keys when the list is empty", async ({ expect }) => {
		seedKeys([])

		const wrapper = await mountSuspended(ApiKeySection)

		expect(wrapper.text()).toContain(
			t("settings.api-keys.keys-label", { count: 0 }),
		)
		expect(wrapper.text()).toContain(t("settings.api-keys.no-keys"))
		expect(wrapper.find("table").exists()).toBe(false)
	})

	it("lists each key with its member, scopes, expiry and last use", async ({
		expect,
	}) => {
		seedKeys([
			makeKey({ id: "k1", keyName: "architect" }),
			makeKey({
				id: "k2",
				keyName: "ci",
				scopes: ["documents:read", "documents:write"],
				expiresAt: "2027-06-01T00:00:00Z",
				lastUsedAt: "2026-11-24T12:00:00Z",
			}),
		])

		const wrapper = await mountSuspended(ApiKeySection)

		const rows = wrapper.findAll("tbody tr")
		expect(rows).toHaveLength(2)
		expect(wrapper.text()).toContain(
			t("settings.api-keys.keys-label", { count: 2 }),
		)
		expect(at(rows, 0).text()).toContain(
			t("settings.api-keys.key-label", {
				name: "architect",
				member: "architect-bot",
			}),
		)
		expect(at(rows, 0).text()).toContain(
			t("settings.api-keys.scopes.documents-read"),
		)
		expect(at(rows, 0).text()).toContain(t("settings.api-keys.never-used"))
		expect(at(rows, 1).text()).toContain(
			`${t("settings.api-keys.scopes.documents-read")}, ${t("settings.api-keys.scopes.documents-write")}`,
		)
		expect(at(rows, 1).text()).not.toContain(t("settings.api-keys.never-used"))
		// the date's form depends on the locale's short format, so only the
		// part around it is checked.
		expect(at(rows, 1).text()).toContain(
			t("settings.api-keys.scopes-with-expiry", {
				scopes: `${t("settings.api-keys.scopes.documents-read")}, ${t("settings.api-keys.scopes.documents-write")}`,
				date: "",
			}).trim(),
		)
	})

	it("names a key whose member left the workspace a former member", async ({
		expect,
	}) => {
		seedKeys([makeKey({ userId: "gone" })])

		const wrapper = await mountSuspended(ApiKeySection)

		expect(wrapper.text()).toContain(t("settings.api-keys.unknown-member"))
	})

	it("shows an unrecognised scope verbatim", async ({ expect }) => {
		seedKeys([makeKey({ scopes: ["wibble" as APIKeyScope] })])

		const wrapper = await mountSuspended(ApiKeySection)

		expect(wrapper.text()).toContain("wibble")
	})

	it("keeps the create button disabled until a member and a name are set", async ({
		expect,
	}) => {
		seedKeys([])

		const wrapper = await mountSuspended(ApiKeySection)

		expect(createButton(wrapper).attributes("disabled")).toBeDefined()

		await wrapper.get("input[type='text']").setValue("architect")

		expect(createButton(wrapper).attributes("disabled")).toBeDefined()
	})

	it("creates a read and write key for the picked member and shows its secret once", async ({
		expect,
	}) => {
		seedKeys([])
		const creations = mockEndpoint("POST", "/api/api-keys", () => ({
			...makeKey({ id: "k9" }),
			secret: "s3cret",
		}))
		const listCalls = mockEndpoint("GET", "/api/api-keys", () => [
			makeKey({ id: "k9" }),
		])
		const wrapper = await mountSuspended(ApiKeySection)

		await pickOption(wrapper, 0, "architect-bot")
		await pickOption(wrapper, 1, t("settings.api-keys.access.write"))
		await wrapper.get("input[type='text']").setValue(" architect ")
		await wrapper.get("input[type='date']").setValue("2027-06-01")
		await wrapper.get("form").trigger("submit")
		await settleMutations()

		expect(creations).toHaveLength(1)
		expect(creations[0]?.body).toEqual({
			userId: "u2",
			keyName: "architect",
			scopes: ["documents:read", "documents:write"],
			expiresAt: new Date("2027-06-01T00:00:00").toISOString(),
		})
		expect(listCalls).toHaveLength(1)
		expect(wrapper.find("code").text()).toBe("s3cret")
		expect(
			wrapper.get<HTMLInputElement>("input[type='text']").element.value,
		).toBe("")
		expect(raisedToasts()).toEqual([])
	})

	it("hides the secret once the admin is done with it", async ({ expect }) => {
		seedKeys([])
		mockEndpoint("POST", "/api/api-keys", () => ({
			...makeKey(),
			secret: "s3cret",
		}))
		mockEndpoint("GET", "/api/api-keys", () => [makeKey()])
		const wrapper = await mountSuspended(ApiKeySection)
		await createReadKey(wrapper)

		await findButtonByText(wrapper, t("settings.api-keys.dismiss")).trigger(
			"click",
		)

		expect(wrapper.find("code").exists()).toBe(false)
	})

	it("puts the secret on the clipboard", async ({ expect }) => {
		const writeText = vi
			.spyOn(navigator.clipboard, "writeText")
			.mockResolvedValue(undefined)
		seedKeys([])
		mockEndpoint("POST", "/api/api-keys", () => ({
			...makeKey(),
			secret: "s3cret",
		}))
		mockEndpoint("GET", "/api/api-keys", () => [makeKey()])
		const wrapper = await mountSuspended(ApiKeySection)
		await createReadKey(wrapper)

		await findButtonByText(
			wrapper,
			t("settings.api-keys.copy-button-screen-reader-hint"),
		).trigger("click")
		await settleMutations()

		expect(writeText).toHaveBeenCalledTimes(1)
		expect(writeText).toHaveBeenCalledWith("s3cret")
		expect(raisedToasts()).toMatchObject([
			{ type: "success", title: t("settings.api-keys.copied") },
		])
	})

	it("reports a key the server refused to create", async ({ expect }) => {
		seedKeys([])
		const creations = mockEndpoint("POST", "/api/api-keys", () => {
			throw createError({ statusCode: 409 })
		})
		mockEndpoint("GET", "/api/api-keys", () => [])
		const wrapper = await mountSuspended(ApiKeySection)

		await createReadKey(wrapper)

		expect(creations).toHaveLength(1)
		expect(wrapper.find("code").exists()).toBe(false)
		expect(raisedToasts()).toMatchObject([
			{ type: "error", title: t("settings.api-keys.errors.create.title") },
		])
	})

	it("revokes the key whose row was acted on", async ({ expect }) => {
		seedKeys([makeKey({ id: "k1" })])
		const deletions = mockEndpoint("DELETE", "/api/api-keys/k1", () => null)
		mockEndpoint("GET", "/api/api-keys", () => [])
		const wrapper = await mountSuspended(ApiKeySection)

		await findButtonByText(wrapper, t("settings.api-keys.revoke")).trigger(
			"click",
		)
		await settleMutations()

		expect(deletions).toHaveLength(1)
		expect(raisedToasts()).toEqual([])
	})

	it("reports a revoke the server refused", async ({ expect }) => {
		seedKeys([makeKey({ id: "k1" })])
		const deletions = mockEndpoint("DELETE", "/api/api-keys/k1", () => {
			throw createError({ statusCode: 500 })
		})
		mockEndpoint("GET", "/api/api-keys", () => [makeKey({ id: "k1" })])
		const wrapper = await mountSuspended(ApiKeySection)

		await findButtonByText(wrapper, t("settings.api-keys.revoke")).trigger(
			"click",
		)
		await settleMutations()

		expect(deletions).toHaveLength(1)
		expect(raisedToasts()).toMatchObject([
			{ type: "error", title: t("settings.api-keys.errors.revoke.title") },
		])
	})
})

function member(id: string, name: string) {
	return {
		id: `member-${id}`,
		organizationId: "org1",
		userId: id,
		role: "editor",
		createdAt: "2026-01-01T00:00:00Z",
		user: { name: name, email: `${name}@oxynote.test`, image: "" },
	}
}

function makeKey(overrides: Partial<APIKey> = {}): APIKey {
	return {
		id: "k1",
		organizationId: "org1",
		userId: "u2",
		keyName: "architect",
		scopes: ["documents:read"],
		expiresAt: null,
		lastUsedAt: null,
		createdAt: "2026-11-24T10:00:00Z",
		createdBy: "u1",
		...overrides,
	}
}

function seedKeys(keys: APIKey[]) {
	seedQueryData(["api-keys"], keys)
}

function createButton(wrapper: VueWrapper) {
	return findButtonByText(wrapper, t("settings.api-keys.create"))
}

// the select options are teleported into <body> once the trigger opens
async function pickOption(wrapper: VueWrapper, index: number, label: string) {
	await at(wrapper.findAll("[role='combobox']"), index).trigger("keydown", {
		key: "Enter",
	})
	await nextTick()

	const option = Array.from(
		document.body.querySelectorAll("[role='option']"),
	).find((o) => o.textContent.trim() === label)
	if (!option) {
		throw new Error(`no option "${label}"`)
	}

	option.dispatchEvent(
		new KeyboardEvent("keydown", { key: "Enter", bubbles: true }),
	)
	await nextTick()
}

async function createReadKey(wrapper: VueWrapper) {
	await pickOption(wrapper, 0, "architect-bot")
	await wrapper.get("input[type='text']").setValue("architect")
	await wrapper.get("form").trigger("submit")
	await settleMutations()
}
