package main

import (
	"net/http"

	"github.com/jmoiron/sqlx"

	"lucos_media_metadata_api/predicateconfig"
)

// validateImage rejects an image which is neither absent, empty (clear) nor an http(s) URL.
// It writes the error response itself and returns false if the image is invalid.
func validateImage(w http.ResponseWriter, image *string) bool {
	if image != nil && *image != "" && !predicateconfig.IsHTTPURL(*image) {
		writeV3ErrorResponse(w, http.StatusBadRequest, "image must be an http or https URL", "invalid_image")
		return false
	}
	return true
}

// optionalFieldChanged reports whether an update's optional field differs from the stored one.
// A nil update leaves it alone.
func optionalFieldChanged(current, update *string) bool {
	if update == nil {
		return false
	}
	if current == nil {
		return *update != ""
	}
	return *current != *update
}

// addEntityImages sets Image on the album and artist tags of the given tracks,
// using one query per entity type however many tracks there are.
func (store Datastore) addEntityImages(tracks ...*Track) error {
	entities := []struct {
		table   string // also the predicate ID
		parseID func(string) (int, error)
	}{
		{"album", ParseAlbumIDFromURI},
		{"artist", ParseArtistIDFromURI},
	}
	for _, entity := range entities {
		tagsByID := map[int][]*Tag{}
		for _, track := range tracks {
			for i := range track.Tags {
				tag := &track.Tags[i]
				if tag.PredicateID != entity.table {
					continue
				}
				if id, err := entity.parseID(tag.URI); err == nil {
					tagsByID[id] = append(tagsByID[id], tag)
				}
			}
		}
		if len(tagsByID) == 0 {
			continue
		}
		ids := make([]int, 0, len(tagsByID))
		for id := range tagsByID {
			ids = append(ids, id)
		}
		query, args, err := sqlx.In("SELECT id, image FROM "+entity.table+" WHERE image IS NOT NULL AND id IN (?)", ids)
		if err != nil {
			return err
		}
		var rows []struct {
			ID    int    `db:"id"`
			Image string `db:"image"`
		}
		if err := store.DB.Select(&rows, query, args...); err != nil {
			return err
		}
		for _, row := range rows {
			for _, tag := range tagsByID[row.ID] {
				tag.Image = row.Image
			}
		}
	}
	return nil
}

// addEntityImagesToAll is addEntityImages for a slice of tracks.
func (store Datastore) addEntityImagesToAll(tracks []Track) error {
	pointers := make([]*Track, len(tracks))
	for i := range tracks {
		pointers[i] = &tracks[i]
	}
	return store.addEntityImages(pointers...)
}
