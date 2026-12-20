/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package api

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"go.bison9.com/agent/modelspec"

	"go.bison9.com/agency/config"
)

// seedDuplicate writes a second model named custom-default (the name the
// agents' default chain uses), as an older release allowed, and returns the
// mux. models[0] is the entry in use; models[1] never ran.
func seedDuplicate(t *testing.T) (string, *http.ServeMux) {
	t.Helper()
	p, mux := providerMux(t)
	cfg := loadSaved(t, p)
	cfg.Models = append(cfg.Models, modelspec.Model{
		ModelName: "custom-default", Model: "gpt-4o-mini", Provider: "openai", Enabled: true,
	})
	if err := config.SaveConfig(p, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	return p, mux
}

// Adding a model under a name another model has is refused, the name compared
// once trimmed, and nothing is saved.
func TestAddModel_RefusesDuplicateName(t *testing.T) {
	p, mux := providerMux(t)
	for _, name := range []string{"custom-default", " custom-default "} {
		rec := serve(mux, http.MethodPost, "/api/models", `{"model_name":"`+name+`","model":"gpt-4o-mini","provider":"openai","enabled":true}`)
		want := `Validation error: model name \"` + name + `\" already in use`
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("add %q = %d %q, want 400 containing %q", name, rec.Code, rec.Body.String(), want)
		}
	}
	if cfg := loadSaved(t, p); len(cfg.Models) != 1 {
		t.Fatalf("refused adds changed the models: %+v", cfg.Models)
	}
	// A name differing only in case is another model.
	if rec := serve(mux, http.MethodPost, "/api/models", `{"model_name":"Custom-Default","model":"gpt-4o-mini","provider":"openai","enabled":true}`); rec.Code != http.StatusOK {
		t.Fatalf("add Custom-Default = %d %q, want 200", rec.Code, rec.Body.String())
	}
}

// A full config save (PUT /api/config, the raw editor and import) that holds
// two models with one name is refused, naming the name, and nothing is saved.
func TestUpdateConfig_RefusesDuplicateModelNames(t *testing.T) {
	p, mux := providerMux(t)
	before := loadSaved(t, p)
	rec := serve(mux, http.MethodPut, "/api/config", `{
		"agents": {
			"defaults": {"models": ["custom-default"]},
			"list": [{"id": "main", "name": "Alice", "default": true}]
		},
		"providers": [{"name": "openai", "protocol": "openai-chat", "base_url": "https://api.openai.com/v1", "api_key": "sk-default"}],
		"models": [
			{"model_name": "custom-default", "model": "gpt-4o", "provider": "openai", "enabled": true},
			{"model_name": "custom-default", "model": "gpt-4o-mini", "provider": "openai", "enabled": true}
		]
	}`)
	want := `models[1]: duplicate model name \"custom-default\": models[0] already has it`
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), want) {
		t.Fatalf("PUT = %d %q, want 400 containing %q", rec.Code, rec.Body.String(), want)
	}
	if after := loadSaved(t, p); len(after.Models) != len(before.Models) {
		t.Fatalf("refused save changed the models: %+v", after.Models)
	}
}

// In an older config with a repeated name, renaming the entry that never ran
// leaves the references with the one that does; renaming the one in use
// takes them along. Renaming onto the other's name is refused.
func TestUpdateModel_RenameRepeatedName(t *testing.T) {
	t.Run("the unused entry", func(t *testing.T) {
		p, mux := seedDuplicate(t)
		if rec := serve(mux, http.MethodPut, "/api/models/1", `{"model_name":"spare"}`); rec.Code != http.StatusOK {
			t.Fatalf("rename = %d %q", rec.Code, rec.Body.String())
		}
		cfg := loadSaved(t, p)
		if cfg.Models[0].ModelName != "custom-default" || cfg.Models[1].ModelName != "spare" {
			t.Fatalf("models = %+v", cfg.Models)
		}
		if got := cfg.Agents.Defaults.Models; !slices.Equal(got, []string{"custom-default"}) {
			t.Fatalf("default chain = %v, want [custom-default]", got)
		}
	})
	t.Run("the entry in use", func(t *testing.T) {
		p, mux := seedDuplicate(t)
		if rec := serve(mux, http.MethodPut, "/api/models/0", `{"model_name":"main-model"}`); rec.Code != http.StatusOK {
			t.Fatalf("rename = %d %q", rec.Code, rec.Body.String())
		}
		cfg := loadSaved(t, p)
		if got := cfg.Agents.Defaults.Models; !slices.Equal(got, []string{"main-model"}) {
			t.Fatalf("default chain = %v, want [main-model]", got)
		}
	})
	t.Run("onto a taken name", func(t *testing.T) {
		p, mux := seedDuplicate(t)
		if rec := serve(mux, http.MethodPost, "/api/models", `{"model_name":"other","model":"gpt-4o","provider":"openai","enabled":true}`); rec.Code != http.StatusOK {
			t.Fatalf("add other = %d %q", rec.Code, rec.Body.String())
		}
		rec := serve(mux, http.MethodPut, "/api/models/1", `{"model_name":"other"}`)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `model name \"other\" already in use`) {
			t.Fatalf("rename onto other = %d %q, want 400 already in use", rec.Code, rec.Body.String())
		}
		if cfg := loadSaved(t, p); cfg.Models[1].ModelName != "custom-default" {
			t.Fatalf("refused rename changed the model: %+v", cfg.Models[1])
		}
	})
}

// In an older config with a repeated name, the extra entry can be deleted
// although the name is referenced: the name stays defined.
func TestDeleteModel_RepeatedNameEntry(t *testing.T) {
	p, mux := seedDuplicate(t)
	if rec := serve(mux, http.MethodDelete, "/api/models/1", ""); rec.Code != http.StatusOK {
		t.Fatalf("delete = %d %q", rec.Code, rec.Body.String())
	}
	cfg := loadSaved(t, p)
	if len(cfg.Models) != 1 || cfg.Models[0].Model != "gpt-4o" {
		t.Fatalf("models = %+v, want the entry in use only", cfg.Models)
	}
	// The last one with the name is referenced again, so it stays.
	if rec := serve(mux, http.MethodDelete, "/api/models/0", ""); rec.Code != http.StatusConflict {
		t.Fatalf("delete last = %d %q, want 409", rec.Code, rec.Body.String())
	}
}
