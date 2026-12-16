/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package tools

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.bison9.com/agent/toolkit"
	"go.bison9.com/agent/toolspec"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/constants"
)

// docSender records the files it is asked to send.
type docSender struct {
	calls   int
	channel string
	chatID  string
	name    string
	data    string
	results []error
	err     error
}

func (s *docSender) SendFiles(_ context.Context, channel, chatID string, files []OutgoingFile) ([]error, error) {
	s.calls++
	s.channel, s.chatID = channel, chatID
	if s.err != nil {
		return nil, s.err
	}
	for _, f := range files {
		b, err := io.ReadAll(f.File)
		if err != nil {
			return nil, err
		}
		s.name, s.data = f.Filename, string(b)
	}
	if s.results != nil {
		return s.results, nil
	}
	return make([]error, len(files)), nil
}

// docMessenger stands in for msg_send.
type docMessenger struct {
	calls   int
	content string
	fail    string
}

func (m *docMessenger) Name() string               { return "msg_send" }
func (m *docMessenger) Description() string        { return "" }
func (m *docMessenger) Parameters() map[string]any { return nil }
func (m *docMessenger) Execute(_ context.Context, args map[string]any) *toolkit.Result {
	m.calls++
	if content, ok := args["content"].(string); ok {
		m.content = content
	}
	if m.fail != "" {
		return &toolkit.Result{ForLLM: m.fail, IsError: true}
	}
	return &toolkit.Result{ForLLM: "Message delivered to telegram:42.", Silent: true}
}

const docReport = "# Forecast\n\n| Day | High |\n|---|---|\n| Mon | 3 |\n"

// docFixture is a document tool wrapped for delivery, with what it sends
// through.
type docFixture struct {
	def       toolspec.ToolDefinition
	sender    *docSender
	messenger *docMessenger
	workspace string
	innerArgs map[string]any
	innerRuns int
	result    *toolspec.Result
	resultErr error
}

func newDocFixture(t *testing.T, deliver string, cfg *config.Config) *docFixture {
	t.Helper()
	f := &docFixture{sender: &docSender{}, messenger: &docMessenger{}, workspace: t.TempDir()}
	f.result = &toolspec.Result{
		ForLLM:    "Exit Code: 0\n--- stdout ---\n" + docReport,
		Documents: []toolspec.Document{{Name: "weather-toronto.md", MIMEType: "text/markdown", Data: []byte(docReport)}},
	}
	def := toolspec.ToolDefinition{
		Name:       "weather_weather",
		Parameters: []toolspec.Parameter{{Name: "location", Type: "string", Required: true}},
		RawSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"location": map[string]any{"type": "string"}},
			"required":   []string{"location"},
		},
		Document: &toolspec.DocumentOutput{Deliver: deliver},
		Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
			f.innerRuns++
			f.innerArgs = call.Args
			return f.result, f.resultErr
		},
	}
	f.def = WithDocumentDelivery(def, ToolDeps{Cfg: cfg, Workspace: f.workspace, Files: f.sender, MessageTool: f.messenger})
	return f
}

// schemaProp returns the property name of def's schema, or nil.
func schemaProp(def toolspec.ToolDefinition, name string) map[string]any {
	props, ok := def.Schema()["properties"].(map[string]any)
	if !ok {
		return nil
	}
	prop, ok := props[name].(map[string]any)
	if !ok {
		return nil
	}
	return prop
}

func chatCtx() context.Context {
	return WithReplyChat(context.Background(), ReplyChat{Channel: "telegram", ChatID: "42"})
}

func (f *docFixture) call(t *testing.T, ctx context.Context, args map[string]any) *toolspec.Result {
	t.Helper()
	res, err := f.def.Handler(&toolspec.ToolCall{Ctx: ctx, Args: args})
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if res == nil {
		t.Fatal("handler returned no result")
	}
	if len(res.Documents) != 0 {
		t.Errorf("the result still carries documents: %+v", res.Documents)
	}
	return res
}

// savedFiles lists the names in the workspace's tool-output folder.
func (f *docFixture) savedFiles(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.workspace, filepath.FromSlash(ToolOutputDir)))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func todayName(name string) string {
	return time.Now().Format(toolOutputDateLayout) + "-" + name
}

