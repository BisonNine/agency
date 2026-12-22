/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package voice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"go.bison9.com/agent/accounting"
	"go.bison9.com/agent/modelspec"
	"go.bison9.com/agent/spawnllm/speech"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/logger"
)

// Providers shared by the detection tests.
var (
	groqProvider       = modelspec.Provider{Name: "groq", Protocol: "openai-chat", BaseURL: "https://api.groq.com/openai/v1", APIKey: "sk-groq"}
	openAIProvider     = modelspec.Provider{Name: "openai", Protocol: "openai-chat", BaseURL: "https://api.openai.com/v1", APIKey: "sk-openai"}
	openRouterProvider = modelspec.Provider{Name: "my-openrouter", Protocol: "openai-chat", BaseURL: "https://openrouter.ai/api/v1", APIKey: "sk-or"}
	customProvider     = modelspec.Provider{Name: "local-whisper", Protocol: "openai-chat", BaseURL: "https://stt.example.com/v1", APIKey: "sk-local"}
)

// sttModel is a model_list entry named alias on provider with model id model.
func sttModel(alias, provider, model string) modelspec.Model {
	return modelspec.Model{ModelName: alias, Provider: provider, Model: model, Enabled: true}
}

// sttConfig is a config with the providers and models given and the named
// models in the Transcription list, in that order.
func sttConfig(providers []modelspec.Provider, models []modelspec.Model, stt ...string) *config.Config {
	cfg := &config.Config{Providers: providers, Models: models}
	for _, name := range stt {
		cfg.TaskModels.STTModels = append(cfg.TaskModels.STTModels, config.TaskModelRef{Model: name})
	}
	return cfg
}

func TestDetectTranscriber(t *testing.T) {
	allModels := []modelspec.Model{
		sttModel("whisper-openai", "openai", "whisper-1"),
		sttModel("whisper-or", "my-openrouter", "openai/whisper-large-v3"),
		sttModel("whisper-groq", "groq", "whisper-large-v3"),
		sttModel("whisper-local", "local-whisper", "whisper-1"),
	}
	allProviders := []modelspec.Provider{openAIProvider, openRouterProvider, groqProvider, customProvider}
	tests := []struct {
		name     string
		cfg      *config.Config
		wantNil  bool
		wantName string
	}{
		{
			name:    "no config",
			cfg:     &config.Config{},
			wantNil: true,
		},
		{
			// A model alone does not enable STT; only the Transcription tick does.
			name:    "a model not in Transcription does not enable STT",
			cfg:     sttConfig(allProviders, allModels),
			wantNil: true,
		},
		{
			name: "a model in other lists only is not used",
			cfg: func() *config.Config {
				c := sttConfig(allProviders, allModels)
				c.TaskModels.TextModels = []config.TaskModelRef{{Model: "whisper-groq"}}
				c.TaskModels.VisionModels = []config.TaskModelRef{{Model: "whisper-groq"}}
				return c
			}(),
			wantNil: true,
		},
		{
			name:     "the one listed model is used",
			cfg:      sttConfig(allProviders, allModels, "whisper-or"),
			wantName: "whisper-or",
		},
		{
			name: "the listed models form a fallback chain in list order",
			cfg:  sttConfig(allProviders, allModels, "whisper-or", "whisper-groq"),
			// fallbackTranscriber.Name() joins the chain in order.
			wantName: "whisper-or,whisper-groq",
		},
		{
			name:     "page order wins over model_list order",
			cfg:      sttConfig(allProviders, allModels, "whisper-groq", "whisper-openai"),
			wantName: "whisper-groq,whisper-openai",
		},
		{
			name:     "a model on an unknown host is used",
			cfg:      sttConfig(allProviders, allModels, "whisper-local"),
			wantName: "whisper-local",
		},
		{
			name: "every enabled entry of a load-balanced model joins the chain",
			cfg: sttConfig(allProviders, []modelspec.Model{
				sttModel("whisper", "groq", "whisper-large-v3"),
				sttModel("whisper", "openai", "whisper-1"),
			}, "whisper"),
			wantName: "whisper,whisper",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr := DetectTranscriber(tc.cfg)
			if tc.wantNil {
				if tr != nil {
					t.Errorf("DetectTranscriber() = %v, want nil", tr)
				}
				return
			}
			if tr == nil {
				t.Fatal("DetectTranscriber() = nil, want non-nil")
			}
			if got := tr.Name(); got != tc.wantName {
				t.Errorf("Name() = %q, want %q", got, tc.wantName)
			}
		})
	}
}

