/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"go.bison9.com/agent/toolkit"
	"go.bison9.com/agent/toolspec"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/utils"
)

// ToolOutputDir is the folder in an agent's workspace, relative to it, where
// the documents its tools produced are saved when they are delivered to the
// user. The file tools read it as untrusted content: the documents come from
// the tools' external sources.
const ToolOutputDir = "files/tool-output"

// DeliverArg is the argument Agency adds to a tool that returns its output
// as a document: where that output goes for the call.
const DeliverArg = "deliver"

// toolOutputDateLayout is the date a saved document's name starts with.
const toolOutputDateLayout = "20060102"

// maxDocumentNameLen caps the file name a document is saved and sent under.
const maxDocumentNameLen = 100

var (
	// documentNameUnsafeRe matches every run of characters a document's name
	// may not have.
	documentNameUnsafeRe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
	// savedDocumentRe matches the names this file saves documents under, so
	// the sweep removes nothing else an agent put in the folder.
	savedDocumentRe = regexp.MustCompile(`^\d{8}-`)
)

// documentDelivery delivers the documents of one agent's tools.
type documentDelivery struct {
	tool      string
	workspace string
	cfg       *config.Config
	files     FileSender
	message   toolkit.Tool
	now       func() time.Time
}

// WithDocumentDelivery returns def with document delivery when def declares
// that it returns its output as a document (toolspec.ToolDefinition.Document),
// and def unchanged otherwise. The tool gains the optional argument
// "deliver":
//
//   - "return": the output goes to the model, as without this wrapper.
//   - "show": the document's text is sent to the chat the turn answers.
//   - "file": the document is sent to that chat as a file.
//
// The default is the tool's own (DocumentOutput.Deliver), else "return". For
// "show" and "file" a copy is saved in the agent's workspace under
// ToolOutputDir and the model is told only what happened and where the copy
// is. When the document cannot be delivered (no chat a person reads, a chat
// that takes no files, a failed send) the model gets the output instead,
// with the reason, so nothing is lost.
//
// A tool that already has an argument called "deliver" keeps it and gets no
// delivery; its documents are dropped.
func WithDocumentDelivery(def toolspec.ToolDefinition, d ToolDeps) toolspec.ToolDefinition {
	if def.Document == nil || def.Handler == nil {
		return def
	}
	orig := def.Handler
	if hasParameter(def, DeliverArg) {
		logger.WarnCF("tool", "Tool has its own \"deliver\" argument; document delivery is off for it",
			map[string]any{"tool": def.Name})
		def.Document = nil
		def.Handler = func(call *toolspec.ToolCall) (*toolspec.Result, error) {
			res, err := orig(call)
			return withoutDocuments(res), err
		}
		return def
	}

	fallback := def.Document.Deliver
	if !toolspec.ValidDelivery(fallback) {
		fallback = toolspec.DeliverReturn
	}
	dd := &documentDelivery{
		tool:      def.Name,
		workspace: d.Workspace,
		cfg:       d.Cfg,
		files:     d.Files,
		message:   d.MessageTool,
		now:       time.Now,
	}
	addDeliverParameter(&def, fallback)
	def.Handler = func(call *toolspec.ToolCall) (*toolspec.Result, error) {
		return dd.handle(call, orig, fallback)
	}
	return def
}

// hasParameter reports whether def already takes an argument called name.
func hasParameter(def toolspec.ToolDefinition, name string) bool {
	for _, p := range def.Parameters {
		if p.Name == name {
			return true
		}
	}
	if props, ok := def.RawSchema["properties"].(map[string]any); ok {
		_, has := props[name]
		return has
	}
	return false
}

// addDeliverParameter adds the "deliver" argument to def's parameters and,
// when def carries one, to a copy of its raw schema.
func addDeliverParameter(def *toolspec.ToolDefinition, fallback string) {
	desc := `Where the result goes. "return": to you. "show": straight to the user as a chat message. ` +
		`"file": straight to the user as a file. With "show" or "file" you are told only that it was ` +
		`delivered and where a copy is saved, so use them when the user wants the result itself.`
	values := []any{toolspec.DeliverReturn, toolspec.DeliverShow, toolspec.DeliverFile}

	params := make([]toolspec.Parameter, len(def.Parameters), len(def.Parameters)+1)
	copy(params, def.Parameters)
	params = append(params, toolspec.Parameter{
		Name:        DeliverArg,
		Description: desc,
		Type:        "string",
		Enum:        values,
		Default:     fallback,
	})
	def.Parameters = params

	if def.RawSchema == nil {
		return
	}
	schema := maps.Clone(def.RawSchema)
	props := map[string]any{}
	if own, ok := schema["properties"].(map[string]any); ok {
		maps.Copy(props, own)
	}
	props[DeliverArg] = map[string]any{
		"type":        "string",
		"description": desc,
		"enum":        values,
		"default":     fallback,
	}
	schema["properties"] = props
	def.RawSchema = schema
}

