/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package msg

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.bison9.com/agent/toolkit"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/tools"
	"go.bison9.com/agency/utils"
)

// MaxSendFiles is the most files one msg_send_file call sends.
const MaxSendFiles = 10

// FileReader is the agent's file-reading permission, as the file tools apply
// it (tools/files.Reader).
type FileReader interface {
	// Resolve returns the absolute host path of a path the agent may read.
	Resolve(ref string) (string, error)
	// Allowed reports whether the agent may read an absolute host path.
	Allowed(abs string) error
	// Open opens a path the agent may read through the same sandbox that
	// checks it, without waiting on a FIFO or device.
	Open(path string) (*os.File, error)
}

// SendFileTool sends files the agent may read to the chat its turn answers:
// where the turn's final reply goes.
type SendFileTool struct {
	reader      FileReader
	canRead     bool
	maxFileSize int
	sender      tools.FileSender
}

// NewSendFileTool returns the msg_send_file tool reading through reader and
// sending through sender. canRead says whether the agent has a file-reading
// tool: without one it may send nothing. A maxFileSize of 0 or less is the
// default media size limit.
func NewSendFileTool(reader FileReader, canRead bool, maxFileSize int, sender tools.FileSender) *SendFileTool {
	if maxFileSize <= 0 {
		maxFileSize = config.DefaultMaxMediaSize
	}
	return &SendFileTool{reader: reader, canRead: canRead, maxFileSize: maxFileSize, sender: sender}
}

// ReadTools are the file tools whose grant lets an agent send files.
var ReadTools = []string{"file_read_lines", "file_read_bytes"}

// CanReadFiles reports whether agent has one of ReadTools.
func CanReadFiles(agent *config.AgentConfig) bool {
	return slices.ContainsFunc(ReadTools, agent.IsToolAllowed)
}

func (t *SendFileTool) Name() string { return "msg_send_file" }

func (t *SendFileTool) Description() string {
	return "Send files to the chat you are answering. You can only send files you're allowed to read with the file tools."
}

func (t *SendFileTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"files": map[string]any{
				"type":        "array",
				"description": fmt.Sprintf("The files to send, in order (1 to %d).", MaxSendFiles),
				"minItems":    1,
				"maxItems":    MaxSendFiles,
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path": map[string]any{
							"type":        "string",
							"description": "Path of the file, as the file tools take it.",
						},
						"filename": map[string]any{
							"type":        "string",
							"description": "Name the chat shows. Defaults to the file's own name.",
						},
					},
					"required":             []string{"path"},
					"additionalProperties": false,
				},
			},
		},
		"required":             []string{"files"},
		"additionalProperties": false,
	}
}

// fileRequest is one entry of the files argument.
type fileRequest struct {
	path     string
	filename string
}

func (t *SendFileTool) Execute(ctx context.Context, args map[string]any) *toolkit.Result {
	requests, problem := parseFileRequests(args)
	if problem != "" {
		return refused(problem)
	}

	dest, chat := tools.TurnChat(ctx)
	switch {
	case chat == tools.ChatNone:
		return refused("There is no chat to send files to.")
	case chat == tools.ChatAmbiguous:
		return refused("Files can't be sent now: this agent is answering more than one conversation.")
	case chat == tools.ChatAgent:
		return refused("Files can't be sent to another agent.")
	case chat == tools.ChatInternal:
		return refused("This chat can't receive files.")
	case !t.canRead:
		return refused("You can only send files you're allowed to read.")
	case t.sender == nil || t.reader == nil:
		return toolkit.ErrorResult("Sending files is not available.")
	}

	files := make([]tools.OutgoingFile, 0, len(requests))
	opened := make([]*os.File, 0, len(requests))
	defer func() {
		for _, f := range opened {
			utils.CloseQuietly(f)
		}
	}()
	for _, req := range requests {
		f, out, problem := t.openFile(req)
		if problem != "" {
			return refused(problem + " Nothing was sent.")
		}
		opened = append(opened, f)
		files = append(files, out)
	}

	results, err := t.sender.SendFiles(ctx, dest.Channel, dest.ChatID, files)
	switch {
	case errors.Is(err, tools.ErrNoFileSupport):
		return refused("This chat can't receive files.")
	case err != nil:
		return toolkit.ErrorResult(fmt.Sprintf("The files could not be sent: %v.", err)).WithError(err)
	}
	return sendReport(files, results)
}

