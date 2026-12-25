/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"go.bison9.com/agent/accounting"
	"go.bison9.com/agent/models"
	"go.bison9.com/agent/modelspec"
	"go.bison9.com/agent/spawnllm"
	"go.bison9.com/agent/spawnllm/imagegen"
	"go.bison9.com/agent/spawnllm/protocoltypes"
	"go.bison9.com/agent/spawnllm/speech"
	"go.bison9.com/agent/toolkit"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/fileutil"
	"go.bison9.com/agency/internal/audit"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/providers"
	toolsagents "go.bison9.com/agency/tools/agents"
	"go.bison9.com/agency/tools/files"
	toolsmsg "go.bison9.com/agency/tools/msg"
	"go.bison9.com/agency/utils"
	"go.bison9.com/agency/voice"
)

// taskAttemptTimeout bounds one model call of a task when neither the model
// nor agents.defaults sets a request_timeout.
const taskAttemptTimeout = 5 * time.Minute

// taskTempPrefix names the empty folder a CLI text call runs in, under the
// temporary agents' root.
const taskTempPrefix = "task-"

// taskModelHost runs agent_spawn's task-model calls (TaskModelRunner): one
// call per model, never a turn, never tools. Candidates are the kind's list
// on the Task models page, in order (or the one named), skipping those in
// cooldown and falling back on failure. Output is written in the caller's
// workspace (a clone's is its source's) under files/generated/<date>/.
type taskModelHost struct {
	al *AgentLoop
	// httpClient is used by the speech and image clients; nil is the
	// default (no timeout of its own: each call has a context deadline).
	httpClient *http.Client
	// clone is the short id of the clone whose spawner this is, "" for any
	// other agent: its audit rows say so, as its tool calls' do.
	clone string
	// id is who the calls are billed to: the agent whose spawner this is (a
	// clone's calls go to its source under the clone's label). Zero bills
	// the agent Run is called for.
	id accounting.Identity
	// ownModels are the models of the agent whose spawner this is that a
	// text call may also name: its worker candidates, the models a
	// sub-agent it spawns of itself may run (a clone's own, as for its
	// self-spawns). Nil: none.
	ownModels func() []models.Candidate
}

var (
	_ toolsagents.TaskModelRunner = (*taskModelHost)(nil)
	_ toolsagents.TaskModelLister = (*taskModelHost)(nil)
)

// kindUse maps a spawn kind to the Task models use it needs.
func kindUse(kind string) config.TaskUse {
	switch kind {
	case toolsagents.TaskKindImage:
		return config.TaskUseImage
	case toolsagents.TaskKindTTS:
		return config.TaskUseTTS
	case toolsagents.TaskKindSTT:
		return config.TaskUseSTT
	default:
		return config.TaskUseText
	}
}

// taskInput is one input file. Check only opens and checks it; Run reads
// it in full (data).
type taskInput struct {
	name        string
	contentType string
	data        []byte
}

// imageTypes are the image formats, by extension.
var imageTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".gif": "image/gif", ".webp": "image/webp",
}

func (in taskInput) isImage() bool { return strings.HasPrefix(in.contentType, "image/") }

func (in taskInput) isAudio() bool {
	return strings.HasPrefix(in.contentType, "audio/") || in.contentType == "application/ogg" ||
		voice.AudioType(in.name) != ""
}

// isText reports whether the input reads as text: valid UTF-8 with no NUL
// byte, whatever type its name suggests (yaml, sh, json, …), unless it is
// an image or audio.
func (in taskInput) isText() bool {
	return !in.isImage() && !in.isAudio() && utf8.Valid(in.data) && !bytes.ContainsRune(in.data, 0)
}

// Check implements TaskModelRunner: every rule, the inputs opened and
// checked but not read.
func (h *taskModelHost) Check(_ context.Context, agentID, workspace string, req toolsagents.TaskModelRequest) error {
	_, _, err := h.prepare(agentID, workspace, req, false)
	return err
}

// prepare applies every rule a call must pass and returns the candidate
// model names and the inputs, read in full when read is set. The checks that
// need an input's bytes (text) run only then.
func (h *taskModelHost) prepare(agentID, workspace string, req toolsagents.TaskModelRequest, read bool) ([]string, []taskInput, error) {
	cfg := h.al.GetConfig()
	if cfg == nil {
		return nil, nil, errLoopNotReady
	}
	use := kindUse(req.Kind)
	a := cfg.AgentByID(agentID)
	name := agentID
	if a != nil {
		name = a.DisplayName()
	}
	if !a.TaskModelAllowed(use) {
		return nil, nil, fmt.Errorf("%s is not allowed to use task models for %s.", name, config.TaskSpawnKindName(use)) //nolint:staticcheck // ST1005: user-facing sentence
	}
	candidates := cfg.TaskModels.ModelsFor(use)
	if modelNamed(req) {
		model, err := h.namedModel(cfg, agentID, use, req.Model)
		if err != nil {
			return nil, nil, err
		}
		candidates = []string{model}
	}
	if len(candidates) == 0 {
		return nil, nil, fmt.Errorf("No model in %s; add one on the Task models page.", use.Label()) //nolint:staticcheck // ST1005: user-facing sentence
	}
	inputs, err := h.inputs(cfg, a, workspace, req, read)
	if err != nil {
		return nil, nil, err
	}
	if err := checkInputKinds(req.Kind, inputs, read); err != nil {
		return nil, nil, err
	}
	if err := checkOutput(cfg, a, name, workspace, req); err != nil {
		return nil, nil, err
	}
	return candidates, inputs, nil
}

