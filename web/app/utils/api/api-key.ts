export type APIKeyScope = "documents:read" | "documents:write"

// an API key as /api/api-keys lists it. The secret is never part of it.
export interface APIKey {
	id: string
	organizationId: string
	userId: string
	keyName: string
	scopes: APIKeyScope[]
	expiresAt: string | null
	lastUsedAt: string | null
	createdAt: string
	createdBy: string | null
}

export interface APIKeyCreateRequest {
	userId: string
	keyName: string
	scopes: APIKeyScope[]
	expiresAt: string | null
}

// the creation answer is the only time the secret is sent.
export interface APIKeyCreateResponse extends APIKey {
	secret: string
}