func TestWithDocumentDelivery_OnlyForDocumentTools(t *testing.T) {
	plain := toolspec.ToolDefinition{
		Name:    "plain",
		Handler: func(*toolspec.ToolCall) (*toolspec.Result, error) { return &toolspec.Result{ForLLM: "x"}, nil },
	}
	got := WithDocumentDelivery(plain, ToolDeps{})
	if hasParameter(got, DeliverArg) {
		t.Error("a tool that declares no document got a deliver argument")
	}
}

func TestWithDocumentDelivery_AddsTheArgument(t *testing.T) {
	f := newDocFixture(t, toolspec.DeliverFile, nil)

	var param *toolspec.Parameter
	for i := range f.def.Parameters {
		if f.def.Parameters[i].Name == DeliverArg {
			param = &f.def.Parameters[i]
		}
	}
	if param == nil {
		t.Fatal("no deliver parameter")
	}
	if param.Required || param.Default != toolspec.DeliverFile || len(param.Enum) != 3 {
		t.Errorf("deliver parameter = %+v", *param)
	}

	prop := schemaProp(f.def, DeliverArg)
	if prop == nil || prop["default"] != toolspec.DeliverFile || prop["type"] != "string" {
		t.Errorf("schema deliver property = %+v", prop)
	}
	if schemaProp(f.def, "location") == nil {
		t.Error("the tool's own property is gone from the schema")
	}
	if req, ok := f.def.Schema()["required"].([]string); !ok || len(req) != 1 || req[0] != "location" {
		t.Errorf("required = %v, want the tool's own only", f.def.Schema()["required"])
	}

	// No declared default means "return".
	g := newDocFixture(t, "", nil)
	if d := schemaProp(g.def, DeliverArg); d == nil || d["default"] != toolspec.DeliverReturn {
		t.Errorf("default without a declaration = %v", d)
	}
}

func TestWithDocumentDelivery_LeavesTheToolsSchemaAlone(t *testing.T) {
	props := map[string]any{"a": map[string]any{"type": "string"}}
	schema := map[string]any{"type": "object", "properties": props}
	def := toolspec.ToolDefinition{
		Name: "t", RawSchema: schema, Document: &toolspec.DocumentOutput{},
		Handler: func(*toolspec.ToolCall) (*toolspec.Result, error) { return &toolspec.Result{}, nil },
	}
	WithDocumentDelivery(def, ToolDeps{})
	if _, leaked := props[DeliverArg]; leaked {
		t.Error("the caller's schema map was changed")
	}
}

func TestWithDocumentDelivery_ToolWithItsOwnDeliverArgument(t *testing.T) {
	var gotArgs map[string]any
	def := toolspec.ToolDefinition{
		Name:       "courier",
		Parameters: []toolspec.Parameter{{Name: DeliverArg, Type: "string"}},
		Document:   &toolspec.DocumentOutput{Deliver: toolspec.DeliverFile},
		Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
			gotArgs = call.Args
			return &toolspec.Result{ForLLM: "ok", Documents: []toolspec.Document{{Name: "a.md", Data: []byte("x")}}}, nil
		},
	}
	sender := &docSender{}
	got := WithDocumentDelivery(def, ToolDeps{Files: sender, Workspace: t.TempDir()})
	if got.Document != nil || len(got.Parameters) != 1 {
		t.Fatalf("definition changed: Document=%v params=%d", got.Document, len(got.Parameters))
	}
	res, err := got.Handler(&toolspec.ToolCall{Ctx: chatCtx(), Args: map[string]any{DeliverArg: "tomorrow"}})
	if err != nil || res.ForLLM != "ok" || len(res.Documents) != 0 {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if gotArgs[DeliverArg] != "tomorrow" {
		t.Errorf("the tool's own deliver argument was not passed through: %v", gotArgs)
	}
	if sender.calls != 0 {
		t.Error("a file was sent")
	}
}