// namedModel is the model a call of use runs when it names model: one of
// nameableModels, matched by its model name (case, surrounding quotes and
// spaces aside, as a spawn's worker model is matched), else by its id
// (config.ValidModelID), never by the API's model id, which several models
// may share. When none matches, the refusal names model and lists every
// model the call could use, each by its id and name, and points agentID to
// agent_models when it has that tool.
func (h *taskModelHost) namedModel(cfg *config.Config, agentID string, use config.TaskUse, model string) (string, error) {
	names := h.nameableModels(cfg, use)
	byName := make([]models.Candidate, len(names))
	for i, n := range names {
		byName[i] = models.Candidate{Name: n}
	}
	if c, ok := toolsagents.MatchCandidate(byName, model); ok {
		return c.Name, nil
	}
	if name, ok := cfg.ModelNameByID(model); ok && slices.Contains(names, name) {
		return name, nil
	}
	kind := config.TaskSpawnKindName(use)
	if len(names) == 0 {
		return "", fmt.Errorf("Model %q can't be used for %s: no model is available for %s.", strings.TrimSpace(model), kind, kind) //nolint:staticcheck // ST1005: user-facing sentence
	}
	choices := make([]toolsagents.ModelChoice, len(names))
	for i, n := range names {
		choices[i] = toolsagents.ModelChoice{ID: cfg.ModelID(n), Name: n}
	}
	return "", fmt.Errorf("Model %q can't be used for %s; use one of these, by id or by model name exactly as written:\n%s%s",
		strings.TrimSpace(model), kind, toolsagents.ModelChoices(choices), toolsagents.ModelsToolHint(cfg, agentID))
}

// NameableModels implements TaskModelLister: nameableModels for a call of
// kind, none when agentID may not make one (as prepare refuses it).
func (h *taskModelHost) NameableModels(agentID, kind string) []string {
	cfg := h.al.GetConfig()
	if cfg == nil {
		return nil
	}
	use := kindUse(kind)
	if !cfg.AgentByID(agentID).TaskModelAllowed(use) {
		return nil
	}
	return h.nameableModels(cfg, use)
}

// nameableModels are the names of the models a call of use may name, usable
// ones only (configured and enabled on the Models page, with a configured
// provider), each once: the kind's list, then for text the calling agent's
// own models (the worker models a self-spawned sub-agent of it may run).
func (h *taskModelHost) nameableModels(cfg *config.Config, use config.TaskUse) []string {
	var out []string
	seen := map[string]bool{}
	add := func(name string) {
		if seen[name] || !taskModelUsable(cfg, name) {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	for _, name := range cfg.TaskModels.ModelsFor(use) {
		add(name)
	}
	if use == config.TaskUseText && h.ownModels != nil {
		for _, c := range h.ownModels() {
			add(c.Name)
		}
	}
	return out
}

// modelNamed reports whether req names a model (not only spaces).
func modelNamed(req toolsagents.TaskModelRequest) bool { return strings.TrimSpace(req.Model) != "" }

// taskModelUsable is why Run passes over a model, inverted: the model is
// configured and enabled on the Models page and its provider is configured.
func taskModelUsable(cfg *config.Config, name string) bool {
	return taskModelProblem(cfg, name) == ""
}

// taskModelProblem says why model name can't be called (Run notes it as the
// model's attempt); "" when it can.
func taskModelProblem(cfg *config.Config, name string) string {
	mc, err := cfg.GetModelConfig(name)
	if err != nil || mc == nil {
		return "not configured or disabled on the Models page"
	}
	if prov, err := cfg.GetProvider(mc.Provider); err != nil || prov == nil {
		return "its provider is not configured"
	}
	return ""
}

// checkOutput refuses an output file the call can't create: a kind that
// saves no text, an agent (named name) without file_write, a place its file
// tools may not write (in the file tools' own words where they refuse it),
// or a file already there, unless the call is a relaunch (its earlier run
// may have written it; saveText decides) or takes over an interrupted wait
// task's output and the file holds one of that task's texts.
func checkOutput(cfg *config.Config, a *config.AgentConfig, name, workspace string, req toolsagents.TaskModelRequest) error {
	output := strings.TrimSpace(req.Output)
	if output == "" {
		return nil
	}
	if !toolsagents.OutputAllowed(req.Kind) {
		return errors.New(toolsagents.OutputKindsRefusal) //nolint:staticcheck // ST1005: user-facing sentence
	}
	if a == nil || !files.CanWriteFiles(a) {
		return fmt.Errorf("output needs the %s tool, which %s doesn't have.", files.WriteTools[0], name) //nolint:staticcheck // ST1005: user-facing sentence
	}
	w := files.NewWriter(cfg, workspace)
	err := w.CheckNew(output)
	if errors.Is(err, fs.ErrExist) && (req.Relaunch || req.Takeover && w.Owns(output, req.OwnOutputs)) {
		err = w.CheckWrite(output)
	}
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrExist):
		return fmt.Errorf("%s already exists; choose another path.", output) //nolint:staticcheck // ST1005: user-facing sentence
	case toolkit.IsExpectedRefusal(err):
		return errors.New(w.Describe(err))
	default:
		return fmt.Errorf("You can't write to %s: %s.", output, strings.TrimSuffix(w.Describe(err), ".")) //nolint:staticcheck // ST1005: user-facing sentence
	}
}