// parseFileRequests reads the files argument; problem is the refusal when it
// is missing or malformed.
func parseFileRequests(args map[string]any) (requests []fileRequest, problem string) {
	if _, ok := args["path"]; ok {
		return nil, `"path" is no longer accepted: pass "files", a list of {"path", "filename"}.`
	}
	raw, ok := args["files"].([]any)
	if !ok || len(raw) == 0 {
		return nil, `"files" is required: a list of {"path", "filename"}.`
	}
	if len(raw) > MaxSendFiles {
		return nil, fmt.Sprintf("At most %d files can be sent at once.", MaxSendFiles)
	}
	for i, item := range raw {
		entry, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Sprintf(`files[%d] must be an object with "path".`, i)
		}
		for key := range entry {
			if key != "path" && key != "filename" {
				return nil, fmt.Sprintf(`files[%d] has an unknown field %q.`, i, key)
			}
		}
		path, ok := entry["path"].(string)
		if !ok || strings.TrimSpace(path) == "" {
			return nil, fmt.Sprintf(`files[%d] needs a "path".`, i)
		}
		filename, ok := entry["filename"].(string)
		if _, present := entry["filename"]; present && !ok {
			return nil, fmt.Sprintf(`files[%d].filename must be a string.`, i)
		}
		filename = strings.TrimSpace(filename)
		if filename != "" && (strings.ContainsAny(filename, `/\`) || filename == "." || filename == "..") {
			return nil, fmt.Sprintf("files[%d].filename must be a plain file name, not a path.", i)
		}
		requests = append(requests, fileRequest{path: path, filename: filename})
	}
	return requests, ""
}

// openFile applies the agent's file-reading permission to req and opens the
// file once (OpenReadable); problem names the path when the file may not be
// sent.
func (t *SendFileTool) openFile(req fileRequest) (*os.File, tools.OutgoingFile, string) {
	f, abs, problem := OpenReadable(t.reader, req.path, int64(t.maxFileSize), "send")
	if problem != "" {
		return nil, tools.OutgoingFile{}, problem
	}
	filename := req.filename
	if filename == "" {
		filename = filepath.Base(abs)
	}
	return f, tools.OutgoingFile{File: f, Filename: filename, MaxSize: int64(t.maxFileSize)}, ""
}

// OpenReadable applies the agent's file-reading permission to path, exactly
// as the file tools do, to the path and to the file it finally names (a
// symbolic link's target), then opens that file once through the agent's
// sandbox (reader.Open: a link swapped in cannot lead outside the workspace
// or allowed folder), without blocking, and checks the open file: it must be
// the file checked, a regular file, and within maxSize bytes. What the caller
// uses is read from this descriptor, so the path cannot be swapped after the
// check.
// problem is the refusal, naming the path, with verb saying what was
// attempted ("Can't send …"); the caller closes the file.
func OpenReadable(reader FileReader, path string, maxSize int64, verb string) (f *os.File, abs string, problem string) {
	cannotRead := fmt.Sprintf("Can't %s %q: you can't read it, or it does not exist.", verb, path)
	if reader == nil {
		return nil, "", cannotRead
	}
	abs, err := reader.Resolve(path)
	if err != nil {
		return nil, "", cannotRead
	}
	target, err := filepath.EvalSymlinks(abs)
	if err != nil || reader.Allowed(target) != nil {
		return nil, "", cannotRead
	}
	checked, err := os.Lstat(target)
	if err != nil {
		return nil, "", cannotRead
	}
	if checked.IsDir() {
		return nil, "", fmt.Sprintf("Can't %s %q: it is a folder.", verb, path)
	}
	if !checked.Mode().IsRegular() {
		return nil, "", fmt.Sprintf("Can't %s %q: it is not a regular file.", verb, path)
	}
	f, err = reader.Open(target)
	if err != nil {
		return nil, "", cannotRead
	}
	info, err := f.Stat()
	switch {
	case err != nil || !os.SameFile(checked, info):
		problem = fmt.Sprintf("Can't %s %q: it changed while it was being checked.", verb, path)
	case !info.Mode().IsRegular():
		problem = fmt.Sprintf("Can't %s %q: it is not a regular file.", verb, path)
	case info.Size() > maxSize:
		problem = fmt.Sprintf("Can't %s %q: it is %d bytes, more than the limit of %d bytes.",
			verb, path, info.Size(), maxSize)
	}
	if problem != "" {
		utils.CloseQuietly(f)
		return nil, "", problem
	}
	return f, abs, ""
}

// sendReport is the result of a send: every file sent, or each file's
// outcome. It is an error when any file was not sent.
func sendReport(files []tools.OutgoingFile, results []error) *toolkit.Result {
	var b strings.Builder
	failed, pending := false, false
	for i, f := range files {
		var err error
		if i < len(results) {
			err = results[i]
		}
		switch {
		case err == nil:
			fmt.Fprintf(&b, "%s: sent\n", f.Filename)
		case errors.Is(err, tools.ErrDeliveryUnconfirmed):
			pending = true
			fmt.Fprintf(&b, "%s: %v\n", f.Filename, err)
		default:
			failed = true
			fmt.Fprintf(&b, "%s: not sent: %v\n", f.Filename, err)
		}
	}
	text := strings.TrimSuffix(b.String(), "\n")
	if !failed && !pending {
		return toolkit.NewResult("Sent to the chat:\n" + text)
	}
	if failed {
		return toolkit.ErrorResult(text)
	}
	return toolkit.NewResult(text)
}