// A model that cannot be used is skipped, with its reason, and the next
// usable model is chosen alone rather than starting a chain with a broken one.
func TestDetectTranscriber_SkipsUnusableModels(t *testing.T) {
	providers := []modelspec.Provider{
		groqProvider,
		{Name: "no-key", Protocol: "openai-chat", BaseURL: "https://api.openai.com/v1"},
		{Name: "no-url", Protocol: "openai-chat", APIKey: "sk-x"},
		{Name: "cli", Protocol: "claude-cli"},
		{Name: "anthropic-api", Protocol: "anthropic", BaseURL: "https://api.anthropic.com/v1", APIKey: "sk-a"},
		{Name: "azure-api", Protocol: "azure", BaseURL: "https://example.openai.azure.com", APIKey: "sk-z"},
		{Name: "gemini-nokey", Protocol: modelspec.GeminiProtocol},
	}
	for _, tc := range []struct {
		name     string
		provider string
		wantSkip string
	}{
		{"provider not configured", "missing", "provider not configured"},
		{"provider name is case-sensitive", "Groq", "provider not configured"},
		{"provider without a key", "no-key", "provider has no API key"},
		{"provider without a base URL", "no-url", "provider has no base URL"},
		{"CLI provider", "cli", "provider protocol does not serve speech"},
		{"anthropic provider", "anthropic-api", "provider protocol does not serve speech"},
		{"azure provider", "azure-api", "provider protocol does not serve speech"},
		{"gemini without a key", "gemini-nokey", "provider has no API key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := sttConfig(providers, []modelspec.Model{
				sttModel("bad", tc.provider, "whisper-1"),
				sttModel("whisper-groq", "groq", "whisper-large-v3"),
			}, "bad", "whisper-groq")
			rec := &alertRecorder{}
			tr := DetectTranscriberWithAlerter(cfg, rec)
			if tr == nil || tr.Name() != "whisper-groq" {
				t.Fatalf("DetectTranscriber() = %v, want the groq transcriber alone", tr)
			}
			if len(rec.alerts) != 1 || !strings.Contains(rec.alerts[0].Description, "bad: "+tc.wantSkip+";") {
				t.Fatalf("alerts = %+v, want one naming %q", rec.alerts, tc.wantSkip)
			}
		})
	}
}

// A listed model that is missing from the model list, or disabled there, is
// skipped and the next listed model serves.
func TestDetectTranscriber_SkipsMissingModel(t *testing.T) {
	disabled := sttModel("off", "groq", "whisper-large-v3")
	disabled.Enabled = false
	cfg := sttConfig([]modelspec.Provider{groqProvider},
		[]modelspec.Model{disabled, sttModel("whisper-groq", "groq", "whisper-large-v3")},
		"gone", "off", "whisper-groq")
	rec := &alertRecorder{}
	tr := DetectTranscriberWithAlerter(cfg, rec)
	if tr == nil || tr.Name() != "whisper-groq" {
		t.Fatalf("DetectTranscriber() = %v, want the groq transcriber alone", tr)
	}
	// The missing model alerts; the disabled one is the operator's choice.
	if len(rec.alerts) != 1 || rec.alerts[0].EventID != "voice:config:gone" ||
		rec.alerts[0].Description != "gone: not on the Models page; voice messages are not transcribed by this model until it is fixed" {
		t.Fatalf("alerts = %+v, want one for gone only", rec.alerts)
	}
}