func TestDeliver_ReturnGivesTheModelTheOutput(t *testing.T) {
	f := newDocFixture(t, "", nil)
	for _, args := range []map[string]any{
		{"location": "Toronto"},
		{"location": "Toronto", DeliverArg: "return"},
		{"location": "Toronto", DeliverArg: nil},
	} {
		res := f.call(t, chatCtx(), args)
		if res.ForLLM != f.result.ForLLM {
			t.Errorf("args %v: ForLLM = %q", args, res.ForLLM)
		}
		if _, passed := f.innerArgs[DeliverArg]; passed {
			t.Errorf("args %v: deliver reached the tool", args)
		}
		if f.innerArgs["location"] != "Toronto" {
			t.Errorf("args %v: the tool's argument was lost", args)
		}
	}
	if f.sender.calls != 0 || f.messenger.calls != 0 || f.savedFiles(t) != nil {
		t.Error("return delivered or saved something")
	}
}

func TestDeliver_InvalidValueIsRefusedBeforeTheToolRuns(t *testing.T) {
	f := newDocFixture(t, "", nil)
	for _, bad := range []any{"email", "File", 3, true} {
		res := f.call(t, chatCtx(), map[string]any{DeliverArg: bad})
		if !res.IsError || !strings.Contains(res.ForLLM, `"deliver" must be "return", "show" or "file"`) {
			t.Errorf("deliver=%v: %+v", bad, res)
		}
		if !toolkit.IsExpectedRefusal(res.Err) {
			t.Errorf("deliver=%v: not an expected refusal", bad)
		}
	}
	if f.innerRuns != 0 {
		t.Errorf("the tool ran %d times for invalid calls", f.innerRuns)
	}
}

func TestDeliver_FileSendsAndSaves(t *testing.T) {
	f := newDocFixture(t, "", nil)
	res := f.call(t, chatCtx(), map[string]any{"location": "Toronto", DeliverArg: "file"})

	if f.sender.calls != 1 || f.sender.channel != "telegram" || f.sender.chatID != "42" {
		t.Fatalf("sender = %+v", f.sender)
	}
	if f.sender.name != "weather-toronto.md" || f.sender.data != docReport {
		t.Errorf("sent %q: %q", f.sender.name, f.sender.data)
	}
	saved := ToolOutputDir + "/" + todayName("weather-toronto.md")
	for _, want := range []string{"sent to the user as the file weather-toronto.md", "A copy is saved as " + saved, "do not repeat it"} {
		if !strings.Contains(res.ForLLM, want) {
			t.Errorf("ForLLM = %q, want it to contain %q", res.ForLLM, want)
		}
	}
	if strings.Contains(res.ForLLM, "Forecast") {
		t.Errorf("the model was given the content: %q", res.ForLLM)
	}
	if res.IsError {
		t.Error("a delivered file is an error result")
	}
	data, err := os.ReadFile(filepath.Join(f.workspace, filepath.FromSlash(saved)))
	if err != nil || string(data) != docReport {
		t.Fatalf("saved copy = %q, %v", data, err)
	}
	if f.messenger.calls != 0 {
		t.Error("file also sent a message")
	}
}

func TestDeliver_ToolDefaultApplies(t *testing.T) {
	f := newDocFixture(t, toolspec.DeliverFile, nil)
	f.call(t, chatCtx(), map[string]any{"location": "Toronto"})
	if f.sender.calls != 1 {
		t.Error("the tool's default delivery (file) was not used")
	}
	// The call's own choice wins over the tool's default.
	res := f.call(t, chatCtx(), map[string]any{DeliverArg: "return"})
	if f.sender.calls != 1 || res.ForLLM != f.result.ForLLM {
		t.Error("return did not override the tool's default")
	}
}

func TestDeliver_FileNotConfirmedYet(t *testing.T) {
	f := newDocFixture(t, "", nil)
	f.sender.results = []error{ErrDeliveryUnconfirmed}
	res := f.call(t, chatCtx(), map[string]any{DeliverArg: "file"})
	if !strings.Contains(res.ForLLM, "is being sent to the user as the file weather-toronto.md (not confirmed yet)") {
		t.Errorf("ForLLM = %q", res.ForLLM)
	}
	if strings.Contains(res.ForLLM, "Forecast") {
		t.Error("the model was given the content")
	}
}

