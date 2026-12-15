package handler

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAllowedDirIsSymlink covers the case where the allowed directory itself
// is a symlink. Both the literal (symlink) path and the resolved real path
// must work, including paths derived from resolved roots (search traversal,
// resource URIs embedded in tool results).
func TestAllowedDirIsSymlink(t *testing.T) {
	tmp := t.TempDir()
	real := filepath.Join(tmp, "real")
	link := filepath.Join(tmp, "link") // symlink -> real

	require.NoError(t, os.MkdirAll(real, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(real, "file.txt"), []byte("hello"), 0o644))
	require.NoError(t, os.Symlink(real, link))

	h, err := NewFilesystemHandler([]string{link})
	require.NoError(t, err)

	ctx := context.Background()

	t.Run("basic operations via the symlink path", func(t *testing.T) {
		req := mcp.CallToolRequest{}
		req.Params.Arguments = map[string]any{"path": link}
		result, err := h.HandleListDirectory(ctx, req)
		require.NoError(t, err)
		require.False(t, result.IsError)
		assert.Contains(t, result.Content[0].(mcp.TextContent).Text, "file.txt")
	})

	t.Run("read_file via the symlink path", func(t *testing.T) {
		req := mcp.CallToolRequest{}
		req.Params.Arguments = map[string]any{"path": filepath.Join(link, "file.txt")}
		result, err := h.HandleReadFile(ctx, req)
		require.NoError(t, err)
		require.False(t, result.IsError)
		assert.Equal(t, "hello", result.Content[0].(mcp.TextContent).Text)
	})

	t.Run("write_file via the symlink path writes the real file", func(t *testing.T) {
		req := mcp.CallToolRequest{}
		req.Params.Arguments = map[string]any{
			"path":    filepath.Join(link, "new.txt"),
			"content": "via link",
		}
		result, err := h.HandleWriteFile(ctx, req)
		require.NoError(t, err)
		require.False(t, result.IsError)

		content, err := os.ReadFile(filepath.Join(real, "new.txt"))
		require.NoError(t, err)
		assert.Equal(t, "via link", string(content))
	})

	t.Run("search_files finds files under a symlinked allowed dir", func(t *testing.T) {
		// Regression: walking starts at the resolved real path; per-entry
		// re-validation used to reject every result, yielding "No files found".
		req := mcp.CallToolRequest{}
		req.Params.Arguments = map[string]any{"path": link, "pattern": "file.txt"}
		result, err := h.HandleSearchFiles(ctx, req)
		require.NoError(t, err)
		require.False(t, result.IsError)
		text := result.Content[0].(mcp.TextContent).Text
		assert.Contains(t, text, "Found 1 results")
		assert.Contains(t, text, "file.txt")
	})

	t.Run("search_within_files finds content under a symlinked allowed dir", func(t *testing.T) {
		req := mcp.CallToolRequest{}
		req.Params.Arguments = map[string]any{"path": link, "substring": "hello"}
		result, err := h.HandleSearchWithinFiles(ctx, req)
		require.NoError(t, err)
		require.False(t, result.IsError)
		text := result.Content[0].(mcp.TextContent).Text
		assert.Contains(t, text, "Found 1 occurrences")
	})

	t.Run("resource read via the resolved real path", func(t *testing.T) {
		// Regression: resource URIs embedded in tool results use the resolved
		// path; reading them used to be denied when the allowed dir was a symlink.
		resReq := mcp.ReadResourceRequest{}
		resReq.Params.URI = "file://" + filepath.Join(real, "file.txt")
		contents, err := h.HandleReadResource(ctx, resReq)
		require.NoError(t, err)
		require.Len(t, contents, 1)
		text := contents[0].(mcp.TextResourceContents)
		assert.Equal(t, "hello", text.Text)
	})

	t.Run("unrelated directories remain denied", func(t *testing.T) {
		unrelated := filepath.Join(tmp, "unrelated")
		require.NoError(t, os.MkdirAll(unrelated, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(unrelated, "x.txt"), []byte("x"), 0o644))

		_, err := h.validatePath(filepath.Join(unrelated, "x.txt"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "access denied")
	})
}