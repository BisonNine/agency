/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"go.bison9.com/agency/app"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/utils"
)

// registerModuleRoutes binds the Modules page's endpoints.
func (h *Handler) registerModuleRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/modules", h.handleGetModules)
	mux.HandleFunc("PUT /api/modules/{id}", h.handleSetModule)
}

// moduleState is one module as the Modules page shows it. The page holds no
// list of its own: a module added to app.ModuleList appears here and so on
// the page.
type moduleState struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
	Default     bool   `json:"default"`
}

// modulesResponse is GET /api/modules and the answer to a change.
type modulesResponse struct {
	Modules []moduleState `json:"modules"`
}

func moduleStates(cfg *config.Config) modulesResponse {
	out := modulesResponse{Modules: []moduleState{}}
	for _, mod := range app.ModuleList() {
		out.Modules = append(out.Modules, moduleState{
			ID:          mod.ID,
			Name:        mod.Name,
			Description: mod.Description,
			Enabled:     cfg.ModuleEnabled(mod.ID),
			Default:     mod.Default,
		})
	}
	return out
}

// handleGetModules lists every module with its master switch.
//
//	GET /api/modules
func (h *Handler) handleGetModules(w http.ResponseWriter, _ *http.Request) {
	cfg, err := h.currentConfig()
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to load config: %v", err), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	encodeJSON(w, moduleStates(cfg))
}

// handleSetModule turns one module on or off for the whole install and
// reloads, so the agents gain or lose its tools at once. It answers with
// every module's state.
//
//	PUT /api/modules/{id}  {"enabled": true}
func (h *Handler) handleSetModule(w http.ResponseWriter, r *http.Request) {
	defer utils.CloseQuietly(r.Body)
	id := r.PathValue("id")
	if !app.IsModule(id) {
		writeJSON(w, http.StatusNotFound, map[string]any{"errors": []string{fmt.Sprintf("There is no module %q.", id)}})
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || body.Enabled == nil {
		writeValidationErrors(w, []string{`Send {"enabled": true} or {"enabled": false}.`})
		return
	}

	var after modulesResponse
	changed := false
	if err := h.updateConfig(r, func(cfg *config.Config) error {
		if cfg.ModuleEnabled(id) == *body.Enabled {
			after = moduleStates(cfg)
			return config.ErrUnchanged
		}
		next, err := cfg.Modules.With(id, *body.Enabled)
		if err != nil {
			return err
		}
		cfg.Modules = &next
		after = moduleStates(cfg)
		changed = true
		return nil
	}); err != nil {
		writeUpdateError(w, err)
		return
	}
	if reload := h.reloadFunc(); changed && reload != nil {
		if reloadErr := reload(); reloadErr != nil {
			logger.WarnCF("api", "config reload failed", map[string]any{"error": reloadErr.Error()})
		}
	}
	w.Header().Set("Content-Type", "application/json")
	encodeJSON(w, after)
}
