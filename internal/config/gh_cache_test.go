package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGhCache_Lifetimes(t *testing.T) {
	cfg, err := DecodeStrict([]byte("[github_cache]\npr_ttl_seconds = 1\nrepo_ttl_seconds = 86400\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.GhCache.PrTTL(); got != time.Second {
		t.Errorf("PrTTL = %s, want 1s", got)
	}
	if got := cfg.GhCache.RepoTTL(); got != 24*time.Hour {
		t.Errorf("RepoTTL = %s, want 24h", got)
	}
	for _, body := range []string{"[net]\nttl_seconds = 5\n", "[github_cache]\n"} {
		cfg, err := DecodeStrict([]byte(body))
		if err != nil || cfg.GhCache.PrTTL() != 0 || cfg.GhCache.RepoTTL() != 0 {
			t.Errorf("%q = %+v, %v; want both unset", body, cfg.GhCache, err)
		}
	}
}

// A refused lifetime names its key everywhere a config is read, and the
// Config that comes back with the error does not carry it.
func TestGhCache_RefusesALifetimeOutOfRange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	for _, key := range []string{"pr_ttl_seconds", "repo_ttl_seconds"} {
		for _, value := range []string{"0", "-1", "86401", "9223372036854775807"} {
			body := "[github_cache]\n" + key + " = " + value + "\n"
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			dotted := "github_cache." + key

			cfg := LoadPath(path)
			err := cfg.DecodeError()
			if err == nil || !strings.Contains(err.Error(), dotted) || !strings.Contains(err.Error(), "is not valid") {
				t.Errorf("%s: DecodeError = %v, want a refused value naming the key", body, err)
			}
			if !cfg.GhCache.IsZero() {
				t.Errorf("%s: the refused value was kept", body)
			}
			if err := ValidatePath(path); err == nil || !strings.Contains(err.Error(), dotted) {
				t.Errorf("%s: ValidatePath = %v, want an error naming the key", body, err)
			}
			_, rep := describeFile(path)
			if rep.DecodeErr != nil || rep.InvalidErr == nil || !rep.IsRefused(dotted) || len(rep.Refused) != 1 {
				t.Errorf("%s: report = %+v, want only this key refused", body, rep)
			}
		}
	}
}

func TestGhCache_ReportsEveryRefusedKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	body := "log_level = \"degub\"\n[github_cache]\npr_ttl_seconds = 0\nrepo_ttl_seconds = 0\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	_, rep := describeFile(path)
	for _, key := range []string{"log_level", "github_cache.pr_ttl_seconds", "github_cache.repo_ttl_seconds"} {
		if !rep.IsRefused(key) {
			t.Errorf("Refused = %v, want it to hold %s", rep.Refused, key)
		}
	}
}
