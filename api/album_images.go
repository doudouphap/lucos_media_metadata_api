package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"lucos_media_metadata_api/predicateconfig"
)

var errNoAlbumMatch = errors.New("No album matches these tracks")

// setAlbumImageByTracks sets the image of the album which the tracks are from.
// An album matches if more than half of the tracks are on it, and they are more than half of its tracks.
// With onlyMissing, an album which already has an image is left alone.
func (store Datastore) setAlbumImageByTracks(image string, fingerprints []string, onlyMissing bool) (album AlbumV3, changed bool, err error) {
	tx, err := store.DB.Beginx()
	if err != nil {
		return
	}
	defer func() { _ = tx.Rollback() }()
	// Take the write lock before reading, so that nothing can change between reading and writing.
	if _, err = tx.Exec("UPDATE album SET image = image WHERE 0"); err != nil {
		return
	}

	// Lists are passed as JSON, so that their length isn't limited by the number of query parameters.
	fingerprintsJSON, err := json.Marshal(fingerprints)
	if err != nil {
		return
	}
	var trackIDs []string
	if err = tx.Select(&trackIDs, "SELECT id FROM track WHERE fingerprint IN (SELECT value FROM json_each($1))", string(fingerprintsJSON)); err != nil {
		return
	}
	trackIDsJSON, err := json.Marshal(trackIDs)
	if err != nil {
		return
	}
	// Only one album can have more than half of the tracks, as a track is on at most one.
	var best struct {
		URI    string `db:"uri"`
		Shared int    `db:"shared"`
	}
	err = tx.Get(&best, "SELECT uri, COUNT(DISTINCT trackid) AS shared FROM tag WHERE predicateid = 'album' AND trackid IN (SELECT value FROM json_each($1)) GROUP BY uri ORDER BY shared DESC LIMIT 1", string(trackIDsJSON))
	if errors.Is(err, sql.ErrNoRows) || (err == nil && best.Shared*2 <= len(trackIDs)) {
		err = errNoAlbumMatch
	}
	if err != nil {
		return
	}
	var albumSize int
	if err = tx.Get(&albumSize, "SELECT COUNT(DISTINCT trackid) FROM tag WHERE predicateid = 'album' AND uri = $1", best.URI); err != nil {
		return
	}
	id, parseErr := ParseAlbumIDFromURI(best.URI)
	if parseErr != nil || best.Shared*2 <= albumSize {
		err = errNoAlbumMatch
		return
	}

	var row struct {
		Name  string         `db:"name"`
		Image sql.NullString `db:"image"`
	}
	err = tx.Get(&row, "SELECT name, image FROM album WHERE id = $1", id)
	if errors.Is(err, sql.ErrNoRows) {
		err = errNoAlbumMatch
	}
	if err != nil {
		return
	}
	album = AlbumV3{ID: id, Name: row.Name, URI: store.albumURI(id), Image: nullStringToPtr(row.Image)}
	if album.Image != nil && (onlyMissing || *album.Image == image) {
		return
	}
	if _, err = tx.Exec("UPDATE album SET image = $1 WHERE id = $2", image, id); err != nil {
		return
	}
	if err = tx.Commit(); err != nil {
		return
	}
	album.Image = &image
	changed = true
	return
}

// albumImageController handles PUT /v3/albums/image.
func (store Datastore) albumImageController(w http.ResponseWriter, r *http.Request) {
	if r.Method != "PUT" {
		MethodNotAllowed(w, []string{"PUT"})
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeV3Error(w, err)
		return
	}
	var input struct {
		Image             string   `json:"image"`
		TrackFingerprints []string `json:"trackFingerprints"`
	}
	if err = json.Unmarshal(body, &input); err != nil {
		writeV3ErrorResponse(w, http.StatusBadRequest, "Request body must be valid JSON", "bad_request")
		return
	}
	if len(input.TrackFingerprints) == 0 {
		writeV3ErrorResponse(w, http.StatusBadRequest, "Request body must include a non-empty \"trackFingerprints\" array", "bad_request")
		return
	}
	if !predicateconfig.IsHTTPURL(input.Image) {
		writeV3ErrorResponse(w, http.StatusBadRequest, "image must be an http or https URL", "invalid_image")
		return
	}
	album, changed, err := store.setAlbumImageByTracks(input.Image, input.TrackFingerprints, r.Header.Get("If-None-Match") == "*")
	if errors.Is(err, errNoAlbumMatch) {
		writeV3ErrorResponse(w, http.StatusNotFound, err.Error(), "no_match")
		return
	}
	if err != nil {
		writeV3Error(w, err)
		return
	}
	action := "noChange"
	if changed {
		action = "albumUpdated"
		store.Loganne.albumPost(action, "Album \""+album.Name+"\" image changed", album, true, "detail")
	}
	w.Header().Set("Album-Action", action)
	writeJSONResponse(w, album, nil)
}
