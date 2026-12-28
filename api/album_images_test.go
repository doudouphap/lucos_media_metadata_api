package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// setupAlbums creates an album per size given, with that many tracks, then `loose` tracks on no album.
// Track URLs are http://example.org/1, /2 and so on, in that order.
func setupAlbums(test *testing.T, loose int, sizes ...int) {
	test.Helper()
	clearData()
	previous := runInBackground
	runInBackground = func(work func()) { work() }
	test.Cleanup(func() { runInBackground = previous })
	track := 0
	addTrack := func(tags string) {
		track++
		apiCall(test, "PUT", fmt.Sprintf("/v3/tracks?url=http%%3A%%2F%%2Fexample.org%%2F%d", track), fmt.Sprintf(`{"fingerprint":"f%d","duration":1,"url":"http://example.org/%d","tags":{%s}}`, track, track, tags), 200)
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

func imageEntry(image string, tracks ...int) string {
	urls := make([]string, len(tracks))
	for i, track := range tracks {
		urls[i] = fmt.Sprintf(`"http://example.org/%d"`, track)
	}
	return fmt.Sprintf(`{"url":"%s","trackUrls":[%s]}`, image, strings.Join(urls, ","))
}

func putImages(test *testing.T, status int, entries ...string) string {
	test.Helper()
	return apiCall(test, "PUT", "/v3/albums/images", `{"images":[`+strings.Join(entries, ",")+`]}`, status)
}

func assertAlbumImage(test *testing.T, id int, image string) {
	test.Helper()
	expected := fmt.Sprintf(`{"id":%d,"name":"Album %d","uri":"/albums/%d"}`, id, id, id)
	if image != "" {
		expected = fmt.Sprintf(`{"id":%d,"name":"Album %d","uri":"/albums/%d","image":"%s"}`, id, id, id, image)
	}
	makeRequest(test, "GET", fmt.Sprintf("/v3/albums/%d", id), "", 200, expected, true)
}

func assertResult(test *testing.T, body string, matched int, unmatched ...string) {
	test.Helper()
	expected := fmt.Sprintf(`{"matched":%d,"unmatched":[%s]}`, matched, strings.Join(unmatched, ","))
	if equal, err := AreEqualJSON(body, expected); err != nil || !equal {
		test.Errorf("expected %s, got %s", expected, body)
	}
}

func TestAlbumImagesMatchingAndUnmatched(test *testing.T) {
	setupAlbums(test, 1, 2)
	assertResult(test, putImages(test, 200, imageEntry(testImage, 1, 2), imageEntry(otherTestImage, 3)), 1, imageEntry(otherTestImage, 3))
	assertAlbumImage(test, 1, testImage)
}

func TestAlbumImagesExactlyHalfIsNotAMatch(test *testing.T) {
	// Half of the listed tracks are on the album
	setupAlbums(test, 2, 2)
	assertResult(test, putImages(test, 200, imageEntry(testImage, 1, 2, 3, 4)), 0, imageEntry(testImage, 1, 2, 3, 4))
	assertAlbumImage(test, 1, "")
	// Half of the album's tracks are listed
	setupAlbums(test, 0, 4)
	assertResult(test, putImages(test, 200, imageEntry(testImage, 1, 2)), 0, imageEntry(testImage, 1, 2))
	assertAlbumImage(test, 1, "")
}

func TestAlbumImagesClearsOtherAlbums(test *testing.T) {
	setupAlbums(test, 0, 1, 1)
	apiCall(test, "PUT", "/v3/albums/2", `{"name":"Album 2","image":"`+otherTestImage+`"}`, 200)
	putImages(test, 200, imageEntry(testImage, 1))
	assertAlbumImage(test, 1, testImage)
	assertAlbumImage(test, 2, "")
}

func TestAlbumImagesUnknownAndRepeatedURLs(test *testing.T) {
	// Unknown URLs don't count against the match
	setupAlbums(test, 1, 3)
	assertResult(test, putImages(test, 200, imageEntry(testImage, 1, 2, 90, 91, 92)), 1)
	// Repeats don't count twice, either towards the album or against it
	assertResult(test, putImages(test, 200, imageEntry(testImage, 1, 1, 1)), 0, imageEntry(testImage, 1, 1, 1))
	assertResult(test, putImages(test, 200, imageEntry(testImage, 1, 2, 4, 4, 4)), 1)
}

func TestAlbumImagesSameImageTwice(test *testing.T) {
	setupAlbums(test, 1, 1, 1)
	assertResult(test, putImages(test, 200, imageEntry(testImage, 1), imageEntry(testImage, 2), imageEntry(testImage, 3)), 2, imageEntry(testImage, 3))
	assertAlbumImage(test, 1, testImage)
	assertAlbumImage(test, 2, testImage)
}

func TestAlbumImagesLoganne(test *testing.T) {
	setupAlbums(test, 0, 1, 1)
	before := loganneRequestCount
	putImages(test, 200, imageEntry(testImage, 1))
	assertEqual(test, "events for one changed album", before+1, loganneRequestCount)
	assertEqual(test, "type", "albumUpdated", lastLoganneType)
	assertEqual(test, "message", `Album "Album 1" image changed`, lastLoganneMessage)
	assertEqual(test, "level", "detail", lastLoganneLevel)
	assertEqual(test, "url included", true, lastLoganneAlbumWithURL)
	putImages(test, 200, imageEntry(testImage, 1))
	assertEqual(test, "events for a repeated request", before+1, loganneRequestCount)
	putImages(test, 200, imageEntry(testImage, 2))
	assertEqual(test, "events for one set and one cleared", before+3, loganneRequestCount)
}

func TestAlbumImagesLoganneIsSentInTheBackground(test *testing.T) {
	setupAlbums(test, 0, 1)
	var pending func()
	runInBackground = func(work func()) { pending = work }
	before := loganneRequestCount
	putImages(test, 200, imageEntry(testImage, 1))
	assertEqual(test, "events before the background work", before, loganneRequestCount)
	pending()
	assertEqual(test, "events after it", before+1, loganneRequestCount)
}

func TestAlbumImagesErrorsChangeNothing(test *testing.T) {
	setupAlbums(test, 0, 1)
	apiCall(test, "PUT", "/v3/albums/1", `{"name":"Album 1","image":"`+otherTestImage+`"}`, 200)
	before := loganneRequestCount
	valid := imageEntry(testImage, 1)
	for body, code := range map[string]string{
		`not json`:      "bad_request",
		`{}`:            "bad_request",
		`{"images":[]}`: "bad_request",
		`{"images":[` + valid + `,{"url":"` + testImage + `"}]}`:                "bad_request",
		`{"images":[` + valid + `,{"url":"` + testImage + `","trackUrls":[]}]}`: "bad_request",
		`{"images":[` + valid + `,` + imageEntry(otherTestImage, 1) + `]}`:      "bad_request",
		`{"images":[` + valid + `,{"trackUrls":["x"]}]}`:                        "invalid_image",
		`{"images":[` + valid + `,{"url":"","trackUrls":["x"]}]}`:               "invalid_image",
		`{"images":[` + valid + `,{"url":"ftp://a/b","trackUrls":["x"]}]}`:      "invalid_image",
	} {
		assertContains(test, apiCall(test, "PUT", "/v3/albums/images", body, 400), `"code":"`+code+`"`)
	}
	assertAlbumImage(test, 1, otherTestImage)
	assertEqual(test, "events", before, loganneRequestCount)
}

func TestAlbumImagesMethodAndScopes(test *testing.T) {
	setupAlbums(test, 0, 1)
	for _, method := range []string{"GET", "POST", "DELETE"} {
		makeRequestWithUnallowedMethod(test, "/v3/albums/images", method, []string{"PUT"})
	}
	server.Close()
	server = nil
	store := DBInit("testrouting.sqlite", MockLoganne{})
	scoped := httptest.NewServer(FrontController(store, "writer:test=writekey|media-metadata:write;reader:test=readkey|media-metadata:read"))
	defer scoped.Close()
	for key, status := range map[string]int{"writekey": 200, "readkey": 403} {
		request, _ := http.NewRequest("PUT", scoped.URL+"/v3/albums/images", strings.NewReader(`{"images":[`+imageEntry(testImage, 1)+`]}`))
		request.Header.Set("Authorization", "bearer "+key)
		response, body := rawCall(test, request)
		if response.StatusCode != status {
			test.Errorf("%s: expected %d, got %d: %s", key, status, response.StatusCode, body)
		}
	}
}