func TestDeliver_ShowSendsTheTextAndSaves(t *testing.T) {
	f := newDocFixture(t, "", nil)
	res := f.call(t, chatCtx(), map[string]any{DeliverArg: "show"})

	if f.messenger.calls != 1 || f.messenger.content != strings.TrimSpace(docReport) {
		t.Fatalf("messenger = %+v", f.messenger)
	}
	saved := ToolOutputDir + "/" + todayName("weather-toronto.md")
	for _, want := range []string{"sent to the user as a chat message (Message delivered to telegram:42)", "A copy is saved as " + saved} {
		if !strings.Contains(res.ForLLM, want) {
			t.Errorf("ForLLM = %q, want it to contain %q", res.ForLLM, want)
		}
	}
	if strings.Contains(res.ForLLM, "Forecast") {
		t.Errorf("the model was given the content: %q", res.ForLLM)
	}
	if f.sender.calls != 0 {
		t.Error("show also sent a file")
	}
	if got := f.savedFiles(t); len(got) != 1 || got[0] != todayName("weather-toronto.md") {
		t.Errorf("saved files = %v", got)
	}
}

// When a document cannot reach the user the model gets the output, with
// the reason, so the turn can still answer.
func TestDeliver_FallsBackToTheOutput(t *testing.T) {
	bg := context.Background()
	tests := []struct {
		name      string
		ctx       context.Context
		mode      string
		prepare   func(f *docFixture)
		reason    string
		wantSaved bool
	}{
		{"no chat", bg, "file", nil, "there is no chat to send it to", false},
		{
			"several turns", WithReplyChat(bg, ReplyChat{Channel: "telegram", ChatID: "42", Ambiguous: true}), "show", nil,
			"answering more than one conversation", false,
		},
		{
			"reply goes to an agent", WithReplyChat(bg, ReplyChat{Channel: constants.AgentMessageChannel, ChatID: "bob"}), "file", nil,
			"your reply goes to another agent", false,
		},
		{
			"internal chat", WithReplyChat(bg, ReplyChat{Channel: "cli", ChatID: "direct"}), "show", nil,
			"this chat can't receive it", false,
		},
		{
			"chat takes no files", chatCtx(), "file", func(f *docFixture) { f.sender.err = ErrNoFileSupport },
			"this chat can't receive files", true,
		},
		{
			"send failed", chatCtx(), "file", func(f *docFixture) { f.sender.err = errors.New("boom") },
			"the file could not be sent (boom)", true,
		},
		{
			"delivery failed", chatCtx(), "file", func(f *docFixture) { f.sender.results = []error{errors.New("rejected")} },
			"the file could not be sent (rejected)", true,
		},
		{
			"message refused", chatCtx(), "show", func(f *docFixture) { f.messenger.fail = "Message not sent: the recipient is offline." },
			"Message not sent: the recipient is offline.", true,
		},
		{
			"not text", chatCtx(), "show", func(f *docFixture) { f.result.Documents[0].Data = []byte{0xff, 0xfe, 0x00} },
			"the result is not text", true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newDocFixture(t, "", nil)
			if tt.prepare != nil {
				tt.prepare(f)
			}
			res := f.call(t, tt.ctx, map[string]any{DeliverArg: tt.mode})
			if res.IsError {
				t.Error("an undelivered document is an error result; the tool itself succeeded")
			}
			if !strings.HasPrefix(res.ForLLM, "Not delivered to the user: ") || !strings.Contains(res.ForLLM, tt.reason) {
				t.Errorf("ForLLM = %q, want the reason %q", res.ForLLM, tt.reason)
			}
			if !strings.HasSuffix(res.ForLLM, "The tool's output follows.\n\n"+f.result.ForLLM) {
				t.Errorf("ForLLM does not end with the tool's output: %q", res.ForLLM)
			}
			saved := f.savedFiles(t) != nil
			if saved != tt.wantSaved {
				t.Errorf("saved = %v, want %v", saved, tt.wantSaved)
			}
			if saved != strings.Contains(res.ForLLM, "A copy is saved as "+ToolOutputDir) {
				t.Errorf("the saved note does not match what was saved: %q", res.ForLLM)
			}
		})
	}
}

