package recognize

import (
	"encoding/json"

	"ledger-snap/internal/config"
	"ledger-snap/internal/openrouter"
)

const (
	extractionMaxTokens = 8000
	imageMaxSide        = 1568
	imageMinSide        = 280
	jpegQuality         = 85
)

// extractionRequest asks for JSON about text and, when given, an image.
func extractionRequest(m config.ExtractionModel, name string, schema map[string]any, text string, image []byte) openrouter.ChatRequest {
	if m.SchemaInPrompt {
		b, _ := json.Marshal(schema)
		text += "\n\n只输出一个 JSON 对象，符合这个 JSON Schema：\n" + string(b)
	}
	content := []any{map[string]any{"type": "text", "text": text}}
	if image != nil {
		content = append(content, openrouter.ImagePart(image))
	}
	// Omit temperature: models such as Claude Haiku 5.5 do not advertise it in
	// OpenRouter supported_parameters, which causes require_parameters=true to 404.
	req := openrouter.ChatRequest{
		Model:     m.Model,
		Messages:  []openrouter.Message{{Role: "user", Content: content}},
		MaxTokens: extractionMaxTokens,
		Provider:  openrouter.Routing(m.Route, !m.SchemaInPrompt),
	}
	if !m.SchemaInPrompt {
		req.ResponseFormat = openrouter.JSONSchemaFormat(name, schema)
	}
	if m.ReasoningEffort != "" {
		req.Reasoning = map[string]any{"effort": m.ReasoningEffort, "exclude": true}
	}
	return req
}
