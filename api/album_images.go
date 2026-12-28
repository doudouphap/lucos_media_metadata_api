package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"lucos_media_metadata_api/predicateconfig"
)

// albumImageEntry is one image and the tracks it goes with.
type albumImageEntry struct {
	URL       string   `json:"url"`
	TrackURLs []string `json:"trackUrls"`
}

// albumImagesResult is the response to PUT /v3/albums/images.
type albumImagesResult struct {
	Matched   int               `json:"matched"`
	Unmatched []json.RawMessage `json:"unmatched"` // entries exactly as they were sent
}

// runInBackground is a variable so that tests can control when the work happens.
var runInBackground = func(work func()) { go work() }

// replaceAlbumImages gives each album the image whose tracks match it, and clears every other album's image.
// An image matches an album if more than half of each one's tracks are also the other's.
// entries must not share track URLs, which means that no two can match the same album.
func (store Datastore) replaceAlbumImages(entries []albumImageEntry) (matched int, unmatched []int, err error) {
	tx, err := store.DB.Beginx()
	if err != nil {
		return
	}
	defer func() { _ = tx.Rollback() }()
	// Take the write lock before reading, so that nothing can change between reading and writing.
	if _, err = tx.Exec("UPDATE album SET image = image WHERE 0"); err != nil {
		return
	}

	var trackURLs []string
	if err = tx.Select(&trackURLs, "SELECT url FROM track WHERE url IS NOT NULL"); err != nil {
		return
	}
	knownTracks := make(map[string]bool, len(trackURLs))
	for _, url := range trackURLs {
		knownTracks[url] = true
	}

	var albumTags []struct {
		TrackURL string `db:"url"`
		AlbumURI string `db:"uri"`
	}
	if err = tx.Select(&albumTags, "SELECT DISTINCT track.url, tag.uri FROM tag JOIN track ON track.id = tag.trackid WHERE tag.predicateid = 'album' AND track.url IS NOT NULL"); err != nil {
		return
	}
	trackAlbums := map[string][]int{}
	albumSizes := map[int]int{}
	for _, tag := range albumTags {
		id, parseErr := ParseAlbumIDFromURI(tag.AlbumURI)
		if parseErr != nil {
			continue
		}
		trackAlbums[tag.TrackURL] = append(trackAlbums[tag.TrackURL], id)
		albumSizes[id]++
	}

	images := map[int]string{} // album ID to the image it should have
	for i, entry := range entries {
		listed := map[string]bool{}
		for _, url := range entry.TrackURLs {
			if knownTracks[url] {
				listed[url] = true
			}
		}
		shared := map[int]int{}
		for url := range listed {
			for _, id := range trackAlbums[url] {
				shared[id]++
			}
		}
		found := false
		for id, count := range shared {
			if count*2 > len(listed) && count*2 > albumSizes[id] {
				images[id] = entry.URL
				found = true
			}
		}
		if !found {
			unmatched = append(unmatched, i)
		}
	}

	var albums []struct {
		ID    int            `db:"id"`
		Name  string         `db:"name"`
		Image sql.NullString `db:"image"`
	}
	if err = tx.Select(&albums, "SELECT id, name, image FROM album ORDER BY id"); err != nil {
		return
	}
	var changed []AlbumV3
	for _, album := range albums {
		image := images[album.ID]
		if image != "" {
			matched++
		}
		if image == album.Image.String {
			continue
		}
		if _, err = tx.Exec("UPDATE album SET image = NULLIF($1, '') WHERE id = $2", image, album.ID); err != nil {
			return
		}
		changed = append(changed, AlbumV3{ID: album.ID, Name: album.Name, URI: store.albumURI(album.ID), Image: nullStringToPtr(sql.NullString{String: image, Valid: true})})
	}
	if err = tx.Commit(); err != nil {
		return
	}

	slog.Info("Replaced album images", "images", len(entries), "matched", matched, "changed", len(changed))
	// One at a time and in the background, as there can be more events than fit in the request timeout.
	runInBackground(func() {
		for _, album := range changed {
			store.Loganne.albumPost("albumUpdated", "Album \""+album.Name+"\" image changed", album, true, "detail")
		}
	})
	return
}

// parseAlbumImages validates a request body, returning each entry both parsed and as sent.
func parseAlbumImages(body []byte) (entries []albumImageEntry, raw []json.RawMessage, code string, err error) {
	var input struct {
		Images []json.RawMessage `json:"images"`
	}
	if err = json.Unmarshal(body, &input); err != nil {
		return nil, nil, "bad_request", fmt.Errorf("Request body isn't valid JSON: %w", err)
	}
	if len(input.Images) == 0 {
		return nil, nil, "bad_request", fmt.Errorf("Request body must include a non-empty \"images\" array")
	}
	entries = make([]albumImageEntry, len(input.Images))
	listedIn := map[string]int{}
	for i, image := range input.Images {
		if err = json.Unmarshal(image, &entries[i]); err != nil {
			return nil, nil, "bad_request", fmt.Errorf("images[%d] isn't valid: %w", i, err)
		}
		if !predicateconfig.IsHTTPURL(entries[i].URL) {
			return nil, nil, "invalid_image", fmt.Errorf("images[%d].url must be an http or https URL", i)
		}
		if len(entries[i].TrackURLs) == 0 {
			return nil, nil, "bad_request", fmt.Errorf("images[%d].trackUrls must be a non-empty array", i)
		}
		for _, url := range entries[i].TrackURLs {
			if other, seen := listedIn[url]; seen && other != i {
				return nil, nil, "bad_request", fmt.Errorf("images[%d] and images[%d] list the same track URL", other, i)
			}
			listedIn[url] = i
		}
	}
	return entries, input.Images, "", nil
}

// albumImagesController handles PUT /v3/albums/images.
func (store Datastore) albumImagesController(w http.ResponseWriter, r *http.Request) {
	if r.Method != "PUT" {
		MethodNotAllowed(w, []string{"PUT"})
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeV3Error(w, err)
		return
	}
	entries, raw, code, err := parseAlbumImages(body)
	if err != nil {
		writeV3ErrorResponse(w, http.StatusBadRequest, err.Error(), code)
		return
	}
	matched, unmatched, err := store.replaceAlbumImages(entries)
	if err != nil {
		writeV3Error(w, err)
		return
	}
	result := albumImagesResult{Matched: matched, Unmatched: []json.RawMessage{}}
	for _, i := range unmatched {
		result.Unmatched = append(result.Unmatched, raw[i])
	}
	writeJSONResponse(w, result, nil)
}