// checkInputKinds refuses inputs a kind can't use. Text needs the bytes, so
// it is checked only once they are read.
func checkInputKinds(kind string, inputs []taskInput, read bool) error {
	switch kind {
	case toolsagents.TaskKindSTT:
		if len(inputs) != 1 {
			return errors.New("Transcription needs exactly one audio file in files or media.") //nolint:staticcheck // ST1005: user-facing sentence
		}
		if !inputs[0].isAudio() {
			return fmt.Errorf("%s can't be transcribed: it is not an audio file.", inputs[0].name) //nolint:staticcheck // ST1005: user-facing sentence
		}
	case toolsagents.TaskKindTTS:
		if len(inputs) > 0 {
			return errors.New("Speech takes no files: give the text to speak as task.") //nolint:staticcheck // ST1005: user-facing sentence
		}
	case toolsagents.TaskKindText:
		for _, in := range inputs {
			if in.isAudio() || read && !in.isImage() && !in.isText() {
				return fmt.Errorf("%s can't be used for text: it is neither text nor an image.", in.name) //nolint:staticcheck // ST1005: user-facing sentence
			}
		}
	case toolsagents.TaskKindImage:
		for _, in := range inputs {
			if !in.isImage() {
				return fmt.Errorf("%s can't be used for images: it is not an image.", in.name) //nolint:staticcheck // ST1005: user-facing sentence
			}
		}
	}
	return nil
}

// inputs opens the request's files with the agent's file permission (as
// msg_send_file does: only for an agent granted a file-reading tool, each
// opened once and checked: the file checked, regular, within
// max_media_size) and resolves its media refs from the media store; with
// read, each is read in full.
func (h *taskModelHost) inputs(cfg *config.Config, a *config.AgentConfig, workspace string, req toolsagents.TaskModelRequest, read bool) ([]taskInput, error) {
	maxSize := int64(cfg.Agents.Defaults.GetMaxMediaSize())
	var out []taskInput
	if len(req.Files) > 0 {
		if a == nil || !toolsmsg.CanReadFiles(a) {
			return nil, errors.New("You can only use files you're allowed to read.") //nolint:staticcheck // ST1005: user-facing sentence
		}
		reader := files.NewReader(cfg, workspace)
		for _, p := range req.Files {
			f, _, problem := toolsmsg.OpenReadable(reader, p, maxSize, "use")
			if problem != "" {
				return nil, errors.New(problem)
			}
			in := taskInput{name: filepath.Base(p)}
			var err error
			if read {
				in.data, err = readAtMost(f, maxSize)
			}
			sniffed := in.data
			if !read && err == nil {
				sniffed, err = sniff(f)
			}
			utils.CloseQuietly(f)
			if err != nil {
				return nil, fmt.Errorf("Can't use %q: %w.", p, err) //nolint:staticcheck // ST1005: user-facing sentence
			}
			in.contentType = contentTypeOf(in.name, sniffed)
			out = append(out, in)
		}
	}
	for _, ref := range req.Media {
		if h.al.mediaStore == nil {
			return nil, fmt.Errorf("Can't use %s: attachments are not available.", ref) //nolint:staticcheck // ST1005: user-facing sentence
		}
		path, meta, err := h.al.mediaStore.ResolveWithMeta(ref)
		if err != nil {
			return nil, fmt.Errorf("Can't use %s: it is no longer available.", ref) //nolint:staticcheck // ST1005: user-facing sentence
		}
		in := taskInput{name: meta.Filename}
		if in.name == "" {
			in.name = filepath.Base(path)
		}
		f, err := os.Open(path) //nolint:gosec // a path the media store resolved
		if err == nil {
			var info os.FileInfo
			if info, err = f.Stat(); err == nil && info.Size() > maxSize {
				err = fmt.Errorf("it is %d bytes, more than the limit of %d bytes", info.Size(), maxSize)
			}
			if err == nil && read {
				in.data, err = readAtMost(f, maxSize)
			}
			if err == nil {
				head := in.data
				if !read {
					head, err = sniff(f)
				}
				in.contentType = mediaType(meta.ContentType)
				if in.contentType == "" || in.contentType == "application/octet-stream" {
					in.contentType = contentTypeOf(in.name, head)
				}
			}
			utils.CloseQuietly(f)
		}
		if err != nil {
			return nil, fmt.Errorf("Can't use %s: %w.", ref, err) //nolint:staticcheck // ST1005: user-facing sentence
		}
		out = append(out, in)
	}
	return out, nil
}

// sniffLen is how much of a file Check reads to tell its type when neither
// its name nor a stored type does: what http.DetectContentType looks at.
const sniffLen = 512