// withoutDocuments returns res without its documents.
func withoutDocuments(res *toolspec.Result) *toolspec.Result {
	if res == nil || len(res.Documents) == 0 {
		return res
	}
	cp := *res
	cp.Documents = nil
	return &cp
}

// handle runs one call: it takes the "deliver" argument off the call, runs
// the tool, and delivers the document it returned.
func (dd *documentDelivery) handle(call *toolspec.ToolCall, orig toolspec.ToolHandler, fallback string) (*toolspec.Result, error) {
	mode := fallback
	if raw, present := call.Args[DeliverArg]; present && raw != nil {
		s, ok := raw.(string)
		if !ok || !toolspec.ValidDelivery(s) {
			text := fmt.Sprintf(`"deliver" must be %q, %q or %q.`,
				toolspec.DeliverReturn, toolspec.DeliverShow, toolspec.DeliverFile)
			return &toolspec.Result{ForLLM: text, IsError: true, Err: toolkit.Refusal(errors.New(text))}, nil
		}
		mode = s
	}
	inner := *call
	inner.Args = maps.Clone(call.Args)
	delete(inner.Args, DeliverArg)

	res, err := orig(&inner)
	if err != nil || res == nil || res.IsError || mode == toolspec.DeliverReturn {
		return withoutDocuments(res), err
	}
	if len(res.Documents) == 0 {
		// The tool had nothing to deliver (it wrote no output): the model
		// gets what there is and is told why nothing reached the user.
		return dd.undelivered(res, "Nothing was delivered to the user: the tool produced no document.", ""), nil
	}
	ctx := call.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return dd.deliver(ctx, mode, res), nil
}

// deliver sends res's first document to the turn's chat as mode asks and
// returns what the model is told.
func (dd *documentDelivery) deliver(ctx context.Context, mode string, res *toolspec.Result) *toolspec.Result {
	doc := res.Documents[0]
	name := documentFileName(doc.Name)

	dest, problem := TurnChat(ctx)
	if reason := chatProblemText(problem); reason != "" {
		dd.log(mode, "not delivered: "+reason, "")
		return dd.undelivered(res, "Not delivered to the user: "+reason, "")
	}

	saved, saveErr := dd.save(name, doc.Data)
	if saveErr != nil {
		logger.WarnCF("tool", "Tool output not saved", map[string]any{"tool": dd.tool, "error": saveErr.Error()})
	}

	var outcome, failure string
	if mode == toolspec.DeliverShow {
		outcome, failure = dd.show(ctx, doc)
	} else {
		outcome, failure = dd.sendFile(ctx, dest, name, doc)
	}
	if failure != "" {
		dd.log(mode, "not delivered: "+failure, saved)
		return dd.undelivered(res, "Not delivered to the user: "+failure, saved)
	}
	dd.log(mode, outcome, saved)

	text := outcome + savedNote(saved) + " The user has the result: do not repeat it."
	return &toolspec.Result{ForLLM: text, Silent: true}
}

// show sends doc's text to the turn's chat through msg_send's own path, so
// the same rules and delivery reports apply.
func (dd *documentDelivery) show(ctx context.Context, doc toolspec.Document) (outcome, failure string) {
	if dd.message == nil {
		return "", "messages can't be sent from here."
	}
	if !utf8.Valid(doc.Data) || bytes.IndexByte(doc.Data, 0) >= 0 {
		return "", "the result is not text, so it can't be shown as a message."
	}
	text := strings.TrimSpace(string(doc.Data))
	if text == "" {
		return "", "the result is empty."
	}
	sent := dd.message.Execute(ctx, map[string]any{"content": text})
	if sent == nil {
		return "", "the message could not be sent."
	}
	if sent.IsError {
		return "", sent.ForLLM
	}
	return "The result was sent to the user as a chat message (" + strings.TrimSuffix(sent.ForLLM, ".") + ").", ""
}

// sendFile sends doc to dest as a file called name.
func (dd *documentDelivery) sendFile(ctx context.Context, dest ReplyChat, name string, doc toolspec.Document) (outcome, failure string) {
	if dd.files == nil {
		return "", "files can't be sent from here."
	}
	maxSize := int64(config.DefaultMaxMediaSize)
	if dd.cfg != nil {
		maxSize = int64(dd.cfg.Agents.Defaults.GetMaxMediaSize())
	}
	if int64(len(doc.Data)) > maxSize {
		return "", "the file is too large to send."
	}
	results, err := dd.files.SendFiles(ctx, dest.Channel, dest.ChatID,
		[]OutgoingFile{{File: bytes.NewReader(doc.Data), Filename: name, MaxSize: maxSize}})
	switch {
	case errors.Is(err, ErrNoFileSupport):
		return "", "this chat can't receive files."
	case err != nil:
		return "", fmt.Sprintf("the file could not be sent (%v).", err)
	case len(results) != 1:
		return "", "the file could not be sent (no delivery report)."
	case results[0] == nil:
		return "The result was sent to the user as the file " + name + ".", ""
	case errors.Is(results[0], ErrDeliveryUnconfirmed):
		return "The result is being sent to the user as the file " + name + " (not confirmed yet).", ""
	default:
		return "", fmt.Sprintf("the file could not be sent (%v).", results[0])
	}
}

