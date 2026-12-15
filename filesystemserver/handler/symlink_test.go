package handler

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// symlinkFixture sets up a directory layout for symlink tests:
//
//	tmp/
//	  ├── allowed/
//	  │   ├── link.txt      -> external/secret.txt
//	  │   ├── dirlink       -> external/
//	  │   └── broken.txt    -> external/does_not_exist
//	  └── external/
//	      └── secret.txt
type symlinkFixture struct {
	tmp      string
	allowed  string
	external string
	secret   string
	link     string // file symlink inside allowed
	dirLink  string // directory symlink inside allowed
	broken   string // broken symlink inside allowed
}

func newSymlinkFixture(t *testing.T) symlinkFixture {
	t.Helper()

	tmp := t.TempDir()
	f := symlinkFixture{
		tmp:      tmp,
		allowed:  filepath.Join(tmp, "allowed"),
		external: filepath.Join(tmp, "external"),
	}
	f.secret = filepath.Join(f.external, "secret.txt")
	f.link = filepath.Join(f.allowed, "link.txt")
	f.dirLink = filepath.Join(f.allowed, "dirlink")
	f.broken = filepath.Join(f.allowed, "broken.txt")

	require.NoError(t, os.MkdirAll(f.allowed, 0o755))
	require.NoError(t, os.MkdirAll(f.external, 0o755))
	require.NoError(t, os.WriteFile(f.secret, []byte("external content"), 0o644))
	require.NoError(t, os.Symlink(f.secret, f.link))
	require.NoError(t, os.Symlink(f.external, f.dirLink))
	require.NoError(t, os.Symlink(filepath.Join(f.external, "does_not_exist"), f.broken))

	return f
}

func (f symlinkFixture) handler(t *testing.T) *FilesystemHandler {
	t.Helper()
	h, err := NewFilesystemHandler([]string{f.allowed})
	require.NoError(t, err)
	return h
}

// TestValidatePathSymlinks covers the terminal-like validation model:
// the requested path must be inside the allowed dirs, but symlink targets
// (deliberately placed by the user) may point outside.
func TestValidatePathSymlinks(t *testing.T) {
	f := newSymlinkFixture(t)
	h := f.handler(t)

	t.Run("file symlink to external target is resolved", func(t *testing.T) {
		resolved, err := h.validatePath(f.link)
		require.NoError(t, err)
		assert.Equal(t, f.secret, resolved)
	})

	t.Run("directory symlink is resolved", func(t *testing.T) {
		resolved, err := h.validatePath(f.dirLink)
		require.NoError(t, err)
		assert.Equal(t, f.external, resolved)
	})

	t.Run("new file via directory symlink is allowed", func(t *testing.T) {
		newFile := filepath.Join(f.dirLink, "new.txt")
		resolved, err := h.validatePath(newFile)
		require.NoError(t, err)
		assert.Equal(t, newFile, resolved)
	})

	t.Run("broken symlink is rejected", func(t *testing.T) {
		// A dangling link's target does not exist: treat it as an oversight,
		// not a deliberate grant. Writing through it could unexpectedly
		// create a file outside the allowed directories.
		_, err := h.validatePath(f.broken)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "broken symlink")
	})

	t.Run("genuinely new file in the allowed dir is still allowed", func(t *testing.T) {
		resolved, err := h.validatePath(filepath.Join(f.allowed, "brand_new.txt"))
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(f.allowed, "brand_new.txt"), resolved)
	})

	t.Run("direct access to external path is denied", func(t *testing.T) {
		_, err := h.validatePath(f.secret)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "access denied")
	})

	t.Run("traversal escape is denied", func(t *testing.T) {
		escape := filepath.Join(f.allowed, "..", "external", "secret.txt")
		_, err := h.validatePath(escape)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "access denied")
	})

	t.Run("new file with non-existent parent is rejected", func(t *testing.T) {
		_, err := h.validatePath(filepath.Join(f.allowed, "no_such_dir", "file.txt"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "parent directory does not exist")
	})
}

