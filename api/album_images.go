package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/jmoiron/sqlx"

	"lucos_media_metadata_api/predicateconfig"
)

var errNoAlbumMatch = errors.New("No album matches these tracks")

// beforeAlbumImageWrite lets tests make changes between the first check and the write.
var beforeAlbumImageWrite = func() {}

// Selects the URI of the album which more than half of the listed tracks are on, if they're also more than half of its tracks.
// The CAST lets the index on tag.trackid, a text column, be used.
const albumMatchQuery = `
WITH listed AS (SELECT CAST(id AS TEXT) AS id FROM track WHERE fingerprint IN (SELECT value FROM json_each($1)))
SELECT uri FROM listed JOIN tag ON tag.trackid = listed.id AND tag.predicateid = 'album'
GROUP BY uri
HAVING COUNT(DISTINCT trackid) * 2 > (SELECT COUNT(*) FROM listed)
   AND COUNT(DISTINCT trackid) * 2 > (SELECT COUNT(DISTINCT trackid) FROM tag AS album_tag WHERE album_tag.predicateid = 'album' AND album_tag.uri = tag.uri)`

// matchAlbum finds the album which the tracks are from, and whether its image needs writing.
func (store Datastore) matchAlbum(tx *sqlx.Tx, image string, fingerprints []string, onlyMissing bool) (album AlbumV3, needsWrite bool, err error) {
	// Passed as JSON, so that the length isn't limited by the number of query parameters.
	fingerprintsJSON, err := json.Marshal(fingerprints)
	if err != nil {
		return
	}
	// Only one album can match, as a track is on at most one.
	var uri string
	err = tx.Get(&uri, albumMatchQuery, string(fingerprintsJSON))
	if errors.Is(err, sql.ErrNoRows) {
		err = errNoAlbumMatch
	}
	if err != nil {
		return
	}
	id, err := ParseAlbumIDFromURI(uri)
	if err != nil {
		return album, false, errNoAlbumMatch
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
	needsWrite = album.Image == nil || (!onlyMissing && *album.Image != image)
	return
}

// setAlbumImageByTracks sets the image of the album which the tracks are from.
// An album matches if more than half of the tracks are on it, and they are more than half of its tracks.
// With onlyMissing, an album which already has an image is left alone.
func (store Datastore) setAlbumImageByTracks(image string, fingerprints []string, onlyMissing bool) (album AlbumV3, changed bool, err error) {
	// Most requests change nothing, so check first without taking the write lock.
	readTx, err := store.DB.Beginx()
	if err != nil {
		return
	}
	album, needsWrite, err := store.matchAlbum(readTx, image, fingerprints, onlyMissing)
	_ = readTx.Rollback()
	if err != nil || !needsWrite {
		return
	}
	beforeAlbumImageWrite()

	tx, err := store.DB.Beginx()
	if err != nil {
		return
	}
	defer func() { _ = tx.Rollback() }()
	// Take the write lock, then match again, as things may have changed since the first check.
	if _, err = tx.Exec("UPDATE album SET image = image WHERE 0"); err != nil {
		return
	}
	album, needsWrite, err = store.matchAlbum(tx, image, fingerprints, onlyMissing)
	if err != nil || !needsWrite {
		return
	}
	if _, err = tx.Exec("UPDATE album SET image = $1 WHERE id = $2", image, album.ID); err != nil {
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
