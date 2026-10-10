package config

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"docifier/internal/auth"
)

func hash(t *testing.T, pw string) string {
	t.Helper()
	h, err := auth.HashPassword(pw)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "docifier.json")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestParseWithNothingConfiguredGivesDefaultsAndNoUsers(t *testing.T) {
	c, err := Parse(nil, env(nil), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Users) != 0 || c.HTTPAddr != ":8787" || c.DBPath != "docifier.db" || c.LocalRoot != "" || c.DisablePasswordHelper {
		t.Errorf("unexpected defaults: %+v", c)
	}
	if _, err := c.BuildUsers(); !errors.Is(err, ErrNoUsers) {
		t.Errorf("BuildUsers = %v, want ErrNoUsers", err)
	}
}

func TestUsersFromTheConfigFile(t *testing.T) {
	h := hash(t, "pw")
	path := writeConfig(t, `{"users":[{"username":"alice","password_hash":"`+h+`"},{"username":"bob","password_hash":"`+h+`"}],"local_root":"/data"}`)
	c, err := Parse([]string{"-config", path}, env(nil), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	users, err := c.BuildUsers()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(users.Names(), ","); got != "alice,bob" {
		t.Errorf("users = %s", got)
	}
	if c.LocalRoot != "/data" || c.ConfigFile != path {
		t.Errorf("config = %+v", c)
	}
}

func TestUsersFromTheEnvironment(t *testing.T) {
	h1, h2 := hash(t, "a"), hash(t, "b")
	c, err := Parse(nil, env(map[string]string{EnvUsers: "alice:" + h1 + ";bob:" + h2}), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	users, err := c.BuildUsers()
	if err != nil {
		t.Fatal(err)
	}
	if !users.Authenticate("alice", "a") || !users.Authenticate("bob", "b") || users.Authenticate("alice", "b") {
		t.Error("users from the environment do not authenticate correctly")
	}
}

func TestEnvironmentUsersOverrideAndExtendTheFile(t *testing.T) {
	hFile, hEnv := hash(t, "from-file"), hash(t, "from-env")
	path := writeConfig(t, `{"users":[{"username":"alice","password_hash":"`+hFile+`"},{"username":"bob","password_hash":"`+hFile+`"}]}`)
	c, err := Parse(nil, env(map[string]string{EnvConfig: path, EnvUsers: "alice:" + hEnv + ";carol:" + hEnv}), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	users, err := c.BuildUsers()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(users.Names(), ","); got != "alice,bob,carol" {
		t.Errorf("users = %s", got)
	}
	if !users.Authenticate("alice", "from-env") || users.Authenticate("alice", "from-file") {
		t.Error("the environment entry should replace the file entry")
	}
	if !users.Authenticate("bob", "from-file") {
		t.Error("bob comes from the file")
	}
}

func TestFlagBeatsEnvironmentBeatsFileForSettings(t *testing.T) {
	path := writeConfig(t, `{"local_root":"/from-file"}`)
	c, _ := Parse([]string{"-config", path}, env(nil), io.Discard)
	if c.LocalRoot != "/from-file" {
		t.Errorf("file only: %q", c.LocalRoot)
	}
	c, _ = Parse([]string{"-config", path}, env(map[string]string{EnvLocalRoot: "/from-env"}), io.Discard)
	if c.LocalRoot != "/from-env" {
		t.Errorf("env beats file: %q", c.LocalRoot)
	}
	c, _ = Parse([]string{"-config", path, "-local-root", "/from-flag"}, env(map[string]string{EnvLocalRoot: "/from-env"}), io.Discard)
	if c.LocalRoot != "/from-flag" {
		t.Errorf("flag beats env: %q", c.LocalRoot)
	}
	// The flag for the config file also beats the environment variable.
	other := writeConfig(t, `{"local_root":"/other"}`)
	c, _ = Parse([]string{"-config", other}, env(map[string]string{EnvConfig: path}), io.Discard)
	if c.LocalRoot != "/other" {
		t.Errorf("-config beats DOCIFIER_CONFIG: %q", c.LocalRoot)
	}
}

func TestPlainTextPasswordsInTheFileAreRefused(t *testing.T) {
	path := writeConfig(t, `{"users":[{"username":"alice","password":"hunter2"}]}`)
	_, err := Parse([]string{"-config", path}, env(nil), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "password_hash") {
		t.Errorf("got %v, want an error pointing to password_hash", err)
	}
}

func TestBadConfigurationIsAnError(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		env  map[string]string
	}{
		"missing config file":   {args: []string{"-config", "/nope/docifier.json"}},
		"invalid json":          {args: []string{"-config", writeConfig(t, `{`)}},
		"unknown field":         {args: []string{"-config", writeConfig(t, `{"usres":[]}`)}},
		"trailing content":      {args: []string{"-config", writeConfig(t, `{} {}`)}},
		"env entry without ':'": {env: map[string]string{EnvUsers: "alice"}},
		"unknown flag":          {args: []string{"-upload-dir", "/x"}},
		"stray argument":        {args: []string{"oops"}},
	} {
		if _, err := Parse(tc.args, env(tc.env), io.Discard); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestBuildUsersRejectsPlainPasswordsInTheEnvironment(t *testing.T) {
	c, err := Parse(nil, env(map[string]string{EnvUsers: "alice:hunter2"}), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.BuildUsers(); err == nil || !strings.Contains(err.Error(), "alice") {
		t.Errorf("got %v, want an error naming the user", err)
	}
}

func TestDisablePasswordHelper(t *testing.T) {
	for _, v := range []string{"1", "true", "TRUE", "yes", "on"} {
		c, _ := Parse(nil, env(map[string]string{EnvDisablePasswordHelper: v}), io.Discard)
		if !c.DisablePasswordHelper {
			t.Errorf("%q should disable the helper", v)
		}
	}
	for _, v := range []string{"", "0", "false", "no"} {
		c, _ := Parse(nil, env(map[string]string{EnvDisablePasswordHelper: v}), io.Discard)
		if c.DisablePasswordHelper {
			t.Errorf("%q should leave the helper on", v)
		}
	}
	c, _ := Parse([]string{"-disable-password-helper"}, env(nil), io.Discard)
	if !c.DisablePasswordHelper {
		t.Error("the flag should disable the helper")
	}
}
