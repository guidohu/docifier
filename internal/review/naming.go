package review

import (
	"encoding/json"
	"net/http"

	"docifier/internal/store"
)

// namingDTO is how the user wants dates in suggested filenames, with the
// formats they can choose from. Saved on its own (PUT /api/settings/naming),
// so saving folders leaves it alone.
type namingDTO struct {
	DateMode   string `json:"dateMode"`   // "auto", "always" or "never"
	DateFormat string `json:"dateFormat"` // one of Formats, or "" for the folder's own
	// Formats are the date formats that can be chosen (in responses only).
	Formats []string `json:"formats,omitempty"`
}

func namingResponse(p store.NamingPrefs) namingDTO {
	return namingDTO{DateMode: p.Mode(), DateFormat: p.DateFormat, Formats: store.DateFormats}
}

func (s *Server) handleAPIGetNaming(w http.ResponseWriter, r *http.Request) {
	user, _ := s.userOf(r)
	p, err := s.App.DB.NamingPrefs(user)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, namingResponse(p))
}

// handleAPIPutNaming saves how the user wants filenames dated. It applies to
// documents processed from then on; suggestions already in the inbox keep
// the filename they were given.
func (s *Server) handleAPIPutNaming(w http.ResponseWriter, r *http.Request) {
	user, _ := s.userOf(r)
	var body namingDTO
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	p := store.NamingPrefs{DateMode: body.DateMode, DateFormat: body.DateFormat}
	if err := p.Validate(); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.App.DB.SetNamingPrefs(user, p); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, namingResponse(p))
}