// A disabled STT model raises no alert even when it leaves transcription
// off; the status says why it is not used.
func TestDetectTranscriber_DisabledModelDoesNotAlert(t *testing.T) {
	off := sttModel("off", "groq", "whisper-large-v3")
	off.Enabled = false
	cfg := sttConfig([]modelspec.Provider{groqProvider}, []modelspec.Model{off}, "off")
	rec := &alertRecorder{}
	if tr := DetectTranscriberWithAlerter(cfg, rec); tr != nil {
		t.Fatalf("DetectTranscriber() = %v, want none", tr)
	}
	if len(rec.alerts) != 0 {
		t.Fatalf("alerts = %+v, want none", rec.alerts)
	}
	st := TranscriptionStatus(cfg)
	if len(st.Usable) != 0 || len(st.Unusable) != 1 || st.Unusable[0] != (UnusableModel{Model: "off", Reason: "disabled on the Models page"}) {
		t.Fatalf("status = %+v", st)
	}
}

// TranscriptionStatus is the transcriber's view, in page order, without a
// log line or an alert.
func TestTranscriptionStatus(t *testing.T) {
	logs := &logBuf{}
	restore := logger.RedirectForTest(logs)
	defer restore()
	cfg := sttConfig([]modelspec.Provider{groqProvider, {Name: "nokey", Protocol: "openai-chat", BaseURL: "https://x/v1"}},
		[]modelspec.Model{sttModel("a", "groq", "w"), sttModel("b", "nokey", "w")}, "b", "gone", "a")
	st := TranscriptionStatus(cfg)
	want := []UnusableModel{{"b", "provider has no API key"}, {"gone", "not on the Models page"}}
	if len(st.Usable) != 1 || st.Usable[0] != "a" || len(st.Unusable) != 2 || st.Unusable[0] != want[0] || st.Unusable[1] != want[1] {
		t.Fatalf("status = %+v", st)
	}
	if strings.Contains(logs.String(), "Speech model skipped") {
		t.Errorf("TranscriptionStatus logged: %s", logs.String())
	}
}

// logBuf collects log output.
type logBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// SpeechBackend picks the spawnllm client by protocol.
func TestSpeechBackend_ByProtocol(t *testing.T) {
	for _, tc := range []struct {
		p    modelspec.Provider
		want string
	}{
		{groqProvider, "*speech.OpenAI"},
		{openRouterProvider, "*speech.OpenAI"},
		{modelspec.Provider{Protocol: "openai-responses", BaseURL: "https://x/v1", APIKey: "k"}, "*speech.OpenAI"},
		{modelspec.Provider{Protocol: modelspec.GeminiProtocol, APIKey: "k"}, "*speech.Gemini"},
		{modelspec.Provider{Protocol: modelspec.ElevenLabsProtocol, APIKey: "k"}, "*speech.ElevenLabs"},
	} {
		c, problem := SpeechBackend(&tc.p)
		if problem != "" || fmt.Sprintf("%T", c) != tc.want {
			t.Errorf("SpeechBackend(%s) = %T, %q; want %s", tc.p.Protocol, c, problem, tc.want)
		}
	}
}

// fakeSTT serves OpenAI-style multipart and OpenRouter-style JSON
// transcriptions, recording what it was sent.
func fakeSTT(t *testing.T, text string) (*httptest.Server, *[]string) {
	t.Helper()
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path+" "+r.Header.Get("Authorization")+" "+r.Header.Get("Content-Type"))
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"text": text, "language": "en", "duration": 1.5}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

