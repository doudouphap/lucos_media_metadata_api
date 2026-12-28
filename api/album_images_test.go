package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"
)

// setupAlbums creates an album per size given, with that many tracks, then `loose` tracks on no album.
// Track fingerprints are f1, f2 and so on, in that order.
func setupAlbums(test *testing.T, loose int, sizes ...int) {
	test.Helper()
	clearData()
	track := 0
	addTrack := func(tags string) {
		track++
		apiCall(test, "PUT", fmt.Sprintf("/v3/tracks?fingerprint=f%d", track), fmt.Sprintf(`{"fingerprint":"f%d","duration":1,"url":"http://example.org/%d","tags":{%s}}`, track, track, tags), 200)
	}
	for i, size := range sizes {
		apiCall(test, "POST", "/v3/albums", fmt.Sprintf(`{"name":"Album %d"}`, i+1), 201)
		for range size {
			addTrack(fmt.Sprintf(`"album":[{"uri":"/albums/%d"}]`, i+1))
		}
	}
	for range loose {
		addTrack("")
	}
}

func imageBody(image string, tracks ...int) string {
	fingerprints := make([]string, len(tracks))
	for i, track := range tracks {
		fingerprints[i] = fmt.Sprintf(`"f%d"`, track)
	}
	return fmt.Sprintf(`{"image":"%s","trackFingerprints":[%s]}`, image, strings.Join(fingerprints, ","))
}

func albumJSON(id int, image string) string {
	if image == "" {
		return fmt.Sprintf(`{"id":%d,"name":"Album %d","uri":"/albums/%d"}`, id, id, id)
	}
	return fmt.Sprintf(`{"id":%d,"name":"Album %d","uri":"/albums/%d","image":"%s"}`, id, id, id, image)
}

func assertAlbumImage(test *testing.T, id int, image string) {
	test.Helper()
	makeRequest(test, "GET", fmt.Sprintf("/v3/albums/%d", id), "", 200, albumJSON(id, image), true)
}

// putImage sends the request and checks the status, the Album-Action header and the returned album.
func putImage(test *testing.T, body string, ifNoneMatch string, action string, id int, image string) {
	test.Helper()
	request := basicRequest(test, "PUT", "/v3/albums/image", body)
	if ifNoneMatch != "" {
		request.Header.Set("If-None-Match", ifNoneMatch)
	}
	response, responseBody := rawCall(test, request)
	assertEqual(test, "status", 200, response.StatusCode)
	assertEqual(test, "Album-Action", action, response.Header.Get("Album-Action"))
	if equal, err := AreEqualJSON(responseBody, albumJSON(id, image)); err != nil || !equal {
		test.Errorf("expected %s, got %s", albumJSON(id, image), responseBody)
	}
}

func assertNoMatch(test *testing.T, body string) {
	test.Helper()
	response := apiCall(test, "PUT", "/v3/albums/image", body, 404)
	assertContains(test, response, `"code":"no_match"`)
	assertContains(test, response, `"error":"No album matches these tracks"`)
}

func TestAlbumImageMatchChangesOnlyThatAlbum(test *testing.T) {
	setupAlbums(test, 0, 2, 2)
	apiCall(test, "PUT", "/v3/albums/2", `{"name":"Album 2","image":"`+otherTestImage+`"}`, 200)
	putImage(test, imageBody(testImage, 1, 2), "", "albumUpdated", 1, testImage)
	assertAlbumImage(test, 1, testImage)
	assertAlbumImage(test, 2, otherTestImage)
}

func TestAlbumImageNoMatch(test *testing.T) {
	setupAlbums(test, 2, 1)
	before := loganneRequestCount
	assertNoMatch(test, imageBody(testImage, 2, 3))
	assertNoMatch(test, imageBody(testImage, 90, 91))
	assertAlbumImage(test, 1, "")
	assertEqual(test, "events", before, loganneRequestCount)
}

func TestAlbumImageExactlyHalfIsNotAMatch(test *testing.T) {
	// Half of the listed tracks are on the album
	setupAlbums(test, 2, 2)
	assertNoMatch(test, imageBody(testImage, 1, 2, 3, 4))
	assertAlbumImage(test, 1, "")
	// Half of the album's tracks are listed
	setupAlbums(test, 0, 4)
	assertNoMatch(test, imageBody(testImage, 1, 2))
	assertAlbumImage(test, 1, "")
}

func TestAlbumImageUnknownAndRepeatedFingerprints(test *testing.T) {
	// Unknown fingerprints don't count against the match
	setupAlbums(test, 1, 3)
	putImage(test, imageBody(testImage, 1, 2, 90, 91, 92), "", "albumUpdated", 1, testImage)
	// Repeats don't count twice, either towards the album or against it
	assertNoMatch(test, imageBody(testImage, 1, 1, 1))
	putImage(test, imageBody(testImage, 1, 2, 4, 4, 4), "", "noChange", 1, testImage)
}

func TestAlbumImageIfNoneMatch(test *testing.T) {
	setupAlbums(test, 0, 1)
	// With no image yet, the header doesn't stop one being set
	putImage(test, imageBody(otherTestImage, 1), "*", "albumUpdated", 1, otherTestImage)
	putImage(test, imageBody(testImage, 1), "*", "noChange", 1, otherTestImage)
	assertAlbumImage(test, 1, otherTestImage)
	// Any other value is ignored
	putImage(test, imageBody(testImage, 1), `"abc"`, "albumUpdated", 1, testImage)
	putImage(test, imageBody(otherTestImage, 1), "", "albumUpdated", 1, otherTestImage)
}