// sniff reads the first sniffLen bytes of a file (fewer when it is
// shorter), the part type detection looks at.
func sniff(r io.Reader) ([]byte, error) {
	buf := make([]byte, sniffLen)
	n, err := io.ReadFull(r, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf[:n], nil
}

// readAtMost reads r to the end, refusing more than maxSize bytes (a file
// that grew after it was checked).
func readAtMost(r io.Reader, maxSize int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxSize+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxSize {
		return nil, fmt.Errorf("it is more than the limit of %d bytes", maxSize)
	}
	return data, nil
}

// mediaType is a content type reduced to type/subtype, lower case; "" when
// it does not parse.
func mediaType(ct string) string {
	mt, _, err := mime.ParseMediaType(strings.TrimSpace(ct))
	if err != nil {
		return ""
	}
	return strings.ToLower(mt)
}

// contentTypeOf is the media type of a file: audio and images by their
// extension (an explicit table), else by the bytes when there are any, else
// "".
func contentTypeOf(name string, data []byte) string {
	ext := strings.ToLower(filepath.Ext(name))
	if t := voice.AudioType(name); t != "" {
		return t
	}
	if t := imageTypes[ext]; t != "" {
		return t
	}
	if len(data) == 0 {
		return ""
	}
	switch t := mediaType(http.DetectContentType(data)); t {
	case "application/ogg":
		return "audio/ogg" // Ogg detected by its bytes: audio, as transcription APIs name it
	case "audio/wave":
		return "audio/wav"
	default:
		return t
	}
}

// Run implements TaskModelRunner: the call runs on the chain of the kind's
// list in the agent's models (or of the one model named), which skips a
// model in cooldown, falls back on any failure and records only the
// failures cooldownWorthy accepts against the model's health, the one
// health every model call shares.
func (h *taskModelHost) Run(ctx context.Context, agentID, workspace string, req toolsagents.TaskModelRequest) (*toolsagents.TaskModelResult, error) {
	res := &toolsagents.TaskModelResult{}
	names, inputs, err := h.prepare(agentID, workspace, req, true)
	if err != nil {
		return res, err
	}
	cfg := h.al.GetConfig()
	// The task's code is on its context (TaskRecord.Billing).
	billing := h.al.billingFor(ctx, nil, "")
	id := h.id
	if id.Agent == "" {
		id = h.al.identityOf(agentID, billing)
	}
	id.BillingCode = billing
	// The task's origin is on its context too (TaskRecord.Origin).
	id.Origin = originOr(ctx, id.Origin)
	cat := h.al.catalog
	var chain *models.Chain
	if modelNamed(req) {
		chain = providers.ModelSet(cat, names[0]).Begin(models.Chat)
	} else {
		chain = cat.Set(agentID).Begin(taskPurpose(kindUse(req.Kind)))
	}
	// notes are what each model the call passed over says, by model name;
	// they are reported in the list's order. A model the catalogue does not
	// have is not in the chain: it is named here as before.
	notes := make(map[string]string, len(names))
	fromCall := make(map[string]bool, len(names)) // a note that is the call's own error text
	for _, alias := range names {
		if problem := taskModelProblem(cfg, alias); problem != "" {
			notes[alias] = problem
		}
	}
	var out *callOutput
	answered, attempts, doErr := chain.Do(ctx, func(ctx context.Context, c models.Candidate) error {
		alias := c.Name
		start := h.al.clk().Now()
		o, callErr := h.call(ctx, cfg, chain, agentID, id, alias, &c.Spec, &c.ProviderSpec, req, inputs)
		elapsed := h.al.clk().Since(start)
		if o != nil && o.cost != nil {
			h.al.recordSpend(*o.cost)
		}
		if callErr != nil {
			fields := map[string]any{
				"agent_id": agentID, "kind": req.Kind, "model": alias, "duration_ms": elapsed.Milliseconds(),
				"outcome": "error", "error": redactedError(callErr),
			}
			logger.InfoCF("agent", "Task model call", fields)
			h.audit(agentID, req.Kind, alias, audit.OutcomeError, redactSecrets(callErr.Error()))
			notes[alias] = redactSecrets(callErr.Error())
			fromCall[alias] = true
			return callErr
		}
		out = o
		out.elapsed = elapsed
		return nil
	}, models.WithClassify(taskVerdict))
	for _, a := range attempts {
		if a.Skipped && !a.Disabled {
			notes[a.Name] = fmt.Sprintf("in cooldown for %s", a.Remaining.Round(time.Second))
			fromCall[a.Name] = false
		}
	}
	for _, alias := range names {
		if doErr == nil && alias == answered.Name {
			break
		}
		if note, ok := notes[alias]; ok {
			res.Attempts = append(res.Attempts, toolsagents.TaskAttempt{Model: alias, Error: note, FromCall: fromCall[alias]})
		}
	}
	if doErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return res, ctxErr
		}
		return res, errors.New("no task model served this call")
	}

	alias := answered.Name
	saveErr := h.save(cfg, agentID, workspace, req, out, res)
	fields := map[string]any{
		"agent_id": agentID, "kind": req.Kind, "model": alias, "duration_ms": out.elapsed.Milliseconds(),
	}
	fields["outcome"], fields["usage"], fields["paths"] = "ok", usageText(out.usage, out.images), res.Paths
	if out.cost != nil {
		fields["cost_usd"] = *out.cost
	}
	if saveErr != nil {
		fields["outcome"], fields["error"] = "not saved", saveErr.Error()
	}
	logger.InfoCF("agent", "Task model call", fields)
	res.Model, res.Usage, res.CostUSD = alias, usageText(out.usage, out.images), out.cost
	if saveErr != nil {
		h.audit(agentID, req.Kind, alias, audit.OutcomeError, saveErr.Error())
		return res, fmt.Errorf("the output could not be saved: %w", saveErr)
	}
	summary := strings.Join(res.Paths, ", ")
	if res.Note != "" {
		summary += "; " + res.Note
	}
	h.audit(agentID, req.Kind, alias, audit.OutcomeOK, summary)
	return res, nil
}

// taskVerdict is how a task-model failure is judged: every failure moves on
// to the next model, and only one that says the model can't serve anyone for
// a while (cooldownWorthy) is recorded against its health. No same-model
// retry is made.
func taskVerdict(err error, c models.Candidate) models.Verdict {
	fe := spawnllm.ClassifyError(err, c.Provider, c.Model)
	if fe == nil {
		return models.Verdict{Next: true}
	}
	return models.Verdict{Reason: fe.Reason, Status: fe.Status, RetryAfter: fe.RetryAfter, Record: cooldownWorthy(fe), Next: true}
}

// cooldownWorthy reports whether a failure says the model can't serve
// anyone for a while (rate limit, overload, an outage, a timeout, the key
// or the account), so it is put in cooldown. A failure the request caused
// (a bad input, a format or size the model refused, an unknown model) is
// not: the model stays available to the agents chatting with it and to the
// next call.
func cooldownWorthy(fe *spawnllm.FailoverError) bool {
	if fe.Status >= 500 {
		return true
	}
	switch fe.Reason {
	case spawnllm.FailoverRateLimit, spawnllm.FailoverOverloaded, spawnllm.FailoverTimeout,
		spawnllm.FailoverAuth, spawnllm.FailoverBilling:
		return true
	default:
		return false
	}
}