// undelivered is the result for a document that did not reach the user: the
// reason, where a copy is if one was saved, and the tool's own output, so
// the model can still answer.
func (dd *documentDelivery) undelivered(res *toolspec.Result, reason, saved string) *toolspec.Result {
	cp := *res
	cp.Documents = nil
	cp.ForLLM = reason + savedNote(saved) + " The tool's output follows.\n\n" + res.ForLLM
	return &cp
}

// savedNote says where a document was saved; "" when it was not.
func savedNote(saved string) string {
	if saved == "" {
		return ""
	}
	return " A copy is saved as " + saved + "."
}

// chatProblemText says why the turn's chat can take no delivery; "" when it
// can.
func chatProblemText(p ChatProblem) string {
	switch p {
	case ChatOK:
		return ""
	case ChatNone:
		return "there is no chat to send it to."
	case ChatAmbiguous:
		return "this agent is answering more than one conversation."
	case ChatAgent:
		return "your reply goes to another agent, not to a person."
	default:
		return "this chat can't receive it."
	}
}

// documentFileName makes a tool's suggested name safe to save and send: a
// plain file name of letters, digits, ".", "_" and "-".
func documentFileName(suggested string) string {
	name := strings.ReplaceAll(suggested, `\`, "/")
	name = path.Base(name)
	name = documentNameUnsafeRe.ReplaceAllString(name, "-")
	name = strings.TrimLeft(name, ".-")
	if len(name) > maxDocumentNameLen {
		ext := path.Ext(name)
		if len(ext) > 16 {
			ext = ""
		}
		name = name[:maxDocumentNameLen-len(ext)] + ext
	}
	if name == "" {
		return "output.txt"
	}
	return name
}

// save writes data in the workspace as ToolOutputDir/<yyyymmdd>-<name>,
// replacing a document of that name saved earlier the same day, and removes
// saved documents older than the retention. It returns the workspace path.
// Everything goes through an os.Root on the workspace, so a link an agent
// put in the folder cannot take a write outside it.
func (dd *documentDelivery) save(name string, data []byte) (string, error) {
	if dd.workspace == "" {
		return "", errors.New("the agent has no workspace")
	}
	modes := config.Modes{Dir: config.DefaultDirMode, File: config.DefaultFileMode}
	if dd.cfg != nil {
		modes = dd.cfg.AgentModes(filepath.Join(dd.workspace, filepath.FromSlash(ToolOutputDir)))
	}
	root, err := os.OpenRoot(dd.workspace)
	if err != nil {
		return "", err
	}
	defer utils.CloseQuietly(root)

	dir := filepath.FromSlash(ToolOutputDir)
	if mkErr := root.MkdirAll(dir, modes.Dir); mkErr != nil {
		return "", mkErr
	}
	now := dd.now()
	dd.sweep(root, dir, now)

	rel := ToolOutputDir + "/" + now.Format(toolOutputDateLayout) + "-" + name
	f, err := root.OpenFile(filepath.FromSlash(rel), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, modes.File)
	if err != nil {
		return "", err
	}
	_, werr := f.Write(data)
	// The mode is set exactly: OpenFile's is cut by the umask, and an
	// existing file keeps its own.
	cherr := f.Chmod(modes.File)
	cerr := f.Close()
	if writeErr := errors.Join(werr, cherr, cerr); writeErr != nil {
		return "", writeErr
	}
	return rel, nil
}

// sweep removes the saved documents in dir last written before the
// retention began. Best-effort: a failure leaves the file for the next save.
func (dd *documentDelivery) sweep(root *os.Root, dir string, now time.Time) {
	days := config.DefaultToolOutputRetentionDays
	if dd.cfg != nil {
		days = dd.cfg.Agents.Defaults.GetToolOutputRetentionDays()
	}
	if days <= 0 {
		return // kept until removed by hand
	}
	cutoff := now.AddDate(0, 0, -days)
	entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(dir))
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !savedDocumentRe.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		if err := root.Remove(filepath.Join(dir, e.Name())); err != nil {
			logger.WarnCF("tool", "Old tool output not removed",
				map[string]any{"file": ToolOutputDir + "/" + e.Name(), "error": err.Error()})
		}
	}
}

// log records what became of one delivery.
func (dd *documentDelivery) log(mode, outcome, saved string) {
	fields := map[string]any{"tool": dd.tool, "deliver": mode, "outcome": outcome}
	if saved != "" {
		fields["path"] = saved
	}
	logger.InfoCF("tool", "Tool output delivery", fields)
}
