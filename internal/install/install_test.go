package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeFakeBinary(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0755); err != nil {
		t.Fatal(err)
	}
}

func TestInstallCopiesBinariesAndPluginIdempotently(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src")
	if err := os.MkdirAll(srcDir, 0755); err != nil {
		t.Fatal(err)
	}
	projmemSrc := filepath.Join(srcDir, "projmem")
	mcpSrc := filepath.Join(srcDir, "projmem-mcp")
	writeFakeBinary(t, projmemSrc, "fake-projmem-binary")
	writeFakeBinary(t, mcpSrc, "fake-mcp-binary")

	home := filepath.Join(tmp, "home", ".projmem")
	configDir := filepath.Join(tmp, "xdg", "opencode")
	if err := os.MkdirAll(configDir, 0755); err != nil {
		t.Fatal(err)
	}
	opencodeJSONPath := filepath.Join(configDir, "opencode.json")
	originalConfig := `{"$schema":"https://opencode.ai/config.json","mcp":{"servers":{}}}`
	if err := os.WriteFile(opencodeJSONPath, []byte(originalConfig), 0644); err != nil {
		t.Fatal(err)
	}

	opts := Options{ProjmemBin: projmemSrc, MCPBin: mcpSrc, Home: home, ConfigDir: configDir}
	res, err := Install(opts)
	if err != nil {
		t.Fatal(err)
	}
	if res.ProjmemBin != filepath.Join(home, "bin", "projmem") {
		t.Fatalf("unexpected projmem path: %s", res.ProjmemBin)
	}
	for _, item := range []struct {
		path string
		want string
	}{
		{res.ProjmemBin, "fake-projmem-binary"},
		{res.MCPBin, "fake-mcp-binary"},
	} {
		b, err := os.ReadFile(item.path)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != item.want {
			t.Fatalf("%s content = %q want %q", item.path, b, item.want)
		}
		info, err := os.Stat(item.path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0755 {
			t.Fatalf("%s mode = %o want 0755", item.path, info.Mode().Perm())
		}
	}
	wantPlugin := filepath.Join(configDir, "plugins", "projmem.js")
	if res.PluginPath != wantPlugin {
		t.Fatalf("plugin path = %s want %s", res.PluginPath, wantPlugin)
	}
	pluginBytes, err := os.ReadFile(wantPlugin)
	if err != nil {
		t.Fatal(err)
	}
	pluginText := string(pluginBytes)
	if !strings.Contains(pluginText, `id: "projmem"`) || !strings.Contains(pluginText, res.ProjmemBin) || !strings.Contains(pluginText, res.MCPBin) {
		t.Fatalf("plugin content missing expected pieces:\n%s", pluginText)
	}
	if strings.Contains(pluginText, "__PROJMEM_BIN__") || strings.Contains(pluginText, "__PROJMEM_MCP_BIN__") {
		t.Fatal("plugin placeholders were not replaced")
	}
	// OpenCode main config must never be modified.
	cfgBytes, err := os.ReadFile(opencodeJSONPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(cfgBytes) != originalConfig {
		t.Fatalf("opencode.json changed unexpectedly: %s", cfgBytes)
	}

	// Second install is idempotent.
	res2, err := Install(opts)
	if err != nil {
		t.Fatal(err)
	}
	if res2 != res {
		t.Fatalf("second install result changed: %+v vs %+v", res2, res)
	}
	pluginBytes2, err := os.ReadFile(wantPlugin)
	if err != nil {
		t.Fatal(err)
	}
	if string(pluginBytes2) != pluginText {
		t.Fatal("plugin changed on second install")
	}
}

func TestInstalledPluginPassesNodeSyntaxCheck(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	tmp := t.TempDir()
	// Render with dummy paths and check as an ES module.
	src := filepath.Join(tmp, "projmem")
	mcp := filepath.Join(tmp, "projmem-mcp")
	writeFakeBinary(t, src, "x")
	writeFakeBinary(t, mcp, "y")
	home := filepath.Join(tmp, "home")
	configDir := filepath.Join(tmp, "config")
	res, err := Install(Options{ProjmemBin: src, MCPBin: mcp, Home: home, ConfigDir: configDir})
	if err != nil {
		t.Fatal(err)
	}
	pluginBytes, err := os.ReadFile(res.PluginPath)
	if err != nil {
		t.Fatal(err)
	}
	mjs := filepath.Join(tmp, "projmem-check.mjs")
	if err := os.WriteFile(mjs, pluginBytes, 0644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "--check", mjs)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node --check failed: %v\n%s", err, out)
	}
}