// callOutput is what one model call returned.
type callOutput struct {
	text   string
	images []spawnllm.GeneratedImage
	audio  []byte
	// audioType is the audio's media type, as the API declared it.
	audioType string
	// format is the audio format the call asked for (the API's terms).
	format string
	usage  *protocoltypes.TaskUsage
	cost   *float64
	// elapsed is how long the call took.
	elapsed time.Duration
}

// call makes one model call of the kind, billed to id.
func (h *taskModelHost) call(ctx context.Context, cfg *config.Config, chain *models.Chain, agentID string, id accounting.Identity, alias string, mc *modelspec.Model,
	prov *modelspec.Provider, req toolsagents.TaskModelRequest, inputs []taskInput,
) (*callOutput, error) {
	callCtx, cancel := ctx, context.CancelFunc(func() {})
	if !chatIdleTimed(cfg, req.Kind, alias, prov) {
		callCtx, cancel = context.WithTimeout(ctx, attemptTimeout(cfg, mc))
	}
	defer cancel()
	switch req.Kind {
	case toolsagents.TaskKindTTS:
		return h.speak(callCtx, id, cfg, alias, mc, prov, req)
	case toolsagents.TaskKindSTT:
		return h.transcribe(callCtx, id, mc, prov, req, inputs[0])
	case toolsagents.TaskKindImage:
		entry, _ := cfg.TaskModels.Entry(config.TaskUseImage, alias)
		if entry.EffectiveImageAPI() == config.ImageAPIImages {
			return h.imagesAPI(callCtx, id, mc, prov, req, inputs)
		}
		return h.chat(callCtx, cfg, chain, agentID, id, alias, mc, prov, req, inputs, true)
	default:
		return h.chat(callCtx, cfg, chain, agentID, id, alias, mc, prov, req, inputs, false)
	}
}

// chatIdleTimed reports whether a call of kind on model alias is a chat
// call that streams, whose request_timeout the client already applies as
// the most time without data (models.IdleTimedChat): such a call gets no
// total limit here, so a reply still arriving is not cut off. Speech,
// transcription, the Images API and CLI models keep attemptTimeout.
func chatIdleTimed(cfg *config.Config, kind, alias string, prov *modelspec.Provider) bool {
	switch kind {
	case toolsagents.TaskKindTTS, toolsagents.TaskKindSTT:
		return false
	case toolsagents.TaskKindImage:
		if entry, _ := cfg.TaskModels.Entry(config.TaskUseImage, alias); entry.EffectiveImageAPI() == config.ImageAPIImages {
			return false
		}
	}
	return models.IdleTimedChat(prov.Protocol)
}

// attemptTimeout is how long one model call of a task may take: the
// model's request_timeout, else agents.defaults.request_timeout, else
// taskAttemptTimeout.
func attemptTimeout(cfg *config.Config, mc *modelspec.Model) time.Duration {
	switch {
	case mc.RequestTimeout > 0:
		return time.Duration(mc.RequestTimeout) * time.Second
	case cfg.Agents.Defaults.RequestTimeout > 0:
		return time.Duration(cfg.Agents.Defaults.RequestTimeout) * time.Second
	default:
		return taskAttemptTimeout
	}
}

// chat is one Chat on the model's client from chain, with no tool
// definitions: the prompt, text inputs added as text, images attached.
// wantImages makes it an image call. A CLI model runs isolated in a folder of
// its own.
func (h *taskModelHost) chat(ctx context.Context, cfg *config.Config, chain *models.Chain, agentID string, id accounting.Identity, alias string, mc *modelspec.Model,
	prov *modelspec.Provider, req toolsagents.TaskModelRequest, inputs []taskInput, wantImages bool,
) (*callOutput, error) {
	if modelspec.TaskOnlyProtocol(prov.Protocol) {
		return nil, fmt.Errorf("provider %s serves speech only", prov.Name)
	}
	clientChain := chain
	if modelspec.CLIAgentByProtocol(prov.Protocol) != nil {
		dir, cleanup, derr := h.isolatedFolder(cfg, agentID)
		if derr != nil {
			return nil, derr
		}
		defer cleanup()
		clientChain = chain.Isolated(dir)
	}
	provider, release, err := clientChain.Client(alias)
	if err != nil {
		return nil, err
	}
	defer release()
	var content strings.Builder
	content.WriteString(req.Prompt)
	var media []string
	for _, in := range inputs {
		if in.isImage() {
			media = append(media, "data:"+in.contentType+";base64,"+base64.StdEncoding.EncodeToString(in.data))
			continue
		}
		fmt.Fprintf(&content, "\n\n--- %s ---\n%s", in.name, string(in.data))
	}
	resp, err := provider.Chat(ctx, id, []spawnllm.Message{{Role: "user", Content: content.String(), Media: media}}, nil, mc.Model, nil)
	out := &callOutput{}
	if resp != nil && resp.Status != nil {
		out.cost = resp.Status.CostUSD
	}
	if err != nil {
		return out, err
	}
	if resp == nil {
		return out, errors.New("the model returned no reply")
	}
	if resp.Usage != nil {
		out.usage = &protocoltypes.TaskUsage{InputTokens: resp.Usage.PromptTokens, OutputTokens: resp.Usage.CompletionTokens, TotalTokens: resp.Usage.TotalTokens}
	}
	out.text, out.images = resp.Content, resp.Images
	if wantImages && len(resp.Images) == 0 {
		return out, errors.New("the model returned no image")
	}
	if !wantImages && strings.TrimSpace(resp.Content) == "" {
		return out, errors.New("the model returned no text")
	}
	return out, nil
}

