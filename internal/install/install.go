package install

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"projmem/internal/projmem"
	opencodeplugin "projmem/plugin/opencode"
)

type Options struct {
	ProjmemBin string
	MCPBin     string
	Home       string
	ConfigDir  string
}

type Result struct {
	ProjmemBin string `json:"projmem_bin"`
	MCPBin     string `json:"mcp_bin"`
	PluginPath string `json:"plugin_path"`
}

func OpenCodeConfigDir() string {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "opencode")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.Getenv("HOME")
	}
	return filepath.Join(home, ".config", "opencode")
}

func copyBinaryAtomic(src, dst string) error {
	srcAbs, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	dstAbs, err := filepath.Abs(dst)
	if err != nil {
		return err
	}
	if srcAbs == dstAbs {
		return os.Chmod(dstAbs, 0755)
	}
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open binary %s: %w", src, err)
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("binary path is a directory: %s", src)
	}
	dir := filepath.Dir(dstAbs)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-bin-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}()
	if _, err := io.Copy(tmp, in); err != nil {
		return err
	}
	if err := tmp.Chmod(0755); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, dstAbs)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-plugin-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}()
	if err := tmp.Chmod(perm); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// Install copies projmem/projmem-mcp binaries into the projmem home and
// installs the OpenCode plugin into the OpenCode global plugins directory.
// It does not edit OpenCode's main configuration or user instruction files.
func Install(opts Options) (Result, error) {
	if opts.Home == "" {
		opts.Home = projmem.Home()
	}
	if opts.ConfigDir == "" {
		opts.ConfigDir = OpenCodeConfigDir()
	}
	if opts.ProjmemBin == "" {
		exe, err := os.Executable()
		if err != nil {
			return Result{}, err
		}
		opts.ProjmemBin = exe
	}
	if opts.MCPBin == "" {
		opts.MCPBin = filepath.Join(filepath.Dir(opts.ProjmemBin), "projmem-mcp")
	}
	if opts.ProjmemBin == "" || opts.MCPBin == "" {
		return Result{}, errors.New("binary paths are required")
	}
	store := projmem.NewStore(opts.Home)
	if err := store.EnsureRoot(); err != nil {
		return Result{}, err
	}
	if err := os.MkdirAll(store.BinDir(), 0700); err != nil {
		return Result{}, err
	}
	destProjmem := filepath.Join(store.BinDir(), "projmem")
	destMCP := filepath.Join(store.BinDir(), "projmem-mcp")
	if err := copyBinaryAtomic(opts.ProjmemBin, destProjmem); err != nil {
		return Result{}, fmt.Errorf("install projmem binary: %w", err)
	}
	if err := copyBinaryAtomic(opts.MCPBin, destMCP); err != nil {
		return Result{}, fmt.Errorf("install projmem-mcp binary: %w", err)
	}
	pluginSource, err := opencodeplugin.Render(destProjmem, destMCP)
	if err != nil {
		return Result{}, err
	}
	pluginPath := filepath.Join(opts.ConfigDir, "plugins", "projmem.js")
	if err := writeFileAtomic(pluginPath, pluginSource, 0644); err != nil {
		return Result{}, fmt.Errorf("write OpenCode plugin: %w", err)
	}
	return Result{
		ProjmemBin: destProjmem,
		MCPBin:     destMCP,
		PluginPath: pluginPath,
	}, nil
}
