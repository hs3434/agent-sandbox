package mcpserver

import (
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// imageResult is a tool result whose wire form carries MCP content blocks:
// first the JSON factual-metadata text block (so text-only clients and the
// CallTool JSON seam still parse a meaningful payload), then one standard
// image block (multimodal runtimes forward it to the model; text-only
// runtimes substitute their own unsupported-media notice).
type imageResult struct {
	meta map[string]any
	mime string
	data []byte
}

// MarshalJSON is the CallTool JSON seam (metadata only — the image bytes
// travel through MCP content blocks on the real tool face).
func (r imageResult) MarshalJSON() ([]byte, error) { return json.Marshal(r.meta) }

// mcpContent builds the [text metadata, image] content array. No
// StructuredContent is populated (MCP clients such as OpenCode/Codex/Claude
// Code drop content[] when structuredContent is present).
func (r imageResult) mcpContent() []mcp.Content {
	b, _ := json.Marshal(r.meta)
	return []mcp.Content{
		&mcp.TextContent{Text: string(b)},
		&mcp.ImageContent{Data: r.data, MIMEType: r.mime},
	}
}

// mediaContentProvider is detected by the MCP tool wrapper in server.go.
type mediaContentProvider interface {
	mcpContent() []mcp.Content
}
