/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package voice

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tenebris-tech/alerter"
	"go.bison9.com/agent/modelspec"
	"go.bison9.com/agent/spawnllm/speech"

	"go.bison9.com/agency/config"
)

// TestDetectTranscriber_AlertsOnUnusableBackend: a Transcription model that
// cannot be used raises one alert keyed by its name, urgent when it leaves no
// usable model and normal when another one serves; a model not in that
// list raises none.
func TestDetectTranscriber_AlertsOnUnusableBackend(t *testing.T) {
	models := []modelspec.Model{
		{ModelName: "alice-stt", Provider: "missing", Model: "whisper-1", Enabled: true},
		{ModelName: "whisper-groq", Provider: "groq", Model: "whisper-large-v3", Enabled: true},
	}
	tests := []struct {
		name         string
		task         config.TaskModelsConfig
		wantAlert    bool
		wantPriority int
	}{
		{
			name:         "only model unusable",
			task:         config.TaskModelsConfig{STTModels: []config.TaskModelRef{{Model: "alice-stt"}}},
			wantAlert:    true,
			wantPriority: alerter.Normal,
		},
		{
			name:         "another model usable",
			task:         config.TaskModelsConfig{STTModels: []config.TaskModelRef{{Model: "alice-stt"}, {Model: "whisper-groq"}}},
			wantAlert:    true,
			wantPriority: alerter.Normal,
		},
		{
			name: "model not in Transcription",
			task: config.TaskModelsConfig{TextModels: []config.TaskModelRef{{Model: "alice-stt"}}, STTModels: []config.TaskModelRef{{Model: "whisper-groq"}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &alertRecorder{}
			cfg := &config.Config{
				Providers:  []modelspec.Provider{groqProvider},
				Models:     models,
				TaskModels: tt.task,
			}
			DetectTranscriberWithAlerter(cfg, rec)
			if !tt.wantAlert {
				if len(rec.alerts) != 0 {
					t.Fatalf("want no alert, got %+v", rec.alerts)
				}
				return
			}
			if len(rec.alerts) != 1 {
				t.Fatalf("want one alert, got %+v", rec.alerts)
			}
			a := rec.alerts[0]
			want := alerter.Alert{
				Priority:    tt.wantPriority,
				Title:       "Speech backend not usable",
				Description: "alice-stt: provider not configured; voice messages are not transcribed by this model until it is fixed",
				EventID:     "voice:config:alice-stt",
			}
			if a != want {
				t.Fatalf("got %+v, want %+v", a, want)
			}
		})
	}
}

type alertRecorder struct {
	mu     sync.Mutex
	alerts []alerter.Alert
}

func (r *alertRecorder) Send(a alerter.Alert) {
	r.mu.Lock()
	r.alerts = append(r.alerts, a)
	r.mu.Unlock()
}
func (r *alertRecorder) Normal(string, string, ...string)    {}
func (r *alertRecorder) Urgent(string, string, ...string)    {}
func (r *alertRecorder) Emergency(string, string, ...string) {}
func (r *alertRecorder) Close(context.Context) error         { return nil }

// statusServer answers every request with the given status and body.
func statusServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, body, status)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// freshRejections starts a test, or a case of one, with no model's refusal
// already alerted: that state is process-wide (rejections).
func freshRejections(t *testing.T) {
	t.Helper()
	rejections.ResolveAll()
	t.Cleanup(func() { rejections.ResolveAll() })
}

