package web

import (
	"net/http"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
)

// The AI model settings are dropdowns filled from each service's own list.

var modelSettings = map[string]struct{ provider, keySetting, name string }{
	"CLAUDE_MODEL": {"claude", "ANTHROPIC_API_KEY", "Claude"},
	"GEMINI_MODEL": {"gemini", "GEMINI_API_KEY", "Gemini"},
	"OPENAI_MODEL": {"openai", "OPENAI_API_KEY", "OpenAI"},
}

type modelOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type modelSelect struct {
	Provider string        `json:"provider"`
	Name     string        `json:"name"`
	HasKey   bool          `json:"has_key"`
	Ready    bool          `json:"ready"` // the list for the saved key has arrived
	Selected string        `json:"selected"`
	Options  []modelOption `json:"options"`
}

func modelLabel(m core.AIModel) string {
	if m.Name == "" || m.Name == m.ID {
		return m.ID
	}
	return m.Name + " (" + m.ID + ")"
}

// modelSelect builds one dropdown. "Recommended" comes first and is stored as
// "auto". A saved model that isn't in the list shows as Recommended, which is
// also what gets used; with no list yet, it's kept so nothing is lost.
func (s *Server) modelSelect(r *http.Request, c config.Setting) *modelSelect {
	info := modelSettings[c.Key]
	ctx := r.Context()
	list := s.eng.AIModels(ctx, info.provider)
	// The key as saved now: the running app may not have reloaded yet.
	var saved string
	if k, ok := config.Lookup(info.keySetting); ok {
		saved, _ = config.Current(k)
	}
	running := s.eng.AIKey(info.provider)
	out := &modelSelect{Provider: info.provider, Name: info.name, HasKey: running != "",
		Ready: s.eng.AIModelsReady(ctx, info.provider) && (saved == "" || saved == running), Selected: core.ModelAuto,
		Options: []modelOption{{core.ModelAuto, "Recommended — " + core.RecommendedModel(info.provider, list)}}}
	for _, m := range list {
		out.Options = append(out.Options, modelOption{m.ID, modelLabel(m)})
	}
	value, _ := config.Current(c)
	if v := core.ListedModel(value, list); v != "" {
		out.Selected = v
		if len(list) == 0 {
			out.Options = append(out.Options, modelOption{v, v})
		}
	}
	return out
}

// modelSelects fills in the model rows and returns their dropdowns.
func (s *Server) modelSelects(r *http.Request, groups []settingGroup) []*modelSelect {
	var out []*modelSelect
	for _, g := range groups {
		for i := range g.Rows {
			if row := &g.Rows[i]; row.Type == "model" {
				row.Model = s.modelSelect(r, row.Setting)
				row.Value = row.Model.Selected // so an untouched dropdown saves nothing
				out = append(out, row.Model)
			}
		}
	}
	return out
}

// settingsModels lets the page fill a dropdown after a key is first saved.
func (s *Server) settingsModels(w http.ResponseWriter, r *http.Request) {
	out := map[string]*modelSelect{}
	for key := range modelSettings {
		if c, ok := config.Lookup(key); ok {
			out[key] = s.modelSelect(r, c)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}

// settingsModelsRefresh is the Refresh list button. Only a problem is reported.
func (s *Server) settingsModelsRefresh(w http.ResponseWriter, r *http.Request) {
	for _, info := range modelSettings {
		if info.provider != r.FormValue("provider") {
			continue
		}
		if err := s.eng.RefreshAIModelsNow(r.Context(), info.provider); err != nil {
			s.log.Warn("AI model list refresh failed", "provider", info.provider, "err", err)
			s.flash(w, r, "/settings", "Couldn't refresh the "+info.name+" model list, so the earlier list is kept. Check the key, or try again later.")
			return
		}
	}
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}
