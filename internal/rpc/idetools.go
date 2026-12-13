package rpc

import (
	"encoding/json"

	"github.com/p4tin/goi/internal/mcp"
)

// IDE tool names Claude Code calls (frontend/src/agent/claudeIde.ts
// implements them; TestIDEToolNamesMatchFrontend keeps the lists in sync).
// executeCode (Jupyter) is not offered.

func ideSchema(required []string, props map[string]prop) json.RawMessage {
	if props == nil {
		props = map[string]prop{}
	}
	if required == nil {
		required = []string{}
	}
	b, _ := json.Marshal(map[string]any{"type": "object", "properties": props, "required": required})
	return b
}

func ideTools() []mcp.Tool {
	file := prop{Type: "string", Description: "Absolute path of the file."}
	return []mcp.Tool{
		{Name: "openDiff", Description: "Show a proposed change to a file as a diff the user accepts, edits or rejects. Blocks until they decide.", InputSchema: ideSchema(
			[]string{"old_file_path", "new_file_path", "new_file_contents", "tab_name"},
			map[string]prop{
				"old_file_path":     {Type: "string", Description: "The file before the change."},
				"new_file_path":     {Type: "string", Description: "The file the change is for."},
				"new_file_contents": {Type: "string", Description: "Proposed contents."},
				"tab_name":          {Type: "string", Description: "Name of the diff tab."},
			})},
		{Name: "close_tab", Description: "Close a diff tab opened by openDiff.", InputSchema: ideSchema([]string{"tab_name"}, map[string]prop{"tab_name": {Type: "string", Description: "Name of the diff tab."}})},
		{Name: "closeAllDiffTabs", Description: "Close every diff tab.", InputSchema: ideSchema(nil, nil)},
		{Name: "openFile", Description: "Open a file in the editor, optionally selecting text from startText to endText.", InputSchema: ideSchema([]string{"filePath"}, map[string]prop{
			"filePath":          file,
			"preview":           {Type: "boolean", Description: "Open as a preview tab."},
			"startText":         {Type: "string", Description: "Text where the selection starts."},
			"endText":           {Type: "string", Description: "Text where the selection ends."},
			"selectToEndOfLine": {Type: "boolean", Description: "Extend the selection to the end of the line."},
			"makeFrontmost":     {Type: "boolean", Description: "Focus the file (default true)."},
		})},
		{Name: "getCurrentSelection", Description: "The active editor's selection.", InputSchema: ideSchema(nil, nil)},
		{Name: "getLatestSelection", Description: "The most recent selection in any editor.", InputSchema: ideSchema(nil, nil)},
		{Name: "getOpenEditors", Description: "The open editor tabs.", InputSchema: ideSchema(nil, nil)},
		{Name: "getWorkspaceFolders", Description: "The project folder.", InputSchema: ideSchema(nil, nil)},
		{Name: "getDiagnostics", Description: "Errors and warnings from the language server and linter, for one file or all.", InputSchema: ideSchema(nil, map[string]prop{"uri": {Type: "string", Description: "file:// URI; omit for every file."}})},
		{Name: "checkDocumentDirty", Description: "Whether an open file has unsaved changes.", InputSchema: ideSchema([]string{"filePath"}, map[string]prop{"filePath": file})},
		{Name: "saveDocument", Description: "Save an open file.", InputSchema: ideSchema([]string{"filePath"}, map[string]prop{"filePath": file})},
	}
}