func TestAlbumImageNoChangeDoesNotWaitForWriters(test *testing.T) {
	setupAlbums(test, 0, 1)
	putImage(test, imageBody(testImage, 1), "", "albumUpdated", 1, testImage)
	other := sqlx.MustConnect("sqlite3", "testrouting.sqlite")
	defer other.Close()
	writer := other.MustBegin()
	defer func() { _ = writer.Rollback() }()
	writer.MustExec("UPDATE album SET image = image")

	start := time.Now()
	putImage(test, imageBody(testImage, 1), "", "noChange", 1, testImage)
	putImage(test, imageBody(otherTestImage, 1), "*", "noChange", 1, testImage)
	assertNoMatch(test, imageBody(testImage, 90))
	if waited := time.Since(start); waited > 5*time.Second {
		test.Errorf("requests waited %s for another writer", waited)
	}
}

func TestAlbumImageRechecksBeforeWriting(test *testing.T) {
	defer func() { beforeAlbumImageWrite = func() {} }()
	// An image set in the meantime isn't overwritten with If-None-Match: *
	setupAlbums(test, 0, 1)
	beforeAlbumImageWrite = func() {
		apiCall(test, "PUT", "/v3/albums/1", `{"name":"Album 1","image":"`+otherTestImage+`"}`, 200)
	}
	putImage(test, imageBody(testImage, 1), "*", "noChange", 1, otherTestImage)
	assertAlbumImage(test, 1, otherTestImage)

	// Nor is an album written which no longer matches
	setupAlbums(test, 0, 1)
	beforeAlbumImageWrite = func() {
		apiCall(test, "PATCH", "/v3/tracks/1", `{"tags":{"album":[]}}`, 200)
	}
	assertNoMatch(test, imageBody(testImage, 1))
	assertAlbumImage(test, 1, "")
}

func TestAlbumImageLoganne(test *testing.T) {
	for _, header := range []string{"", "*"} {
		setupAlbums(test, 0, 1)
		before := loganneRequestCount
		putImage(test, imageBody(testImage, 1), header, "albumUpdated", 1, testImage)
		assertEqual(test, "events", before+1, loganneRequestCount)
		assertEqual(test, "type", "albumUpdated", lastLoganneType)
		assertEqual(test, "message", `Album "Album 1" image changed`, lastLoganneMessage)
		assertEqual(test, "level", "detail", lastLoganneLevel)
		assertEqual(test, "url included", true, lastLoganneAlbumWithURL)
		putImage(test, imageBody(testImage, 1), header, "noChange", 1, testImage)
		assertEqual(test, "events for a repeated request", before+1, loganneRequestCount)
	}
}

func TestAlbumImageErrors(test *testing.T) {
	setupAlbums(test, 0, 1)
	apiCall(test, "PUT", "/v3/albums/1", `{"name":"Album 1","image":"`+otherTestImage+`"}`, 200)
	before := loganneRequestCount
	const invalidJSON = "Request body must be valid JSON"
	const noTracks = `Request body must include a non-empty \"trackFingerprints\" array`
	const badImage = "image must be an http or https URL"
	cases := []struct{ body, code, message string }{
		{`not json`, "bad_request", invalidJSON},
		{`[]`, "bad_request", invalidJSON},
		{`{"image":5,"trackFingerprints":["f1"]}`, "bad_request", invalidJSON},
		{`{"image":"` + testImage + `","trackFingerprints":"f1"}`, "bad_request", invalidJSON},
		{`{"image":"` + testImage + `","trackFingerprints":[1]}`, "bad_request", invalidJSON},
		{`{"image":"` + testImage + `"}`, "bad_request", noTracks},
		{`{"image":"","trackFingerprints":[]}`, "bad_request", noTracks},
		{`{"trackFingerprints":["f1"]}`, "invalid_image", badImage},
		{`{"image":"","trackFingerprints":["f1"]}`, "invalid_image", badImage},
		{`{"image":null,"trackFingerprints":["f1"]}`, "invalid_image", badImage},
		{`{"image":"ftp://a/b","trackFingerprints":["unknown"]}`, "invalid_image", badImage},
	}
	for _, testCase := range cases {
		response := apiCall(test, "PUT", "/v3/albums/image", testCase.body, 400)
		assertContains(test, response, `"code":"`+testCase.code+`"`)
		assertContains(test, response, `"error":"`+testCase.message+`"`)
	}
	assertAlbumImage(test, 1, otherTestImage)
	assertEqual(test, "events", before, loganneRequestCount)
}

func TestAlbumImageMethodAndScopes(test *testing.T) {
	setupAlbums(test, 0, 1)
	for _, method := range []string{"GET", "POST", "DELETE"} {
		makeRequestWithUnallowedMethod(test, "/v3/albums/image", method, []string{"PUT"})
	}
	store := DBInit("testrouting.sqlite", MockLoganne{})
	scoped := httptest.NewServer(FrontController(store, "writer:test=writekey|media-metadata:write;reader:test=readkey|media-metadata:read"))
	defer scoped.Close()
	for key, status := range map[string]int{"writekey": 200, "readkey": 403} {
		request, _ := http.NewRequest("PUT", scoped.URL+"/v3/albums/image", strings.NewReader(imageBody(testImage, 1)))
		request.Header.Set("Authorization", "bearer "+key)
		response, body := rawCall(test, request)
		if response.StatusCode != status {
			test.Errorf("%s: expected %d, got %d: %s", key, status, response.StatusCode, body)
		}
	}
}