func TestDeliver_TooLargeToSend(t *testing.T) {
	cfg := &config.Config{}
	cfg.Agents.Defaults.MaxMediaSize = 10
	f := newDocFixture(t, "", cfg)
	res := f.call(t, chatCtx(), map[string]any{DeliverArg: "file"})
	if !strings.Contains(res.ForLLM, "the file is too large to send") || f.sender.calls != 0 {
		t.Errorf("ForLLM = %q, sender calls = %d", res.ForLLM, f.sender.calls)
	}
}

func TestDeliver_NothingToDeliver(t *testing.T) {
	// A tool that failed returns its error untouched.
	f := newDocFixture(t, toolspec.DeliverFile, nil)
	f.result = &toolspec.Result{ForLLM: "Exit Code: 3", IsError: true}
	if res := f.call(t, chatCtx(), nil); res.ForLLM != "Exit Code: 3" || !res.IsError {
		t.Errorf("failed tool: %+v", res)
	}
	boom := errors.New("boom")
	f.result, f.resultErr = nil, boom
	if res, err := f.def.Handler(&toolspec.ToolCall{Ctx: chatCtx()}); res != nil || !errors.Is(err, boom) {
		t.Errorf("handler error: %+v, %v", res, err)
	}

	// A tool that succeeded with no document says nothing reached the user.
	g := newDocFixture(t, toolspec.DeliverShow, nil)
	g.result = &toolspec.Result{ForLLM: "Exit Code: 0"}
	res := g.call(t, chatCtx(), nil)
	if !strings.HasPrefix(res.ForLLM, "Nothing was delivered to the user: the tool produced no document.") ||
		!strings.HasSuffix(res.ForLLM, "Exit Code: 0") {
		t.Errorf("no document: %q", res.ForLLM)
	}
	if g.messenger.calls != 0 || g.sender.calls != 0 {
		t.Error("something was sent")
	}
}

func TestDeliver_WithoutAWorkspaceStillDelivers(t *testing.T) {
	f := newDocFixture(t, "", nil)
	f.def = WithDocumentDelivery(toolspec.ToolDefinition{
		Name: "weather_weather", Document: &toolspec.DocumentOutput{},
		Handler: func(*toolspec.ToolCall) (*toolspec.Result, error) { return f.result, nil },
	}, ToolDeps{Files: f.sender, MessageTool: f.messenger})
	res := f.call(t, chatCtx(), map[string]any{DeliverArg: "file"})
	if f.sender.calls != 1 || !strings.Contains(res.ForLLM, "sent to the user as the file") {
		t.Errorf("ForLLM = %q", res.ForLLM)
	}
	if strings.Contains(res.ForLLM, "A copy is saved") {
		t.Errorf("claims a saved copy with no workspace: %q", res.ForLLM)
	}
}

func TestDeliver_SavedCopyReplacesTheSameDaysAndIsPrivate(t *testing.T) {
	f := newDocFixture(t, "", nil)
	f.call(t, chatCtx(), map[string]any{DeliverArg: "file"})
	f.result.Documents[0].Data = []byte("second")
	f.call(t, chatCtx(), map[string]any{DeliverArg: "file"})

	names := f.savedFiles(t)
	if len(names) != 1 {
		t.Fatalf("saved files = %v, want one per name per day", names)
	}
	full := filepath.Join(f.workspace, filepath.FromSlash(ToolOutputDir), names[0])
	if data, err := os.ReadFile(full); err != nil || string(data) != "second" {
		t.Errorf("saved copy = %q, %v; want the later output", data, err)
	}
	info, err := os.Stat(full)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != config.DefaultFileMode {
		t.Errorf("saved copy mode = %v, want %v", info.Mode().Perm(), config.DefaultFileMode)
	}
}

