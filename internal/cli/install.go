package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"projmem/internal/install"
)

func runInstallImpl(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(stderr)
	projmemBin := fs.String("projmem-bin", "", "path to projmem binary (default: current executable)")
	mcpBin := fs.String("mcp-bin", "", "path to projmem-mcp binary (default: sibling of projmem binary)")
	configDir := fs.String("config-dir", "", "OpenCode config directory (default: ~/.config/opencode)")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	res, err := install.Install(install.Options{
		ProjmemBin: *projmemBin,
		MCPBin:     *mcpBin,
		ConfigDir:  *configDir,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: install: %v\n", err)
		return 1
	}
	if *asJSON {
		if err := json.NewEncoder(stdout).Encode(res); err != nil {
			fmt.Fprintf(stderr, "error: encode JSON: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "installed projmem binary: %s\n", res.ProjmemBin)
	fmt.Fprintf(stdout, "installed projmem-mcp binary: %s\n", res.MCPBin)
	fmt.Fprintf(stdout, "installed OpenCode plugin: %s\n", res.PluginPath)
	return 0
}
