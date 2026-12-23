package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
)

// frontarrAsk reads plain words for Frontarr's search and answers filters.
// Gemini is asked first, then OpenAI. Claude is asked only when the request
// says the person agreed ("allow_claude": true); without that, and with
// nobody else able to answer, it says "needs_claude" and spends nothing.
func (s *Server) frontarrAsk(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Q           string `json:"q"`
		AllowClaude bool   `json:"allow_claude"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&in) != nil {
		jsonFail(w, http.StatusBadRequest, "bad request")
		return
	}
	f, by, err := s.eng.AskWords(r.Context(), in.Q, in.AllowClaude)
	if errors.Is(err, core.ErrAskNeedsClaude) {
		writeJSON(w, map[string]any{"needs_claude": true})
		return
	}
	if err != nil {
		jsonFail(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, map[string]any{"filters": f, "by": core.AIName(by)})
}
