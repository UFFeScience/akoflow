package instancearchive

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/UFFeScience/akoflow/internal/infrastructure/credentials/token"
	"github.com/UFFeScience/akoflow/internal/infrastructure/database"
)

func TestExportOmitsPrivateStateAndLinksButKeepsArtifacts(t *testing.T) {
	ctx := t.Context()
	state := t.TempDir()
	dbPath := filepath.Join(state, "active.sqlite")
	db, err := database.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := database.Bootstrap(ctx, db); err != nil {
		t.Fatal(err)
	}
	credentials := filepath.Join(state, "credentials", "harness")
	if _, err := token.New(credentials).Save("openrouter", "test-provider-secret"); err != nil {
		t.Fatal(err)
	}
	public := filepath.Join(state, "public")
	if err := os.Mkdir(public, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(public, "report.json"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(credentials, "openrouter.token"), filepath.Join(public, "linked")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(credentials, alias); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ root, expected string }{
		{public, "artifacts/report.json"},
		{state, "artifacts/public/report.json"},
		{credentials, ""},
		{filepath.Join(credentials, "openrouter.token"), ""},
		{alias, ""},
	} {
		service, err := New(db, dbPath, t.TempDir(), tc.root, "test")
		if err != nil {
			t.Fatal(err)
		}
		var output bytes.Buffer
		if err := service.Export(ctx, &output, true); err != nil {
			t.Fatal(err)
		}
		verifyArtifacts(t, output.Bytes(), tc.expected)
	}
}

func verifyArtifacts(t *testing.T, output []byte, expected string) {
	t.Helper()
	archive, err := zip.NewReader(bytes.NewReader(output), int64(len(output)))
	if err != nil {
		t.Fatal(err)
	}
	found := ""
	for _, file := range archive.File {
		in, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(in)
		in.Close()
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("test-provider-secret")) {
			t.Fatal("provider token found in archive")
		}
		switch file.Name {
		case "database/akoflow.sqlite", "manifest.json":
		case expected:
			if string(data) != "data" {
				t.Fatal("invalid artifact content")
			}
			found = file.Name
		default:
			t.Fatalf("unexpected archive entry %s", file.Name)
		}
	}
	if found != expected {
		t.Fatalf("expected %q, got %q", expected, found)
	}
}
