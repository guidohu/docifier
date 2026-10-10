// Package config holds runtime configuration: command-line flags,
// environment variables and an optional JSON configuration file.
//
// Where the same setting can come from several places, a flag beats the
// environment, which beats the file. Users are the exception: they are
// collected from the file and the environment, and an environment entry
// replaces a file entry with the same username.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"docifier/internal/auth"
)

// Environment variables.
const (
	EnvUsers                 = "DOCIFIER_USERS"
	EnvConfig                = "DOCIFIER_CONFIG"
	EnvLocalRoot             = "DOCIFIER_LOCAL_ROOT"
	EnvSecretKey             = "DOCIFIER_SECRET_KEY"
	EnvDisablePasswordHelper = "DOCIFIER_DISABLE_PASSWORD_HELPER"
)

type Config struct {
	DBPath string

	// Users who may log in; empty means the server starts in setup mode
	// (only the /password helper is usable).
	Users []auth.User

	// ConfigFile is the path of the configuration file in use, if any.
	ConfigFile string

	// LocalRoot confines users' server-side folders to a directory; with
	// "{user}" in it (/data/{user}) each user gets one of their own. Empty
	// means unrestricted.
	LocalRoot string

	// SecretKey, if set, protects stored ownCloud credentials; otherwise a
	// key file next to the database is used.
	SecretKey string

	DisablePasswordHelper bool

	OllamaHost  string
	OCRHost     string
	VisionModel string
	EmbedModel  string

	HTTPAddr string

	MaxPagesForVision int
	RenderDPI         float64
	TopKNeighbors     int
	TopKCorrections   int
	MaxDirCandidates  int
}

// File is the JSON configuration file:
//
//	{
//	  "users": [
//	    {"username": "alice", "password_hash": "$argon2id$v=19$m=65536,t=3,p=2$..."}
//	  ],
//	  "local_root": "/data"
//	}
//
// The username is plain text; the password is only ever stored as an
// argon2id hash (create one with the /password page or `docifier
// hash-password`).
type File struct {
	Users     []auth.User `json:"users"`
	LocalRoot string      `json:"local_root"`
}

// LoadFile reads and validates a configuration file. Unknown fields are an
// error, so a typo — or a plain "password" where "password_hash" belongs —
// is caught instead of silently ignored.
func LoadFile(path string) (File, error) {
	var f File
	data, err := os.ReadFile(path)
	if err != nil {
		return f, fmt.Errorf("read config file: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		if strings.Contains(err.Error(), `"password"`) {
			return f, fmt.Errorf("config file %s: passwords must not be stored in plain text — use \"password_hash\" (create one at /password or with `docifier hash-password`)", path)
		}
		return f, fmt.Errorf("config file %s: %w", path, err)
	}
	if dec.More() {
		return f, fmt.Errorf("config file %s: unexpected content after the JSON object", path)
	}
	return f, nil
}

// Parse reads the configuration from args (without the program name) and
// the environment.
func Parse(args []string, getenv func(string) string, errOut io.Writer) (*Config, error) {
	c := &Config{}
	fs := flag.NewFlagSet("docifier", flag.ContinueOnError)
	fs.SetOutput(errOut)

	var configFile, localRoot string
	var disableHelper bool
	fs.StringVar(&configFile, "config", "", "path of the JSON configuration file with the users (env "+EnvConfig+")")
	fs.StringVar(&localRoot, "local-root", "", "confine users' server-side folders to this directory; use /data/{user} to give each user their own; empty = unrestricted (env "+EnvLocalRoot+")")
	fs.BoolVar(&disableHelper, "disable-password-helper", false, "turn off the public /password page that hashes a password (env "+EnvDisablePasswordHelper+")")
	fs.StringVar(&c.DBPath, "db", "docifier.db", "path to the SQLite catalog/state database")

	fs.StringVar(&c.OllamaHost, "ollama-host", "http://localhost:11434", "base URL of the local Ollama server")
	fs.StringVar(&c.OCRHost, "ocr-host", "http://localhost:8000", "base URL of the docifier-ocr sidecar used to read scanned pages")
	fs.StringVar(&c.VisionModel, "vision-model", "qwen2.5:1.5b", "Ollama model used to rate dates, summarize and suggest filenames; no vision capability needed, so a small instruct model is enough")
	fs.StringVar(&c.EmbedModel, "embed-model", "embeddinggemma", "Ollama model used for retrieval embeddings")

	fs.StringVar(&c.HTTPAddr, "http-addr", ":8787", "address for the web UI")

	fs.IntVar(&c.MaxPagesForVision, "max-pages", 3, "max pages read per document")
	fs.Float64Var(&c.RenderDPI, "render-dpi", 150, "DPI used when rendering PDF pages to images")
	fs.IntVar(&c.TopKNeighbors, "top-k", 8, "number of similar archived documents to retrieve as grounding context")
	fs.IntVar(&c.TopKCorrections, "top-k-corrections", 3, "number of similar past corrections to include as few-shot examples")
	fs.IntVar(&c.MaxDirCandidates, "max-dir-candidates", 3, "max number of candidate destination folders to surface for review")

	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })

	// Flag > environment > file.
	if !explicit["config"] {
		configFile = getenv(EnvConfig)
	}
	var file File
	if configFile != "" {
		var err error
		if file, err = LoadFile(configFile); err != nil {
			return nil, err
		}
		c.ConfigFile = configFile
	}

	c.LocalRoot = firstNonEmpty(localRoot, getenv(EnvLocalRoot), file.LocalRoot)
	c.SecretKey = getenv(EnvSecretKey)
	c.DisablePasswordHelper = disableHelper || isTrue(getenv(EnvDisablePasswordHelper))

	envUsers, err := auth.ParseUsersEnv(getenv(EnvUsers))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", EnvUsers, err)
	}
	// An environment entry replaces a file entry of the same name (see
	// auth.NewUsers); both are validated there.
	c.Users = append(append([]auth.User(nil), file.Users...), envUsers...)
	return c, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func isTrue(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// ErrNoUsers is returned by BuildUsers when nothing is configured.
var ErrNoUsers = errors.New("no users configured")

// BuildUsers validates the configured users. It returns ErrNoUsers when there
// are none.
func (c *Config) BuildUsers() (*auth.Users, error) {
	if len(c.Users) == 0 {
		return nil, ErrNoUsers
	}
	return auth.NewUsers(c.Users)
}
