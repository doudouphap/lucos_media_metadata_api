package rdfgen

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExportRDFIncludesImages(t *testing.T) {
	t.Setenv("APP_ORIGIN", "https://media-api.example.com")
	t.Setenv("MEDIA_METADATA_MANAGER_ORIGIN", "https://manager.example.com")
	dir := t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(dir, "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
	CREATE TABLE track (id INTEGER PRIMARY KEY, url TEXT, duration INTEGER);
	CREATE TABLE tag (trackid INTEGER, predicateid TEXT, value TEXT, uri TEXT);
	CREATE TABLE album (id INTEGER PRIMARY KEY, name TEXT, image TEXT);
	CREATE TABLE artist (id INTEGER PRIMARY KEY, name TEXT, person_uri TEXT, image TEXT);
	INSERT INTO track VALUES (1, 'http://example.com/a', 60);
	INSERT INTO tag VALUES (1, 'img', 'https://images.example.com/track', 'https://images.example.com/track');
	INSERT INTO album VALUES (1, 'Album', 'https://images.example.com/album');
	INSERT INTO artist VALUES (1, 'Artist', NULL, 'https://images.example.com/artist');
	INSERT INTO artist VALUES (2, 'Unpictured', NULL, NULL);
	`)
	if err != nil {
		t.Fatal(err)
	}
	outFile := filepath.Join(dir, "out.ttl")
	if err := ExportRDF(filepath.Join(dir, "test.sqlite"), outFile); err != nil {
		t.Fatal(err)
	}
	output, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"track", "album", "artist"} {
		if !strings.Contains(string(output), "<https://images.example.com/"+name+">") {
			t.Errorf("export is missing the %s image", name)
		}
	}
	if count := strings.Count(string(output), "foaf/0.1/depiction"); count == 0 {
		t.Error("export has no foaf:depiction")
	}
}