// TestTranscribe_AlertsOnRejection: a 401/402/403 from the API raises one high
// alert keyed by the provider (credentials or credit, so every later request
// fails the same way); a 500 is a per-request failure and raises none. Both
// transcriber protocols behave the same way.
func TestTranscribe_AlertsOnRejection(t *testing.T) {
	audioPath := filepath.Join(t.TempDir(), "clip.ogg")
	if err := os.WriteFile(audioPath, []byte("fake-audio-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	longBody := strings.Repeat("é", 300)

	// One model on an OpenAI-style host and one on OpenRouter (whose JSON
	// body spawnllm picks by host): both alert the same way.
	build := map[string]func(base string, a alerter.Alerter) Transcriber{
		"groq": func(base string, a alerter.Alerter) Transcriber {
			return NewTranscriber("groq", "whisper-1", speech.NewOpenAI(base, "sk-bad"), a)
		},
		"openrouter": func(base string, a alerter.Alerter) Transcriber {
			return NewTranscriber("openrouter", "openai/whisper-1",
				speech.NewOpenAI(base, "sk-bad", speech.WithTranscriptionAPI(speech.TranscriptionInputAudio)), a)
		},
	}

	for provider, newTranscriber := range build {
		t.Run(provider, func(t *testing.T) {
			rec := &alertRecorder{}
			for _, status := range []int{http.StatusInternalServerError, http.StatusTooManyRequests} {
				tr := newTranscriber(statusServer(t, status, "later").URL, rec)
				if _, err := tr.Transcribe(context.Background(), testIdentity, AudioFile{Path: audioPath}); err == nil {
					t.Fatalf("status %d must fail", status)
				}
			}
			if len(rec.alerts) != 0 {
				t.Fatalf("transient statuses must not alert, got %+v", rec.alerts)
			}

			for _, status := range []int{http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden} {
				freshRejections(t)
				rec := &alertRecorder{}
				tr := newTranscriber(statusServer(t, status, longBody).URL, rec)
				if _, err := tr.Transcribe(context.Background(), testIdentity, AudioFile{Path: audioPath}); err == nil {
					t.Fatalf("status %d must fail", status)
				}
				if len(rec.alerts) != 1 {
					t.Fatalf("status %d must alert once, got %+v", status, rec.alerts)
				}
				a := rec.alerts[0]
				if a.Priority != alerter.Normal || a.Title != "Voice transcription rejected" || a.EventID != "voice:"+provider {
					t.Fatalf("status %d: want high alert keyed by provider, got %+v", status, a)
				}
				if !strings.HasPrefix(a.Description, provider+": status ") {
					t.Fatalf("status %d: description must name the provider and status, got %q", status, a.Description)
				}
				if n := len([]rune(a.Details)); n != 200 {
					t.Fatalf("status %d: details must be trimmed to 200 runes, got %d", status, n)
				}
			}
		})
	}
}

// TestTranscribe_RejectionAlertsOncePerOutage: every voice message meets the
// same refused key, but only the first alerts, also across the rebuild a
// config reload does; a transcription that works ends that, so a later
// refusal alerts again; another model's refusal is its own.
func TestTranscribe_RejectionAlertsOncePerOutage(t *testing.T) {
	freshRejections(t)
	audioPath := filepath.Join(t.TempDir(), "clip.ogg")
	if err := os.WriteFile(audioPath, []byte("fake-audio-data"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := &alertRecorder{}
	refused := statusServer(t, http.StatusUnauthorized, "bad key")
	working := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if _, err := w.Write([]byte(`{"text":"hello"}`)); err != nil {
			t.Errorf("write the transcription: %v", err)
		}
	}))
	t.Cleanup(working.Close)
	transcribe := func(model, base string) error {
		t.Helper()
		// A new transcriber each time, as after a config reload.
		tr := NewTranscriber(model, "whisper-1", speech.NewOpenAI(base, "sk"), rec)
		_, err := tr.Transcribe(context.Background(), testIdentity, AudioFile{Path: audioPath})
		return err
	}

	for range 5 {
		if err := transcribe("groq", refused.URL); err == nil {
			t.Fatal("a 401 transcribed")
		}
	}
	if len(rec.alerts) != 1 || rec.alerts[0].EventID != "voice:groq" {
		t.Fatalf("five refused messages must raise one alert, got %+v", rec.alerts)
	}

	if err := transcribe("other", refused.URL); err == nil {
		t.Fatal("a 401 transcribed")
	}
	if len(rec.alerts) != 2 || rec.alerts[1].EventID != "voice:other" {
		t.Fatalf("another model's refusal is its own alert, got %+v", rec.alerts)
	}

	if err := transcribe("groq", working.URL); err != nil {
		t.Fatalf("working server: %v", err)
	}
	if err := transcribe("groq", refused.URL); err == nil {
		t.Fatal("a 401 transcribed")
	}
	if len(rec.alerts) != 3 || rec.alerts[2].EventID != "voice:groq" || strings.Contains(rec.alerts[2].Description, "ongoing") {
		t.Fatalf("a refusal after a transcription that worked must alert as new, got %+v", rec.alerts)
	}
}

// TestTranscribe_NoAlerterDoesNotCount: a refusal nobody could hear is not
// the first alert.
func TestTranscribe_NoAlerterDoesNotCount(t *testing.T) {
	freshRejections(t)
	audioPath := filepath.Join(t.TempDir(), "clip.ogg")
	if err := os.WriteFile(audioPath, []byte("fake-audio-data"), 0o600); err != nil {
		t.Fatal(err)
	}
	refused := statusServer(t, http.StatusUnauthorized, "bad key")
	quiet := NewTranscriber("groq", "whisper-1", speech.NewOpenAI(refused.URL, "sk"), nil)
	if _, err := quiet.Transcribe(context.Background(), testIdentity, AudioFile{Path: audioPath}); err == nil {
		t.Fatal("a 401 transcribed")
	}

	rec := &alertRecorder{}
	heard := NewTranscriber("groq", "whisper-1", speech.NewOpenAI(refused.URL, "sk"), rec)
	if _, err := heard.Transcribe(context.Background(), testIdentity, AudioFile{Path: audioPath}); err == nil {
		t.Fatal("a 401 transcribed")
	}
	if len(rec.alerts) != 1 {
		t.Fatalf("the first refusal with an alerter must alert, got %+v", rec.alerts)
	}
}

// Gemini answers a bad key with 400 and API_KEY_INVALID: that alerts like
// a 401; any other 400 does not.
func TestTranscribe_AlertsOnGeminiKeyInvalid(t *testing.T) {
	audioPath := filepath.Join(t.TempDir(), "clip.ogg")
	if err := os.WriteFile(audioPath, []byte("fake-audio-data"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		body  string
		alert bool
	}{
		{`{"error":{"code":400,"message":"API key not valid.","status":"INVALID_ARGUMENT","details":[{"reason":"API_KEY_INVALID"}]}}`, true},
		{`{"error":{"code":400,"message":"Invalid audio."}}`, false},
	} {
		freshRejections(t)
		rec := &alertRecorder{}
		srv := statusServer(t, http.StatusBadRequest, tc.body)
		tr := NewTranscriber("gemini-stt", "gemini-2.5-flash", speech.NewGemini(srv.URL, "bad"), rec)
		if _, err := tr.Transcribe(context.Background(), testIdentity, AudioFile{Path: audioPath}); err == nil {
			t.Fatal("a 400 transcribed")
		}
		if got := len(rec.alerts) == 1; got != tc.alert {
			t.Errorf("body %s: alerts = %+v, want alert %v", tc.body, rec.alerts, tc.alert)
		}
		if tc.alert && rec.alerts[0].EventID != "voice:gemini-stt" {
			t.Errorf("alert = %+v", rec.alerts[0])
		}
	}
}
