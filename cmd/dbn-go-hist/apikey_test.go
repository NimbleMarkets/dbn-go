// Copyright (c) 2026 Neomantra Corp

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveApiKey(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "key.txt")
	if err := os.WriteFile(keyFile, []byte("  file-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	envFile := filepath.Join(dir, "env-key.txt")
	if err := os.WriteFile(envFile, []byte("env-file-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	emptyFile := filepath.Join(dir, "empty.txt")
	if err := os.WriteFile(emptyFile, []byte(" \n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		key     string
		keyFile string
		env     map[string]string
		want    string
		wantErr string
	}{
		{name: "flag wins over everything", key: "flag-key", keyFile: keyFile,
			env: map[string]string{"DATABENTO_API_KEY": "env-key", "DATABENTO_API_KEY_FILE": envFile}, want: "flag-key"},
		{name: "key file wins over the environment", keyFile: keyFile,
			env: map[string]string{"DATABENTO_API_KEY": "env-key", "DATABENTO_API_KEY_FILE": envFile}, want: "file-key"},
		{name: "env key file wins over env key",
			env: map[string]string{"DATABENTO_API_KEY": "env-key", "DATABENTO_API_KEY_FILE": envFile}, want: "env-file-key"},
		{name: "env key", env: map[string]string{"DATABENTO_API_KEY": "env-key"}, want: "env-key"},
		{name: "nothing set", wantErr: "no Databento API key"},
		{name: "missing key file", keyFile: filepath.Join(dir, "nope.txt"), wantErr: "failed to read key file"},
		{name: "empty key file", keyFile: emptyFile, wantErr: "is empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			getenv := func(name string) string { return tt.env[name] }
			got, err := resolveApiKey(tt.key, tt.keyFile, getenv)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("got key %q and error %v, want an error containing %q", got, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
