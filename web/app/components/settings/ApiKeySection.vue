<script lang="ts" setup>
import { cn } from "#layers/ui/app/lib/utils"
import { showRequestErrorToast, showToastMessage } from "../toast"

const { fetchAPIKeys, createAPIKey, deleteAPIKey } = useApiKeyAPI()
const { fetchOrganization } = useAuthSession()
const { t } = useI18n({ useScope: "global" })

const keys = computed(() => fetchAPIKeys.data.value ?? [])
const members = computed(
	() => fetchOrganization.state.value.data?.data?.members ?? [],
)
const userId = ref("")
const keyName = ref("")
const access = ref<"read" | "write">("read")
const expiresOn = ref("")
// the secret of the key created last. The server sends it only once, so
// it stays on screen until the admin dismisses it.
const createdSecret = ref<string | null>(null)
const canCreate = computed(
	() => userId.value !== "" && keyName.value.trim() !== "",
)

function memberLabel(id: string) {
	const member = members.value.find((m) => m.userId === id)

	return member?.user.name ?? t("settings.api-keys.unknown-member")
}

function scopeLabel(scope: string) {
	switch (scope) {
		case "documents:read":
			return t("settings.api-keys.scopes.documents-read")
		case "documents:write":
			return t("settings.api-keys.scopes.documents-write")
	}

	return scope
}

async function create() {
	if (!canCreate.value) {
		return
	}

	try {
		const res = await createAPIKey.mutateAsync({
			userId: userId.value,
			keyName: keyName.value.trim(),
			scopes:
				access.value === "write"
					? ["documents:read", "documents:write"]
					: ["documents:read"],
			// a date input gives the day only. The key works until that day
			// starts in the admin's time zone.
			expiresAt: expiresOn.value
				? new Date(`${expiresOn.value}T00:00:00`).toISOString()
				: null,
		})

		createdSecret.value = res.secret
		keyName.value = ""
		expiresOn.value = ""
	} catch (error) {
		showRequestErrorToast(
			error,
			t("settings.api-keys.errors.create.title"),
			t("settings.api-keys.errors.create.description"),
		)
	}
}

async function copySecret() {
	if (createdSecret.value === null) {
		return
	}

	await navigator.clipboard.writeText(createdSecret.value)
	showToastMessage("success", t("settings.api-keys.copied"))
}