// The endpoint and key come from the model's provider, the model id from the
// model_list entry; the file goes up as a multipart upload.
func TestTranscribe_ThroughSpawnllm(t *testing.T) {
	srv, seen := fakeSTT(t, "hello world")
	audioPath := filepath.Join(t.TempDir(), "clip.ogg")
	if err := os.WriteFile(audioPath, []byte("fake-audio-data"), 0o600); err != nil {
		t.Fatal(err)
	}
	prov := modelspec.Provider{Name: "local", Protocol: "openai-chat", BaseURL: srv.URL + "/v1", APIKey: "sk-test"}
	cfg := sttConfig([]modelspec.Provider{prov}, []modelspec.Model{sttModel("fast-stt", "local", "whisper-large-v3-turbo")}, "fast-stt")
	tr := DetectTranscriber(cfg)
	if tr == nil || tr.Name() != "fast-stt" {
		t.Fatalf("DetectTranscriber() = %v", tr)
	}
	resp, err := tr.Transcribe(context.Background(), testIdentity, AudioFile{Path: audioPath})
	if err != nil {
		t.Fatalf("Transcribe() error: %v", err)
	}
	if resp.Text != "hello world" || resp.Language != "en" {
		t.Errorf("result = %+v", resp)
	}
	if len(*seen) != 1 || !strings.HasPrefix((*seen)[0], "/v1/audio/transcriptions Bearer sk-test multipart/form-data") {
		t.Errorf("requests = %v", *seen)
	}
	if _, err := tr.Transcribe(context.Background(), testIdentity, AudioFile{Path: filepath.Join(t.TempDir(), "nonexistent.ogg")}); err == nil {
		t.Error("a missing file transcribed")
	}
}

// stubTranscriber is a Transcriber whose result is fixed for tests.
type stubTranscriber struct {
	name string
	text string
	err  error
}

func (s stubTranscriber) Name() string { return s.name }
func (s stubTranscriber) Transcribe(context.Context, accounting.Identity, AudioFile) (*TranscriptionResponse, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &TranscriptionResponse{Text: s.text}, nil
}