func TestDeliver_SweepsOldCopies(t *testing.T) {
	old := time.Now().AddDate(0, 0, -8)
	recent := time.Now().AddDate(0, 0, -6)
	seed := func(t *testing.T, f *docFixture) {
		t.Helper()
		dir := filepath.Join(f.workspace, filepath.FromSlash(ToolOutputDir))
		if err := os.MkdirAll(filepath.Join(dir, "20200101-folder"), 0o700); err != nil {
			t.Fatal(err)
		}
		for name, when := range map[string]time.Time{
			"20200101-old.md":    old,
			"20200102-recent.md": recent,
			"notes.md":           old, // not one of ours: no date prefix
		} {
			p := filepath.Join(dir, name)
			if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(p, when, when); err != nil {
				t.Fatal(err)
			}
		}
	}
	has := slices.Contains[[]string]

	t.Run("default is seven days", func(t *testing.T) {
		f := newDocFixture(t, "", nil)
		seed(t, f)
		f.call(t, chatCtx(), map[string]any{DeliverArg: "file"})
		names := f.savedFiles(t)
		if has(names, "20200101-old.md") {
			t.Error("a copy older than seven days was kept")
		}
		for _, keep := range []string{"20200102-recent.md", "notes.md", "20200101-folder", todayName("weather-toronto.md")} {
			if !has(names, keep) {
				t.Errorf("%s was removed; left: %v", keep, names)
			}
		}
	})
	t.Run("configured days", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Agents.Defaults.ToolOutputRetentionDays = 3
		f := newDocFixture(t, "", cfg)
		seed(t, f)
		f.call(t, chatCtx(), map[string]any{DeliverArg: "show"})
		if names := f.savedFiles(t); has(names, "20200102-recent.md") || has(names, "20200101-old.md") {
			t.Errorf("copies older than three days were kept: %v", names)
		}
	})
	t.Run("negative keeps everything", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Agents.Defaults.ToolOutputRetentionDays = -1
		f := newDocFixture(t, "", cfg)
		seed(t, f)
		f.call(t, chatCtx(), map[string]any{DeliverArg: "file"})
		if names := f.savedFiles(t); !has(names, "20200101-old.md") {
			t.Errorf("an old copy was removed with retention off: %v", names)
		}
	})
}

// A link the agent put where the folder goes must not take the write outside
// the workspace; the document is still delivered.
func TestDeliver_SaveStaysInsideTheWorkspace(t *testing.T) {
	f := newDocFixture(t, "", nil)
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(f.workspace, "files"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.workspace, filepath.FromSlash(ToolOutputDir))); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	res := f.call(t, chatCtx(), map[string]any{DeliverArg: "file"})
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("a file was written outside the workspace: %v, %v", entries, err)
	}
	if f.sender.calls != 1 || !strings.Contains(res.ForLLM, "sent to the user as the file") {
		t.Errorf("the document was not delivered: %q", res.ForLLM)
	}
	if strings.Contains(res.ForLLM, "A copy is saved") {
		t.Errorf("claims a saved copy: %q", res.ForLLM)
	}
}

func TestDocumentFileName(t *testing.T) {
	long := strings.Repeat("a", 200) + ".md"
	for in, want := range map[string]string{
		"weather-toronto.md":            "weather-toronto.md",
		"../../etc/passwd":              "passwd",
		`..\..\secret.txt`:              "secret.txt",
		"/abs/report.csv":               "report.csv",
		".hidden":                       "hidden",
		"my report (final).md":          "my-report-final-.md",
		"météo.md":                      "m-t-o.md",
		"":                              "output.txt",
		"..":                            "output.txt",
		"/":                             "output.txt",
		long:                            strings.Repeat("a", maxDocumentNameLen-3) + ".md",
		"x." + strings.Repeat("e", 150): ("x." + strings.Repeat("e", 150))[:maxDocumentNameLen],
	} {
		got := documentFileName(in)
		if got != want {
			t.Errorf("documentFileName(%q) = %q, want %q", in, got, want)
		}
		if strings.ContainsAny(got, `/\`) || len(got) > maxDocumentNameLen || got == "" {
			t.Errorf("documentFileName(%q) = %q is not a safe name", in, got)
		}
	}
}