async function revoke(id: string) {
	try {
		await deleteAPIKey.mutateAsync(id)
	} catch (error) {
		showRequestErrorToast(
			error,
			t("settings.api-keys.errors.revoke.title"),
			t("settings.api-keys.errors.revoke.description"),
		)
	}
}
</script>
<template>
	<div class="flex flex-col">
		<div class="flex flex-col gap-0.5">
			<div class="text-2base">{{ $t("settings.api-keys.create-label") }}</div>
			<div class="text-xs text-muted-foreground">
				{{ $t("settings.api-keys.create-description") }}
			</div>
		</div>
		<form
			class="mt-2.5 flex flex-col gap-2 sm:flex-row sm:items-center"
			@submit.prevent="create"
		>
			<ShadcnUiSelect v-model="userId">
				<ShadcnUiSelectTrigger
					class="h-8 w-full text-2sm sm:w-40"
					:aria-label="$t('settings.api-keys.member-placeholder')"
				>
					<ShadcnUiSelectValue
						:placeholder="$t('settings.api-keys.member-placeholder')"
					/>
				</ShadcnUiSelectTrigger>
				<ShadcnUiSelectContent inside-modal>
					<ShadcnUiSelectItem
						v-for="member in members"
						:key="member.userId"
						:value="member.userId"
					>
						{{ member.user.name }}
					</ShadcnUiSelectItem>
				</ShadcnUiSelectContent>
			</ShadcnUiSelect>
			<ShadcnUiInput
				v-model="keyName"
				type="text"
				:placeholder="$t('settings.api-keys.name-placeholder')"
				:aria-label="$t('settings.api-keys.name-placeholder')"
				disable-focus-effect
				disable-destructive-effect
				:class="cn('h-8 w-full text-2sm! sm:w-40')"
			/>
			<ShadcnUiSelect v-model="access">
				<ShadcnUiSelectTrigger
					class="h-8 w-full text-2sm sm:w-36"
					:aria-label="$t('settings.api-keys.access-label')"
				>
					<ShadcnUiSelectValue />
				</ShadcnUiSelectTrigger>
				<ShadcnUiSelectContent inside-modal>
					<ShadcnUiSelectItem value="read">
						{{ $t("settings.api-keys.access.read") }}
					</ShadcnUiSelectItem>
					<ShadcnUiSelectItem value="write">
						{{ $t("settings.api-keys.access.write") }}
					</ShadcnUiSelectItem>
				</ShadcnUiSelectContent>
			</ShadcnUiSelect>
			<ShadcnUiInput
				v-model="expiresOn"
				type="date"
				:aria-label="$t('settings.api-keys.expiry-label')"
				disable-focus-effect
				disable-destructive-effect
				:class="cn('h-8 w-full text-2sm! sm:w-36')"
			/>
			<ShadcnUiButton
				type="submit"
				size="sm"
				class="h-8"
				:disabled="!canCreate"
			>
				{{ $t("settings.api-keys.create") }}
			</ShadcnUiButton>
		</form>
		<div
			v-if="createdSecret !== null"
			class="mt-3 flex flex-col gap-1.5 rounded-md border bg-background px-3 py-2"
		>
			<div class="text-2sm">{{ $t("settings.api-keys.secret-label") }}</div>
			<div class="flex items-center gap-1.5">
				<code class="min-w-0 flex-1 truncate font-mono text-2sm">
					{{ createdSecret }}
				</code>
				<ShadcnUiButton
					type="button"
					class="size-6 shrink-0 bg-transparent p-0"
					variant="outline"
					@click="copySecret"
				>
					<Icon name="lucide:copy" size="0.75rem" />
					<span class="sr-only">
						{{ $t("settings.api-keys.copy-button-screen-reader-hint") }}
					</span>
				</ShadcnUiButton>
				<ShadcnUiButton
					type="button"
					variant="ghost-plain"
					class="p-0 text-sm"
					@click="createdSecret = null"
				>
					{{ $t("settings.api-keys.dismiss") }}
				</ShadcnUiButton>
			</div>
		</div>
		<div class="my-3.5 h-px w-full bg-border" />
		<div class="flex w-full flex-col gap-0.75">
			<i18n-t
				keypath="settings.api-keys.keys-label"
				scope="global"
				tag="div"
				class="text-2base"
			>
				<template #count>{{ keys.length }}</template>
			</i18n-t>
			<div v-if="keys.length === 0" class="text-2sm text-muted-foreground">
				{{ $t("settings.api-keys.no-keys") }}
			</div>
			<table v-else class="w-full table-fixed">
				<colgroup>
					<col class="w-auto" />
					<col class="hidden md:table-column md:w-30" />
					<col class="w-16" />
				</colgroup>
				<tbody class="divide-y divide-border/70 dark:divide-border/50">
					<tr v-for="key in keys" :key="key.id">
						<td class="py-2">
							<div class="flex min-w-0 flex-col">
								<div class="truncate text-sm">
									{{
										$t("settings.api-keys.key-label", {
											name: key.keyName,
											member: memberLabel(key.userId),
										})
									}}
								</div>
								<div class="truncate text-2sm text-muted-foreground">
									{{
										key.expiresAt
											? $t("settings.api-keys.scopes-with-expiry", {
													scopes: key.scopes.map(scopeLabel).join(", "),
													date: $d(new Date(key.expiresAt), "short"),
												})
											: key.scopes.map(scopeLabel).join(", ")
									}}
								</div>
							</div>
						</td>
						<td class="hidden md:table-cell">
							<div class="flex min-w-0 flex-col">
								<div class="text-2sm text-muted-foreground">
									{{ $t("settings.api-keys.last-used-label") }}
								</div>
								<div class="text-2sm text-muted-foreground">
									{{
										key.lastUsedAt
											? $d(new Date(key.lastUsedAt), "short")
											: $t("settings.api-keys.never-used")
									}}
								</div>
							</div>
						</td>
						<td>
							<div
								class="flex h-full items-center justify-end whitespace-nowrap"
							>
								<ShadcnUiButton
									type="button"
									variant="ghost-plain-destructive"
									:class="cn('p-0 text-sm')"
									@click="revoke(key.id)"
								>
									{{ $t("settings.api-keys.revoke") }}
								</ShadcnUiButton>
							</div>
						</td>
					</tr>
				</tbody>
			</table>
		</div>
	</div>
</template>
