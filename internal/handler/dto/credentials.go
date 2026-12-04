package dto

// CredentialFieldMetadata reports whether a credential is stored.
type CredentialFieldMetadata struct {
	Configured bool `json:"configured"`
}

// CredentialsResponse reports configuration status by field name.
type CredentialsResponse struct {
	Fields map[string]CredentialFieldMetadata `json:"fields"`
}
