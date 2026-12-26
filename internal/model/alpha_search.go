package model

// AlphaSearchRequest describes the standalone Codex search payload. Unknown fields
// are preserved by the proxy for clients using a newer version of the protocol.
type AlphaSearchRequest struct {
	Model           string           `json:"model" binding:"required" example:"gpt-6-astra"`
	ID              string           `json:"id,omitempty" example:"search-1"`
	Commands        map[string]any   `json:"commands,omitempty"`
	Input           []map[string]any `json:"input,omitempty"`
	Settings        map[string]any   `json:"settings,omitempty"`
	Reasoning       map[string]any   `json:"reasoning,omitempty"`
	MaxOutputTokens int              `json:"max_output_tokens,omitempty" example:"2000"`
}

type AlphaSearchResponse struct {
	Output          string           `json:"output,omitempty"`
	EncryptedOutput string           `json:"encrypted_output,omitempty"`
	Results         []map[string]any `json:"results,omitempty"`
}