// imagesAPI calls the OpenAI-style image endpoints: an edit with input
// images, else a generation.
func (h *taskModelHost) imagesAPI(ctx context.Context, id accounting.Identity, mc *modelspec.Model, prov *modelspec.Provider,
	req toolsagents.TaskModelRequest, inputs []taskInput,
) (*callOutput, error) {
	if prov.Protocol != "openai-chat" && prov.Protocol != "openai-responses" {
		return nil, fmt.Errorf("provider %s has no OpenAI-style image API", prov.Name)
	}
	client := imagegen.NewOpenAI(prov.BaseURL, prov.APIKey, imagegen.WithHTTPClient(h.httpClient), imagegen.WithLogger(logger.SDK()))
	var r *imagegen.Result
	var err error
	if len(inputs) > 0 {
		imgs := make([]imagegen.InputImage, 0, len(inputs))
		for _, in := range inputs {
			imgs = append(imgs, imagegen.InputImage{Data: bytes.NewReader(in.data), Filename: in.name, ContentType: in.contentType})
		}
		r, err = client.Edit(ctx, id, &imagegen.EditRequest{Model: mc.Model, Prompt: req.Prompt, Images: imgs})
	} else {
		r, err = client.Generate(ctx, id, &imagegen.GenerateRequest{Model: mc.Model, Prompt: req.Prompt})
	}
	if err != nil {
		return nil, err
	}
	if len(r.Images) == 0 {
		return &callOutput{usage: r.Usage, cost: r.CostUSD}, errors.New("the model returned no image")
	}
	return &callOutput{images: r.Images, usage: r.Usage, cost: r.CostUSD}, nil
}

// speak synthesizes the prompt with the call's voice and format, else the
// model's tts_defaults.
func (h *taskModelHost) speak(ctx context.Context, id accounting.Identity, cfg *config.Config, alias string, mc *modelspec.Model,
	prov *modelspec.Provider, req toolsagents.TaskModelRequest,
) (*callOutput, error) {
	backend, problem := h.speechBackend(prov)
	if problem != "" {
		return nil, errors.New(problem)
	}
	voiceName, format := req.Voice, req.Format
	if e, _ := cfg.TaskModels.Entry(config.TaskUseTTS, alias); e.TTSDefaults != nil {
		d := e.TTSDefaults
		if voiceName == "" {
			voiceName = d.Voice
		}
		if format == "" {
			format = d.Format
		}
	}
	sp, err := backend.Synthesize(ctx, id, &speech.SynthesizeRequest{Model: mc.Model, Text: req.Prompt, Voice: voiceName, Format: format})
	if err != nil {
		if voiceName == "" && config.SpeechNeedsVoice(prov.Protocol) {
			// The backend refused the call for want of a voice: say where one goes.
			err = fmt.Errorf("%w: pass voice in agent_spawn, or set Voice on %s in %s on the Task models page",
				err, alias, config.TaskUseTTS.Label())
		}
		return nil, err
	}
	out := &callOutput{audio: sp.Audio, audioType: sp.ContentType, format: format, usage: sp.Usage, cost: sp.CostUSD}
	if len(sp.Audio) == 0 {
		return out, errors.New("the model returned no audio")
	}
	return out, nil
}

// transcribe sends the one audio input to the model.
func (h *taskModelHost) transcribe(ctx context.Context, id accounting.Identity, mc *modelspec.Model, prov *modelspec.Provider,
	req toolsagents.TaskModelRequest, in taskInput,
) (*callOutput, error) {
	backend, problem := h.speechBackend(prov)
	if problem != "" {
		return nil, errors.New(problem)
	}
	tr, err := backend.Transcribe(ctx, id, &speech.TranscribeRequest{
		Model: mc.Model, Audio: bytes.NewReader(in.data), Filename: in.name,
		ContentType: in.contentType, Prompt: req.Prompt,
	})
	if err != nil {
		return nil, err
	}
	return &callOutput{text: tr.Text, usage: tr.Usage, cost: tr.CostUSD}, nil
}

// speechBackend is voice.SpeechBackend with the host's HTTP client.
func (h *taskModelHost) speechBackend(prov *modelspec.Provider) (voice.SpeechClient, string) {
	if h.httpClient == nil {
		return voice.SpeechBackend(prov)
	}
	return voice.SpeechBackendWith(prov, speech.WithHTTPClient(h.httpClient))
}

