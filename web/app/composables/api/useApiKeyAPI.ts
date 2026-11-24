import type { APIKey, APIKeyCreateRequest, APIKeyCreateResponse } from "~/utils"

const API_KEY_QUERY_KEYS = {
	list: ["api-keys"] as const,
}

export default function () {
	const { $coreAPIClient } = useNuxtApp()
	const queryCache = useQueryCache()

	const fetchAPIKeys = useQuery({
		key: API_KEY_QUERY_KEYS.list,
		query: async () => {
			return await $coreAPIClient<APIKey[]>(`/api/api-keys`, {
				method: "GET",
			})
		},
		refetchOnMount: false,
		refetchOnWindowFocus: false,
		refetchOnReconnect: false,
		staleTime: 60 * 1000, // 1 min
	})

	// the answer carries the secret. It is the only time the server sends
	// it, so the caller has to show it straight away.
	const createAPIKey = useMutation({
		mutation: async (req: APIKeyCreateRequest) => {
			return await $coreAPIClient<APIKeyCreateResponse>(`/api/api-keys`, {
				method: "POST",
				body: req,
			})
		},
		onSettled: () =>
			queryCache.invalidateQueries({ key: API_KEY_QUERY_KEYS.list }),
	})

	const deleteAPIKey = useMutation({
		mutation: async (id: string) => {
			await $coreAPIClient(`/api/api-keys/${id}`, { method: "DELETE" })
		},
		onSettled: () =>
			queryCache.invalidateQueries({ key: API_KEY_QUERY_KEYS.list }),
	})

	return { fetchAPIKeys, createAPIKey, deleteAPIKey }
}
