package review

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"
)

// The shared engines' status, for the indicator in the UI's header: is the
// language model server up and are its models pulled, is the OCR service
// up. Checked at most every systemTTL, whoever asks, so open tabs polling it
// don't add load on Ollama.
const systemTTL = 15 * time.Second

type engineStatus struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	// Models the server is configured with but Ollama hasn't pulled.
	Missing []string `json:"missing,omitempty"`
}

type systemDTO struct {
	Ollama    engineStatus `json:"ollama"`
	OCR       engineStatus `json:"ocr"`
	CheckedAt string       `json:"checkedAt"`
}

type systemCache struct {
	mu   sync.Mutex
	at   time.Time
	last systemDTO
}

// inboxCounts is the logged-in user's own part of /api/system: how many of
// their documents wait for review, are being read, or failed.
type inboxCounts struct {
	Pending    int `json:"pending"`
	Processing int `json:"processing"`
	Errored    int `json:"errored"`
	Rejected   int `json:"rejected"`
}

type systemResponse struct {
	systemDTO
	Inbox inboxCounts `json:"inbox"`
}

func (s *Server) handleAPISystem(w http.ResponseWriter, r *http.Request) {
	user, _ := s.userOf(r)
	counts, err := s.App.DB.PendingCounts(user)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, systemResponse{
		systemDTO: s.systemStatus(r.Context()),
		Inbox: inboxCounts{
			Pending: counts["pending"], Processing: counts["processing"],
			Errored: counts["error"], Rejected: counts["rejected"],
		},
	})
}

func (s *Server) systemStatus(ctx context.Context) systemDTO {
	s.system.mu.Lock()
	defer s.system.mu.Unlock()
	if !s.system.at.IsZero() && time.Since(s.system.at) < systemTTL {
		return s.system.last
	}

	var out systemDTO
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		out.Ollama = s.checkOllama(ctx)
	}()
	go func() {
		defer wg.Done()
		if err := s.App.OCRClient().Health(ctx); err != nil {
			out.OCR = engineStatus{Error: err.Error()}
		} else {
			out.OCR = engineStatus{OK: true}
		}
	}()
	wg.Wait()

	now := time.Now()
	out.CheckedAt = now.UTC().Format(time.RFC3339)
	s.system.at, s.system.last = now, out
	return out
}

func (s *Server) checkOllama(ctx context.Context) engineStatus {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	tags, err := s.App.Client().Tags(ctx)
	if err != nil {
		return engineStatus{Error: "Language model server not reachable at " + s.App.Models().OllamaHost}
	}
	m := s.App.Models()
	missing := missingModels(tags, m.VisionModel, m.EmbedModel)
	if len(missing) > 0 {
		return engineStatus{Missing: missing, Error: "Model not downloaded yet: " + strings.Join(missing, ", ")}
	}
	return engineStatus{OK: true}
}

// missingModels returns the wanted models that aren't among the pulled
// ones. A name without a tag means its ":latest", as in Ollama itself.
func missingModels(pulled []string, wanted ...string) []string {
	norm := func(n string) string {
		n = strings.TrimSpace(n)
		if n != "" && !strings.Contains(n, ":") {
			n += ":latest"
		}
		return n
	}
	have := make(map[string]bool, len(pulled))
	for _, p := range pulled {
		have[norm(p)] = true
	}
	var missing []string
	for _, w := range wanted {
		if w != "" && !have[norm(w)] {
			missing = append(missing, w)
		}
	}
	return missing
}