// save writes the call's output in the workspace and fills the result:
// text and transcripts as .md (inline up to result_text_chars), images and
// audio in their own formats (paths only).
func (h *taskModelHost) save(cfg *config.Config, agentID, workspace string, req toolsagents.TaskModelRequest, out *callOutput, res *toolsagents.TaskModelResult) error {
	switch kind := req.Kind; kind {
	case toolsagents.TaskKindTTS:
		data, ext := out.audio, audioExtension(out.audioType)
		switch audio, rate := audioKind(out.audioType, out.format); audio {
		case "pcm":
			data, ext = wavFromPCM(out.audio, rate), ".wav"
		case "ulaw":
			ext = ".ulaw"
		default:
			if ext == ".bin" {
				ext = audioExtension(formatType(out.format))
			}
		}
		rel, err := saveGenerated(h.al, cfg, workspace, "speech", ext, data)
		if err != nil {
			return err
		}
		res.Paths = append(res.Paths, rel)
	case toolsagents.TaskKindImage:
		for _, img := range out.images {
			if len(img.Data) == 0 {
				if img.URL != "" && !strings.HasPrefix(strings.ToLower(img.URL), "data:") {
					res.URLs = append(res.URLs, capImageURL(img.URL))
				}
				continue
			}
			rel, err := saveGenerated(h.al, cfg, workspace, "image", imageExtension(img), img.Data)
			if err != nil {
				return err
			}
			res.Paths = append(res.Paths, rel)
		}
		if strings.TrimSpace(out.text) != "" {
			// The model's words beside the images: kept like a text result.
			rel, err := saveGenerated(h.al, cfg, workspace, "text", ".md", []byte(out.text))
			if err != nil {
				return err
			}
			res.Paths = append(res.Paths, rel)
			res.Text = cutText(out.text, cfg.TaskModels.EffectiveResultTextChars(), rel)
		}
	default: // text, stt
		rel, err := h.saveText(cfg, agentID, workspace, req, out.text, res)
		if err != nil {
			return err
		}
		res.Paths = append(res.Paths, rel)
		res.Text = cutText(out.text, cfg.TaskModels.EffectiveResultTextChars(), rel)
	}
	return nil
}

// saveText writes a text or transcript and returns its workspace path: at
// the request's output, a new file written with the agent's file
// permission, else under files/generated/<date>/. A file already at the
// output is replaced only when the call is a relaunch or a takeover and the
// file holds one of the texts written before the interruption
// (req.OwnOutputs); the text's own digest is claimed (req.ClaimOutput)
// before the write, so a relaunch knows the file is the task's whenever the
// process stops. The text is paid for, so when the output can't be written
// it is saved under files/generated instead and res.Note says where and why.
func (h *taskModelHost) saveText(cfg *config.Config, agentID, workspace string, req toolsagents.TaskModelRequest, text string, res *toolsagents.TaskModelResult) (string, error) {
	output := strings.TrimSpace(req.Output)
	w := files.NewWriter(cfg, workspace)
	var outErr error
	if output != "" {
		if req.ClaimOutput != nil {
			req.ClaimOutput(files.Digest([]byte(text)))
		}
		var replaceable []string
		if req.Relaunch || req.Takeover {
			replaceable = req.OwnOutputs
		}
		if outErr = w.CreateFile(output, []byte(text), replaceable); outErr == nil {
			return output, nil
		}
	}
	prefix := "text"
	if req.Kind == toolsagents.TaskKindSTT {
		prefix = "transcript"
	}
	rel, err := saveGenerated(h.al, cfg, workspace, prefix, ".md", []byte(text))
	if err != nil {
		if outErr != nil {
			return "", fmt.Errorf("%s: %s; %w", output, w.Describe(outErr), err)
		}
		return "", err
	}
	if outErr != nil {
		reason := outputFailure(w, outErr)
		res.Note = fmt.Sprintf("The text could not be saved to %s (%s), so it was saved to %s instead.", output, reason, rel)
		logger.WarnCF("agent", "Task model output saved elsewhere", map[string]any{
			"agent_id": agentID, "kind": req.Kind, "output": output, "reason": reason, "saved_to": rel,
		})
	}
	return rel, nil
}

// outputFailure is why an output file could not be written, in a few
// words, with workspace paths as the agent names them.
func outputFailure(w *files.Writer, err error) string {
	switch {
	case errors.Is(err, fs.ErrExist):
		return "it already exists"
	case errors.Is(err, fs.ErrPermission):
		return "permission denied"
	default:
		return w.Describe(err)
	}
}

// cutText is text cut to limit characters, marked as cut and naming the
// file holding all of it.
func cutText(text string, limit int, path string) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	marker := "\n[cut at " + strconv.Itoa(limit) + " characters"
	if path != "" {
		marker += "; full text in " + path
	}
	return string(runes[:limit]) + marker + "]"
}

// saveGenerated writes data in workspace under files/generated/<date>/ as
// <prefix>-<time>-<rand><ext>, with the area's exact modes, and returns
// the workspace path.
func saveGenerated(al *AgentLoop, cfg *config.Config, workspace, prefix, ext string, data []byte) (string, error) {
	now := al.clk().Now()
	name := fmt.Sprintf("%s-%s%03d-%s%s", prefix, now.Format("150405"), now.Nanosecond()/1e6, uuid.NewString()[:8], ext)
	rel := generatedImagesDir + "/" + now.Format("2006-01-02") + "/" + name
	full := filepath.Join(workspace, filepath.FromSlash(rel))
	modes := agentModes(cfg, full)
	if err := fileutil.MkdirAllExact(filepath.Dir(full), modes.Dir); err != nil {
		return "", err
	}
	if err := fileutil.WriteFileExact(full, data, modes.File); err != nil {
		return "", err
	}
	return rel, nil
}

// audioKind says how synthesized audio is saved: "pcm" (raw 16-bit
// little-endian mono PCM, wrapped in WAV at rate), "ulaw" (raw µ-law, saved
// as it is) or "" (a container format, saved as it is). The content type
// decides (audio/L16 as Gemini returns it, with its rate); when it does not
// tell, the format asked for does (ElevenLabs pcm_16000, ulaw_8000; OpenAI
// pcm, 24 kHz).
func audioKind(contentType, format string) (string, int) {
	mt, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		mt = ""
	}
	mt = strings.ToLower(mt)
	f := strings.ToLower(strings.TrimSpace(format))
	formatRate := func(def int) int {
		if _, r, ok := strings.Cut(f, "_"); ok {
			if n, err := strconv.Atoi(r); err == nil && n > 0 {
				return n
			}
		}
		return def
	}
	switch {
	case mt == "audio/l16" || mt == "audio/pcm":
		if r, err := strconv.Atoi(params["rate"]); err == nil && r > 0 {
			return "pcm", r
		}
		return "pcm", formatRate(24000)
	case mt == "audio/basic" || mt == "audio/x-mulaw" || mt == "audio/mulaw" || mt == "audio/ulaw":
		return "ulaw", 0
	case mt != "" && mt != "application/octet-stream":
		return "", 0
	case f == "pcm" || strings.HasPrefix(f, "pcm_"):
		return "pcm", formatRate(24000)
	case strings.HasPrefix(f, "ulaw_"):
		return "ulaw", 0
	}
	return "", 0
}

