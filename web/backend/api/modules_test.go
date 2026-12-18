/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"go.bison9.com/agency/app"
	"go.bison9.com/agency/config"
)

func setupModulesEnv(t *testing.T) (string, *http.ServeMux, *int) {
	t.Helper()
	configPath := setupTestEnv(t)
	reloads := 0
	h := NewHandler(configPath)
	h.SetReloadTrigger(func() error { reloads++; return nil })
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	return configPath, mux, &reloads
}

func serveModules(mux *http.ServeMux, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	return rec
}

func decodeModules(t *testing.T, rec *httptest.ResponseRecorder) map[string]moduleState {
	t.Helper()
	var got modulesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode %s: %v", rec.Body.String(), err)
	}
	out := map[string]moduleState{}
	for _, m := range got.Modules {
		out[m.ID] = m
	}
	if len(out) != len(got.Modules) {
		t.Fatalf("a module is listed twice: %s", rec.Body.String())
	}
	return out
}

// GET lists every module of app.ModuleList, in its order, with its name,
// description, default and state. With no modules block each is at its
// default.
func TestHandleGetModules(t *testing.T) {
	_, mux, _ := setupModulesEnv(t)
	rec := serveModules(mux, http.MethodGet, "/api/modules", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var got modulesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	list := app.ModuleList()
	if len(got.Modules) != len(list) {
		t.Fatalf("modules = %d, want %d", len(got.Modules), len(list))
	}
	for i, mod := range list {
		g := got.Modules[i]
		if g.ID != mod.ID || g.Name != mod.Name || g.Description != mod.Description || g.Default != mod.Default || g.Enabled != mod.Default {
			t.Errorf("module %d = %+v, want %+v at its default", i, g, mod)
		}
	}
}

// PUT turns one module off and on again: the config file holds the switch,
// the other module is untouched, the gateway is reloaded for each change and
// not for a request that changes nothing.
func TestHandleSetModule_OffAndOn(t *testing.T) {
	configPath, mux, reloads := setupModulesEnv(t)

	rec := serveModules(mux, http.MethodPut, "/api/modules/forum", `{"enabled": false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("off: status = %d, body=%s", rec.Code, rec.Body.String())
	}
	got := decodeModules(t, rec)
	if got["forum"].Enabled || !got["maestro"].Enabled {
		t.Fatalf("after forum off = %+v", got)
	}
	if *reloads != 1 {
		t.Fatalf("reloads after off = %d, want 1", *reloads)
	}
	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ModuleEnabled(app.ModuleForum) || !cfg.ModuleEnabled(app.ModuleMaestro) {
		t.Fatalf("config after forum off: %+v", cfg.Modules)
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Modules map[string]bool `json:"modules"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if on, ok := doc.Modules["forum"]; !ok || on {
		t.Fatalf("config.json modules = %v, want forum written as false", doc.Modules)
	}
	if got := decodeModules(t, serveModules(mux, http.MethodGet, "/api/modules", "")); got["forum"].Enabled {
		t.Fatal("GET after off still reports forum on")
	}

	// The same value again changes nothing and reloads nothing.
	rec = serveModules(mux, http.MethodPut, "/api/modules/forum", `{"enabled": false}`)
	if rec.Code != http.StatusOK || decodeModules(t, rec)["forum"].Enabled {
		t.Fatalf("off again: status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if *reloads != 1 {
		t.Fatalf("reloads after an unchanged request = %d, want 1", *reloads)
	}

	rec = serveModules(mux, http.MethodPut, "/api/modules/forum", `{"enabled": true}`)
	if rec.Code != http.StatusOK || !decodeModules(t, rec)["forum"].Enabled {
		t.Fatalf("on: status = %d, body=%s", rec.Code, rec.Body.String())
	}
	cfg, err = config.LoadConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.ModuleEnabled(app.ModuleForum) {
		t.Fatal("config after forum on again: still off")
	}
	if *reloads != 2 {
		t.Fatalf("reloads after on = %d, want 2", *reloads)
	}
}

// An unknown module is 404; a body without a boolean "enabled" is refused;
// neither changes the config.
func TestHandleSetModule_Refusals(t *testing.T) {
	configPath, mux, reloads := setupModulesEnv(t)
	before, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, body string
		want       int
	}{
		{"/api/modules/nosuch", `{"enabled": false}`, http.StatusNotFound},
		{"/api/modules/fusion", `{"enabled": false}`, http.StatusNotFound},
		{"/api/modules/forum", `{}`, http.StatusBadRequest},
		{"/api/modules/forum", `{"enabled": "no"}`, http.StatusBadRequest},
		{"/api/modules/forum", `{"enabled": false, "extra": 1}`, http.StatusBadRequest},
		{"/api/modules/forum", `not json`, http.StatusBadRequest},
	} {
		if rec := serveModules(mux, http.MethodPut, tc.path, tc.body); rec.Code != tc.want {
			t.Errorf("PUT %s %s: status = %d, want %d (%s)", tc.path, tc.body, rec.Code, tc.want, rec.Body.String())
		}
	}
	after, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("a refused request changed config.json")
	}
	if *reloads != 0 {
		t.Errorf("reloads = %d, want 0", *reloads)
	}
}
