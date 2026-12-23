package opencodeplugin

import (
	_ "embed"
	"encoding/json"
	"strings"
)

//go:embed projmem.js
var Source string

func jsStringContent(s string) string {
	b, _ := json.Marshal(s)
	if len(b) >= 2 {
		return string(b[1 : len(b)-1])
	}
	return s
}

// Render substitutes installer-specific absolute binary paths into the
// OpenCode plugin source.
func Render(projmemBin, mcpBin string) ([]byte, error) {
	out := strings.ReplaceAll(Source, "__PROJMEM_BIN__", jsStringContent(projmemBin))
	out = strings.ReplaceAll(out, "__PROJMEM_MCP_BIN__", jsStringContent(mcpBin))
	return []byte(out), nil
}