// wavFromPCM wraps 16-bit signed little-endian mono PCM in a WAV header.
func wavFromPCM(pcm []byte, rate int) []byte {
	const channels, bits = 1, 16
	b := make([]byte, 0, 44+len(pcm))
	put32 := func(v int) { b = binary.LittleEndian.AppendUint32(b, uint32(v)) } //nolint:gosec // sizes of one generated audio file
	put16 := func(v int) { b = binary.LittleEndian.AppendUint16(b, uint16(v)) } //nolint:gosec // constant header fields
	b = append(b, "RIFF"...)
	put32(36 + len(pcm))
	b = append(b, "WAVEfmt "...)
	put32(16)
	put16(1) // PCM
	put16(channels)
	put32(rate)
	put32(rate * channels * bits / 8)
	put16(channels * bits / 8)
	put16(bits)
	b = append(b, "data"...)
	put32(len(pcm))
	return append(b, pcm...)
}

// audioExtension is the file extension for an audio media type.
func audioExtension(contentType string) string {
	mt, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(contentType)), ";")
	switch mt {
	case "audio/mpeg", "audio/mp3":
		return ".mp3"
	case "audio/wav", "audio/x-wav", "audio/wave":
		return ".wav"
	case "audio/ogg":
		return ".ogg"
	case "audio/opus":
		return ".opus"
	case "audio/aac":
		return ".aac"
	case "audio/flac":
		return ".flac"
	}
	return ".bin"
}

// formatType guesses the media type of an OpenAI-style or ElevenLabs format
// name, for an API that declared none.
func formatType(format string) string {
	f := strings.ToLower(format)
	switch {
	case strings.HasPrefix(f, "mp3"):
		return "audio/mpeg"
	case f == "wav":
		return "audio/wav"
	case f == "opus":
		return "audio/opus"
	case f == "aac":
		return "audio/aac"
	case f == "flac":
		return "audio/flac"
	}
	return ""
}

// usageText is usage as a short phrase.
func usageText(u *protocoltypes.TaskUsage, images []spawnllm.GeneratedImage) string {
	var parts []string
	if u != nil {
		if u.InputTokens > 0 || u.OutputTokens > 0 {
			parts = append(parts, fmt.Sprintf("%d input and %d output tokens", u.InputTokens, u.OutputTokens))
		} else if u.TotalTokens > 0 {
			parts = append(parts, fmt.Sprintf("%d tokens", u.TotalTokens))
		}
		if u.Seconds > 0 {
			parts = append(parts, strconv.FormatFloat(u.Seconds, 'f', -1, 64)+" seconds of audio")
		}
		if u.Characters > 0 {
			parts = append(parts, fmt.Sprintf("%d characters", u.Characters))
		}
	}
	if len(images) > 0 {
		parts = append(parts, fmt.Sprintf("%d image(s)", len(images)))
	}
	return strings.Join(parts, ", ")
}

// isolatedFolder makes the empty folder one CLI text call runs in, under the
// temporary agents' root, with that root's exact modes, and returns its
// removal.
func (h *taskModelHost) isolatedFolder(cfg *config.Config, agentID string) (string, func(), error) {
	r := h.al.GetRegistry()
	if r == nil {
		return "", nil, errLoopNotReady
	}
	root := r.TempRoot()
	if root == "" {
		return "", nil, errors.New("no folder for an isolated CLI call in this process")
	}
	modes := cfg.AgentModes(root)
	if err := fileutil.MkdirAllExact(root, modes.Dir); err != nil {
		return "", nil, fmt.Errorf("folder for an isolated CLI call: %w", err)
	}
	dir, err := os.MkdirTemp(root, taskTempPrefix+agentID+"-")
	if err != nil {
		return "", nil, fmt.Errorf("folder for an isolated CLI call: %w", err)
	}
	if err := os.Chmod(dir, modes.Dir); err != nil {
		return "", nil, fmt.Errorf("folder for an isolated CLI call: %w", errors.Join(err, os.RemoveAll(dir)))
	}
	return dir, func() {
		if err := os.RemoveAll(dir); err != nil {
			logger.WarnCF("agent", "Could not remove a task model's CLI folder", map[string]any{
				"agent_id": agentID, "path": dir, "error": err.Error(),
			})
		}
	}, nil
}

// audit records one task-model call: kind task_model under the agent, the
// model as the tool, the files written (or the error) as the summary.
func (h *taskModelHost) audit(agentID, kind, model, outcome, summary string) {
	store := audit.Default()
	if store == nil {
		return
	}
	details := map[string]any{"kind": kind, "model": model}
	if h.clone != "" {
		details["clone"] = h.clone
	}
	b, err := json.Marshal(details)
	if err != nil {
		b = []byte(`{}`)
	}
	store.Record(audit.Event{
		Kind:    audit.KindTaskModel,
		Agent:   agentID,
		Tool:    kind,
		Summary: summary,
		Details: string(b),
		Outcome: outcome,
	})
}