func TestFallbackTranscriber(t *testing.T) {
	t.Run("uses next when first errors", func(t *testing.T) {
		f := &fallbackTranscriber{transcribers: []Transcriber{
			stubTranscriber{name: "a", err: errors.New("boom")},
			stubTranscriber{name: "b", text: "from b"},
		}}
		got, err := f.Transcribe(context.Background(), testIdentity, AudioFile{Path: "x"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Text != "from b" {
			t.Errorf("Text = %q, want %q", got.Text, "from b")
		}
	})

	t.Run("empty transcript is a success, not a fallback trigger", func(t *testing.T) {
		f := &fallbackTranscriber{transcribers: []Transcriber{
			stubTranscriber{name: "a", text: ""}, // silence
			stubTranscriber{name: "b", text: "should not reach"},
		}}
		got, err := f.Transcribe(context.Background(), testIdentity, AudioFile{Path: "x"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Text != "" {
			t.Errorf("Text = %q, want empty (first transcriber wins)", got.Text)
		}
	})

	t.Run("returns last error when all fail", func(t *testing.T) {
		f := &fallbackTranscriber{transcribers: []Transcriber{
			stubTranscriber{name: "a", err: errors.New("first")},
			stubTranscriber{name: "b", err: errors.New("last")},
		}}
		_, err := f.Transcribe(context.Background(), testIdentity, AudioFile{Path: "x"})
		if err == nil || err.Error() != "last" {
			t.Errorf("err = %v, want %q", err, "last")
		}
	})
}

// The upload's name and type: the file's own name and type when it has
// them, else what the path's extension says.
func TestAudioFileUpload(t *testing.T) {
	for _, tc := range []struct {
		in         AudioFile
		name, kind string
	}{
		{AudioFile{Path: "/m/file_3", Filename: "file_3.oga", ContentType: "audio/ogg"}, "file_3.oga", "audio/ogg"},
		{AudioFile{Path: "/m/file_3", Filename: "voice", ContentType: "Audio/OGG; codecs=opus"}, "voice", "audio/ogg"},
		{AudioFile{Path: "/m/clip.mp3"}, "clip.mp3", "audio/mpeg"},
		{AudioFile{Path: "/m/x.oga", Filename: "voice", ContentType: "application/octet-stream"}, "x.oga", "audio/ogg"},
		{AudioFile{Path: "/m/x", Filename: "note.m4a"}, "note.m4a", "audio/mp4"},
		{AudioFile{Path: "/m/x"}, "x", ""},
	} {
		if name, kind := tc.in.upload(); name != tc.name || kind != tc.kind {
			t.Errorf("upload(%+v) = %q, %q; want %q, %q", tc.in, name, kind, tc.name, tc.kind)
		}
	}
}

// A Telegram voice note (.oga) stored under a path without an extension
// reaches OpenRouter as input_audio format "ogg".
func TestTranscribe_OGAVoiceNoteToOpenRouter(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(`{"text":"heard"}`)); err != nil {
			return
		}
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "file_3")
	if err := os.WriteFile(path, []byte("OggS"), 0o600); err != nil {
		t.Fatal(err)
	}
	tr := NewTranscriber("or", "openai/whisper-1",
		speech.NewOpenAI(srv.URL, "k", speech.WithTranscriptionAPI(speech.TranscriptionInputAudio)), nil)
	res, err := tr.Transcribe(context.Background(), testIdentity, AudioFile{Path: path, Filename: "file_3.oga", ContentType: "audio/ogg"})
	if err != nil || res.Text != "heard" {
		t.Fatalf("Transcribe = %+v, %v", res, err)
	}
	audio, ok := body["input_audio"].(map[string]any)
	if !ok || audio["format"] != "ogg" {
		t.Errorf("input_audio = %v, want format ogg", body["input_audio"])
	}
}

// config.SpeechNeedsVoice says, by protocol, which speech backends need a
// voice. It must match the backends SpeechBackend really chooses: each one,
// for every protocol, is asked to speak with no voice; a backend that needs
// one refuses before sending anything, one that does not sends the request.
// A protocol with no speech backend needs no voice.
func TestSpeechNeedsVoice_MatchesBackends(t *testing.T) {
	var mu sync.Mutex
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		http.Error(w, "test server", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	sent := func() int {
		mu.Lock()
		defer mu.Unlock()
		return hits
	}
	backends := 0
	for _, protocol := range modelspec.Protocols() {
		p := modelspec.Provider{Name: "p", Protocol: protocol, BaseURL: srv.URL, APIKey: "k"}
		backend, problem := SpeechBackendWith(&p, speech.WithHTTPClient(srv.Client()))
		if problem != "" {
			if config.SpeechNeedsVoice(protocol) {
				t.Errorf("%s has no speech backend (%s) but SpeechNeedsVoice says it needs a voice", protocol, problem)
			}
			continue
		}
		backends++
		before := sent()
		_, err := backend.Synthesize(t.Context(), testIdentity, &speech.SynthesizeRequest{Model: "m", Text: "Hello Bob"})
		refused := sent() == before
		if err == nil {
			t.Fatalf("%s: speech against the failing test server succeeded", protocol)
		}
		if refused && !strings.Contains(err.Error(), "voice is required") {
			t.Errorf("%s: refused before sending for another reason: %v", protocol, err)
		}
		if got := config.SpeechNeedsVoice(protocol); got != refused {
			t.Errorf("SpeechNeedsVoice(%s) = %v, but the backend refused a call with no voice: %v (%v)", protocol, got, refused, err)
		}
		if refused {
			before = sent()
			_, _ = backend.Synthesize(t.Context(), testIdentity, &speech.SynthesizeRequest{Model: "m", Text: "Hello Bob", Voice: "v"}) //nolint:errcheck // only whether it was sent matters
			if sent() == before {
				t.Errorf("%s: a call with a voice was not sent either", protocol)
			}
		}
	}
	if backends < 3 {
		t.Errorf("only %d protocols have a speech backend; want OpenAI-style, Gemini and ElevenLabs at least", backends)
	}
}