// TestToolOperationsViaSymlinks verifies that file operations follow
// symlinks end-to-end, like a terminal would.
func TestToolOperationsViaSymlinks(t *testing.T) {
	f := newSymlinkFixture(t)
	h := f.handler(t)
	ctx := context.Background()

	t.Run("read_file through symlink reads external content", func(t *testing.T) {
		req := mcp.CallToolRequest{}
		req.Params.Arguments = map[string]any{"path": f.link}
		result, err := h.HandleReadFile(ctx, req)
		require.NoError(t, err)
		require.False(t, result.IsError)
		require.Len(t, result.Content, 1)
		text := result.Content[0].(mcp.TextContent)
		assert.Equal(t, "external content", text.Text)
	})

	t.Run("write_file through symlink writes to external target", func(t *testing.T) {
		req := mcp.CallToolRequest{}
		req.Params.Arguments = map[string]any{"path": f.link, "content": "overwritten via link"}
		result, err := h.HandleWriteFile(ctx, req)
		require.NoError(t, err)
		require.False(t, result.IsError)

		content, err := os.ReadFile(f.secret)
		require.NoError(t, err)
		assert.Equal(t, "overwritten via link", string(content))
	})

	t.Run("delete_file through symlink removes external target", func(t *testing.T) {
		target := filepath.Join(f.external, "doomed.txt")
		link := filepath.Join(f.allowed, "doomed_link")
		require.NoError(t, os.WriteFile(target, []byte("bye"), 0o644))
		require.NoError(t, os.Symlink(target, link))

		req := mcp.CallToolRequest{}
		req.Params.Arguments = map[string]any{"path": link}
		result, err := h.HandleDeleteFile(ctx, req)
		require.NoError(t, err)
		require.False(t, result.IsError)

		_, err = os.Stat(target)
		assert.True(t, os.IsNotExist(err), "external target should be deleted")
	})

	t.Run("copy_file with symlinked source copies external content", func(t *testing.T) {
		dest := filepath.Join(f.allowed, "copy.txt")
		req := mcp.CallToolRequest{}
		req.Params.Arguments = map[string]any{"source": f.link, "destination": dest}
		result, err := h.HandleCopyFile(ctx, req)
		require.NoError(t, err)
		require.False(t, result.IsError)

		content, err := os.ReadFile(dest)
		require.NoError(t, err)
		assert.Equal(t, "overwritten via link", string(content))
	})

	t.Run("get_file_info through symlink resolves target", func(t *testing.T) {
		req := mcp.CallToolRequest{}
		req.Params.Arguments = map[string]any{"path": f.link}
		result, err := h.HandleGetFileInfo(ctx, req)
		require.NoError(t, err)
		require.False(t, result.IsError)
	})

	t.Run("read_multiple_files with a symlinked entry works", func(t *testing.T) {
		req := mcp.CallToolRequest{}
		req.Params.Arguments = map[string]any{"paths": []any{f.link}}
		result, err := h.HandleReadMultipleFiles(ctx, req)
		require.NoError(t, err)
		require.False(t, result.IsError)
	})

	t.Run("write_file through a broken symlink is rejected", func(t *testing.T) {
		req := mcp.CallToolRequest{}
		req.Params.Arguments = map[string]any{"path": f.broken, "content": "should not land anywhere"}
		result, err := h.HandleWriteFile(ctx, req)
		require.NoError(t, err)
		require.True(t, result.IsError)
		assert.Contains(t, result.Content[0].(mcp.TextContent).Text, "broken symlink")

		// the dangling target must not have been created
		_, statErr := os.Stat(filepath.Join(f.external, "does_not_exist"))
		assert.True(t, os.IsNotExist(statErr))
	})

	t.Run("operations on direct external paths are still denied", func(t *testing.T) {
		req := mcp.CallToolRequest{}
		req.Params.Arguments = map[string]any{"path": f.secret}
		result, err := h.HandleReadFile(ctx, req)
		require.NoError(t, err)
		require.True(t, result.IsError)
		assert.Contains(t, result.Content[0].(mcp.TextContent).Text, "access denied")
	})
}

// parseTree invokes HandleTree and decodes the embedded JSON tree.
func parseTree(t *testing.T, h *FilesystemHandler, args map[string]any) *FileNode {
	t.Helper()
	req := mcp.CallToolRequest{}
	req.Params.Arguments = args
	result, err := h.HandleTree(context.Background(), req)
	require.NoError(t, err)
	require.False(t, result.IsError)

	text := result.Content[0].(mcp.TextContent).Text
	jsonStart := text[strings.Index(text, "{"):]
	var tree FileNode
	require.NoError(t, json.Unmarshal([]byte(jsonStart), &tree))
	return &tree
}

func childrenByName(node *FileNode) map[string]*FileNode {
	byName := map[string]*FileNode{}
	for _, child := range node.Children {
		byName[child.Name] = child
	}
	return byName
}

// TestTreeSymlinkDisplay verifies terminal-like tree output: symlinks are
// shown as "link" entries with their target, but never expanded.
func TestTreeSymlinkDisplay(t *testing.T) {
	f := newSymlinkFixture(t)
	h := f.handler(t)

	t.Run("symlinks are shown as link entries with target", func(t *testing.T) {
		tree := parseTree(t, h, map[string]any{"path": f.allowed})
		byName := childrenByName(tree)

		fileLink, ok := byName["link.txt"]
		require.True(t, ok, "file symlink should appear in tree")
		assert.Equal(t, "link", fileLink.Type)
		assert.Equal(t, f.secret, fileLink.Target)
		assert.Nil(t, fileLink.Children, "link entries must not be expanded")

		dirLink, ok := byName["dirlink"]
		require.True(t, ok, "directory symlink should appear in tree")
		assert.Equal(t, "link", dirLink.Type)
		assert.Equal(t, f.external, dirLink.Target)
		assert.Nil(t, dirLink.Children, "directory symlink must not be traversed")
	})

	t.Run("broken symlink is shown with empty target", func(t *testing.T) {
		tree := parseTree(t, h, map[string]any{"path": f.allowed})
		broken, ok := childrenByName(tree)["broken.txt"]
		require.True(t, ok, "broken symlink should appear in tree")
		assert.Equal(t, "link", broken.Type)
		assert.Empty(t, broken.Target)
	})

	t.Run("symlink cycle is shown as link and cannot hang", func(t *testing.T) {
		require.NoError(t, os.Symlink(f.allowed, filepath.Join(f.allowed, "loop")))
		tree := parseTree(t, h, map[string]any{"path": f.allowed})
		loop, ok := childrenByName(tree)["loop"]
		require.True(t, ok)
		assert.Equal(t, "link", loop.Type)
		assert.Equal(t, f.allowed, loop.Target)
		assert.Nil(t, loop.Children)
	})

	t.Run("tree root given as symlink lists target contents", func(t *testing.T) {
		// Like `tree dirlink` in a terminal: the root symlink resolves and
		// its contents are listed.
		tree := parseTree(t, h, map[string]any{"path": f.dirLink})
		assert.Equal(t, "external", tree.Name)
		names := childrenByName(tree)
		assert.Contains(t, names, "secret.txt")
		assert.Equal(t, "file", names["secret.txt"].Type)
	})
}