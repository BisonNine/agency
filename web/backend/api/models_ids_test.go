/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"go.bison9.com/agent/modelspec"

	"go.bison9.com/agency/config"
)

// A model's id is the store's: an added model gets one whatever the request
// says, an edit (a rename included) keeps it whatever the request says, the
// models list does not show it, and a full config save that leaves it out
// keeps it.
func TestModelIDs_KeptThroughTheAPI(t *testing.T) {
	p, mux := providerMux(t)
	rec := serve(mux, http.MethodPost, "/api/models", `{"id":"000000","model_name":"Bob's model","model":"gpt-4o-mini","provider":"openai","enabled":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("add = %d %q", rec.Code, rec.Body.String())
	}
	cfg := loadSaved(t, p)
	added := cfg.Models[len(cfg.Models)-1]
	if !config.ValidModelID(added.ID) || added.ID == "000000" {
		t.Fatalf("added model id = %q, want one the store assigned", added.ID)
	}
	idx := len(cfg.Models) - 1

	rec = serve(mux, http.MethodPut, "/api/models/"+itoa(int64(idx)), `{"id":"111111","model_name":"Renamed","model":"gpt-4o-mini","provider":"openai","enabled":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("update = %d %q", rec.Code, rec.Body.String())
	}
	if got := loadSaved(t, p).Models[idx]; got.ID != added.ID || got.ModelName != "Renamed" {
		t.Fatalf("after rename: %+v, want id %q kept", got, added.ID)
	}

	if rec = serve(mux, http.MethodGet, "/api/models", ""); strings.Contains(rec.Body.String(), added.ID) || strings.Contains(rec.Body.String(), `"id"`) {
		t.Fatalf("models list shows the id: %s", rec.Body.String())
	}

	rec = serve(mux, http.MethodGet, "/api/config", "")
	body := strings.ReplaceAll(rec.Body.String(), `"id": "`+added.ID+`",`, "")
	body = strings.ReplaceAll(body, `"id":"`+added.ID+`",`, "")
	if strings.Contains(body, added.ID) {
		t.Fatal("test setup: the id was not removed from the config body")
	}
	if rec = serve(mux, http.MethodPut, "/api/config", body); rec.Code != http.StatusOK {
		t.Fatalf("PUT config = %d %q", rec.Code, rec.Body.String())
	}
	if got := loadSaved(t, p).Models[idx].ID; got != added.ID {
		t.Fatalf("full save without the id: id %q, want %q", got, added.ID)
	}
}

// A full config save that gives a model a malformed id is refused.
func TestUpdateConfig_RefusesMalformedModelID(t *testing.T) {
	_, mux := providerMux(t)
	rec := serve(mux, http.MethodPut, "/api/config", `{
		"agents": {"defaults": {"models": ["custom-default"]}, "list": [{"id": "main", "name": "Alice", "default": true}]},
		"providers": [{"name": "openai", "protocol": "openai-chat", "base_url": "https://api.openai.com/v1", "api_key": "sk-default"}],
		"models": [{"id": "XYZ", "model_name": "custom-default", "model": "gpt-4o", "provider": "openai", "enabled": true}]
	}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `id \"XYZ\" is not 6 lowercase hexadecimal characters`) {
		t.Fatalf("PUT = %d %q, want 400 naming the id", rec.Code, rec.Body.String())
	}
}

// A full config save that copies a model entry with its id (a client that
// clones an entry it read) gets a new id for the copy; the original keeps
// its own.
func TestPatchConfig_CopiedModelGetsNewID(t *testing.T) {
	p, mux := providerMux(t)
	if rec := serve(mux, http.MethodPut, "/api/models/0", `{"enabled":true}`); rec.Code != http.StatusOK {
		t.Fatalf("save = %d %q", rec.Code, rec.Body.String())
	}
	orig := loadSaved(t, p).Models[0]
	if !config.ValidModelID(orig.ID) {
		t.Fatalf("model has no id: %+v", orig)
	}
	copied := orig
	copied.ModelName = "Bob's copy"
	body, err := json.Marshal(map[string]any{"models": []modelspec.Model{orig, copied}})
	if err != nil {
		t.Fatal(err)
	}
	if rec := serve(mux, http.MethodPatch, "/api/config", string(body)); rec.Code != http.StatusOK {
		t.Fatalf("PATCH = %d %q", rec.Code, rec.Body.String())
	}
	got := loadSaved(t, p).Models
	if len(got) != 2 || got[0].ID != orig.ID || !config.ValidModelID(got[1].ID) || got[1].ID == orig.ID {
		t.Fatalf("models after the copy: %+v; want %q kept and a new id for the copy", got, orig.ID)
	}
}
