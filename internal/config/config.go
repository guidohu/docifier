// Package config holds runtime configuration, populated from CLI flags.
package config

import "flag"

type Config struct {
	UploadDir  string
	ArchiveDir string
	DBPath     string

	OllamaHost  string
	VisionModel string
	EmbedModel  string

	HTTPAddr string

	MaxPagesForVision int
	RenderDPI         float64
	TopKNeighbors     int
	TopKCorrections   int
}

func Parse() *Config {
	c := &Config{}

	flag.StringVar(&c.UploadDir, "upload-dir", "", "directory the scanner writes new PDFs to (optional: seeds settings on first run; editable later in the Settings UI)")
	flag.StringVar(&c.ArchiveDir, "archive-dir", "", "root of the existing, already-organized document archive (optional: seeds settings on first run; editable later in the Settings UI)")
	flag.StringVar(&c.DBPath, "db", "docifier.db", "path to the SQLite catalog/state database")

	flag.StringVar(&c.OllamaHost, "ollama-host", "http://localhost:11434", "base URL of the local Ollama server (seeds settings on first run)")
	flag.StringVar(&c.VisionModel, "vision-model", "qwen3-vl:4b", "Ollama model used for OCR/understanding and suggestions (seeds settings on first run)")
	flag.StringVar(&c.EmbedModel, "embed-model", "embeddinggemma", "Ollama model used for retrieval embeddings (seeds settings on first run)")

	flag.StringVar(&c.HTTPAddr, "http-addr", ":8787", "address for the local review UI")

	flag.IntVar(&c.MaxPagesForVision, "max-pages", 3, "max pages to render and send to the vision model per document")
	flag.Float64Var(&c.RenderDPI, "render-dpi", 150, "DPI used when rendering PDF pages to images")
	flag.IntVar(&c.TopKNeighbors, "top-k", 8, "number of similar archived documents to retrieve as grounding context")
	flag.IntVar(&c.TopKCorrections, "top-k-corrections", 3, "number of similar past corrections to include as few-shot examples")

	flag.Parse()
	return c
}
