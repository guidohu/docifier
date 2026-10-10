// Command docifier watches each user's scanner upload folder, reads every
// new PDF (its text layer, or a dedicated OCR sidecar for scans), and
// suggests where it belongs in that user's existing document archive — a
// folder and filename following the archive's own conventions. Nothing is
// moved until the user accepts the suggestion in the web UI.
//
// Several users can log in; each has their own upload folder and archive,
// either on the server or in their ownCloud (over WebDAV). Accounts come
// from the configuration file and/or DOCIFIER_USERS; passwords are stored
// only as argon2id hashes, which the /password page (or `docifier
// hash-password`) creates.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strings"

	"docifier/internal/app"
	"docifier/internal/auth"
	"docifier/internal/config"
	"docifier/internal/pipeline"
	"docifier/internal/review"
	"docifier/internal/secret"
	"docifier/internal/store"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "hash-password" {
		os.Exit(hashPassword(os.Args[2:]))
	}

	cfg, err := config.Parse(os.Args[1:], os.Getenv, os.Stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		log.Fatalf("configuration: %v", err)
	}

	users, err := cfg.BuildUsers()
	if err != nil && !errors.Is(err, config.ErrNoUsers) {
		log.Fatalf("configuration: %v", err)
	}

	db, err := store.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer db.Close()

	// Stored ownCloud credentials are encrypted: with DOCIFIER_SECRET_KEY if
	// given, otherwise with a random key kept in a file next to the database.
	var box *secret.Box
	if cfg.SecretKey != "" {
		box, err = secret.FromPassphrase(cfg.SecretKey)
	} else {
		box, err = secret.FromKeyFile(cfg.DBPath + ".key")
	}
	if err != nil {
		log.Fatalf("secret key: %v", err)
	}

	a, err := app.New(db, app.Options{
		Models: app.Models{
			OllamaHost:  cfg.OllamaHost,
			OCRHost:     cfg.OCRHost,
			VisionModel: cfg.VisionModel,
			EmbedModel:  cfg.EmbedModel,
		},
		MaxPages:  cfg.MaxPagesForVision,
		RenderDPI: cfg.RenderDPI,
		LocalRoot: cfg.LocalRoot,
		Box:       box,
	})
	if err != nil {
		log.Fatalf("initialize app: %v", err)
	}

	pl := &pipeline.Pipeline{App: a, Cfg: cfg}
	a.SetHandler(pl.Process)

	if users == nil {
		log.Printf("no users are configured, so nobody can log in yet. Create a password hash at %s/password (or with `docifier hash-password`), then add the user to the configuration file or DOCIFIER_USERS and restart.", webURL(cfg.HTTPAddr))
	} else {
		names := users.Names()
		log.Printf("users: %s", strings.Join(names, ", "))
		switch {
		case len(names) > 1 && cfg.LocalRoot == "":
			log.Printf("WARNING: several users are configured but no local root is set (-local-root / %s), so any of them can pick any folder on this server as their upload or archive folder. Set one (ideally one per user, like /data/{user}) unless all users are trusted.", config.EnvLocalRoot)
		case len(names) > 1 && !strings.Contains(cfg.LocalRoot, app.UserPlaceholder):
			log.Printf("note: the local root %s is shared, so users can see and pick each other's folders on the server. Use a root with {user} in it (like %s/{user}) to keep them apart.", cfg.LocalRoot, strings.TrimSuffix(cfg.LocalRoot, "/"))
		}

		// Data from the single-user version belongs to the first user.
		if adopted, err := db.AdoptLegacyData(names[0]); err != nil {
			log.Fatalf("adopt data from the single-user version: %v", err)
		} else if adopted {
			log.Printf("existing data and folders from the single-user version now belong to %s", names[0])
		}
		a.Start(names)
	}

	srv := &review.Server{
		App:  a,
		Auth: auth.New(users, auth.Options{DisablePasswordHelper: cfg.DisablePasswordHelper}),
	}
	log.Printf("web UI listening on %s", webURL(cfg.HTTPAddr))
	if err := http.ListenAndServe(cfg.HTTPAddr, srv.Handler()); err != nil {
		log.Fatalf("http server: %v", err)
	}
}

// webURL turns a listen address (":8787", "127.0.0.1:8787") into a URL to
// open in a browser.
func webURL(addr string) string {
	if strings.HasPrefix(addr, ":") {
		addr = "localhost" + addr
	}
	return "http://" + addr
}

// hashPassword implements `docifier hash-password`: it reads a password
// (from the terminal without echo, or from a pipe) and prints its argon2id
// hash, ready for the configuration file.
func hashPassword(args []string) int {
	if len(args) > 0 {
		fmt.Fprintln(os.Stderr, "usage: docifier hash-password   (reads the password from the terminal or stdin)")
		return 2
	}
	interactive := false
	if info, err := os.Stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
		interactive = true
	}

	read := func(prompt string) (string, error) {
		if interactive {
			fmt.Fprint(os.Stderr, prompt)
			defer fmt.Fprintln(os.Stderr)
		}
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", err
		}
		return strings.TrimRight(line, "\r\n"), nil
	}

	if interactive {
		// Don't echo the password as it is typed.
		off := exec.Command("stty", "-echo")
		off.Stdin = os.Stdin
		if off.Run() == nil {
			defer func() {
				on := exec.Command("stty", "echo")
				on.Stdin = os.Stdin
				on.Run()
			}()
		}
	}

	pw, err := read("Password: ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "could not read a password:", err)
		return 1
	}
	if interactive {
		again, err := read("Repeat password: ")
		if err != nil || again != pw {
			fmt.Fprintln(os.Stderr, "the passwords do not match")
			return 1
		}
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println(hash)
	return 0
}
