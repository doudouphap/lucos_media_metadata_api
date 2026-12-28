package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

const (
	testImage      = "https://images.l42.eu/images/aaa"
	otherTestImage = "https://images.l42.eu/images/bbb"
)

// apiCall makes a request, checks the status and returns the response body.
func apiCall(test *testing.T, method string, path string, body string, status int) string {
	test.Helper()
	response, responseBody := rawCall(test, basicRequest(test, method, path, body))
	if response.StatusCode != status {
		test.Fatalf("%s %s: expected %d, got %d: %s", method, path, status, response.StatusCode, responseBody)
	}
	return responseBody
}

func rawCall(test *testing.T, request *http.Request) (*http.Response, string) {
	test.Helper()
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		test.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		test.Fatal(err)
	}
	return response, string(body)
}

func assertContains(test *testing.T, body string, substring string) {
	test.Helper()
	if !strings.Contains(body, substring) {
		test.Errorf("expected %q in %s", substring, body)
	}
}

func setupTrackWithImages(test *testing.T) {
	test.Helper()
	clearData()
	apiCall(test, "PUT", "/v3/tracks?url=http%3A%2F%2Fexample.org%2Fa", `{"fingerprint":"a","duration":1,"url":"http://example.org/a","tags":{"title":[{"name":"Song"}]}}`, 200)
	apiCall(test, "POST", "/v3/albums", `{"name":"An Album","image":"`+testImage+`"}`, 201)
	apiCall(test, "POST", "/v3/artists", `{"name":"An Artist","image":"`+otherTestImage+`"}`, 201)
	apiCall(test, "PATCH", "/v3/tracks/1", `{"tags":{"album":[{"uri":"/albums/1"}],"artist":[{"uri":"/artists/1"}]}}`, 200)
}

func TestTrackImageStoredAsNameAndURI(test *testing.T) {
	for _, value := range []string{`{"name":"` + testImage + `"}`, `{"uri":"` + testImage + `"}`, `{"name":"` + testImage + `","uri":"` + testImage + `"}`} {
		setupTrackWithImages(test)
		apiCall(test, "PATCH", "/v3/tracks/1", `{"tags":{"img":[`+value+`]}}`, 200)
		assertContains(test, apiCall(test, "GET", "/v3/tracks/1", "", 200), `"img":[{"name":"`+testImage+`","uri":"`+testImage+`"}]`)
	}
}

func TestTrackImageLoganne(test *testing.T) {
	setupTrackWithImages(test)
	apiCall(test, "PATCH", "/v3/tracks/1", `{"tags":{"img":[{"name":"`+testImage+`"}]}}`, 200)
	assertEqual(test, "level", "detail", lastLoganneLevel)
	assertEqual(test, "message", `Track "Song" image changed`, lastLoganneMessage)

	before := loganneRequestCount
	for _, value := range []string{`{"name":"` + testImage + `"}`, `{"uri":"` + testImage + `"}`} {
		apiCall(test, "PATCH", "/v3/tracks/1", `{"tags":{"img":[`+value+`]}}`, 200)
	}
	assertEqual(test, "events for unchanged image", before, loganneRequestCount)

	apiCall(test, "PATCH", "/v3/tracks/1", `{"tags":{"img":[]}}`, 200)
	assertEqual(test, "level on removal", "detail", lastLoganneLevel)
	assertEqual(test, "events for removal", before+1, loganneRequestCount)
	apiCall(test, "PATCH", "/v3/tracks/1", `{"tags":{"img":[]}}`, 200)
	assertEqual(test, "events for repeated removal", before+1, loganneRequestCount)
}

func TestInvalidImagesRejected(test *testing.T) {
	setupTrackWithImages(test)
	for _, url := range []string{"ftp://example.org/a.jpg", "javascript:alert(1)", "/relative.jpg", "https://", "https://example.org/a b.jpg", "https://example.org/a>.jpg"} {
		apiCall(test, "PATCH", "/v3/tracks/1", `{"tags":{"img":[{"name":"`+url+`"}]}}`, 400)
		apiCall(test, "PATCH", "/v3/tracks?p.title=Song", `{"tags":{"img":[{"name":"`+url+`"}]}}`, 400)
		for _, entity := range []string{"albums", "artists"} {
			apiCall(test, "POST", "/v3/"+entity, `{"name":"New","image":"`+url+`"}`, 400)
			apiCall(test, "PUT", "/v3/"+entity+"/1", `{"name":"New","image":"`+url+`"}`, 400)
		}
	}
	apiCall(test, "PATCH", "/v3/tracks/1", `{"tags":{"img":[{"name":"`+testImage+`","uri":"`+otherTestImage+`"}]}}`, 400)
	apiCall(test, "PATCH", "/v3/tracks/1", `{"tags":{"img":[{"name":"`+testImage+`"},{"name":"`+otherTestImage+`"}]}}`, 400)
}

func TestEntityImageSetKeptAndCleared(test *testing.T) {
	for _, entity := range []string{"albums", "artists"} {
		clearData()
		path := "/v3/" + entity + "/1"
		apiCall(test, "POST", "/v3/"+entity, `{"name":"Thing"}`, 201)

		apiCall(test, "PUT", path, `{"name":"Thing","image":"`+testImage+`"}`, 200)
		assertContains(test, apiCall(test, "GET", path, "", 200), `"image":"`+testImage+`"`)
		assertContains(test, apiCall(test, "GET", "/v3/"+entity, "", 200), `"image":"`+testImage+`"`)

		before := loganneRequestCount
		assertContains(test, apiCall(test, "PUT", path, `{"name":"Thing","image":"`+testImage+`"}`, 200), testImage)
		assertContains(test, apiCall(test, "PUT", path, `{"name":"Thing"}`, 200), testImage)
		assertEqual(test, entity+" events for unchanged values", before, loganneRequestCount)

		assertContains(test, apiCall(test, "PUT", path, `{"name":"Renamed"}`, 200), testImage)

		cleared := apiCall(test, "PUT", path, `{"name":"Renamed","image":""}`, 200)
		if strings.Contains(cleared, "image") {
			test.Errorf("%s: image not cleared: %s", entity, cleared)
		}
		before = loganneRequestCount
		apiCall(test, "PUT", path, `{"name":"Renamed","image":""}`, 200)
		assertEqual(test, entity+" events for repeated clear", before, loganneRequestCount)
	}
}

func TestMergeKeepsOrInheritsImage(test *testing.T) {
	for _, entity := range []string{"albums", "artists"} {
		clearData()
		apiCall(test, "POST", "/v3/"+entity, `{"name":"Target"}`, 201)
		apiCall(test, "POST", "/v3/"+entity, `{"name":"Plain"}`, 201)
		apiCall(test, "POST", "/v3/"+entity, `{"name":"Pictured","image":"`+testImage+`"}`, 201)
		assertContains(test, apiCall(test, "POST", "/v3/"+entity+"/merge", `{"targetId":1,"sourceIds":[2,3]}`, 200), testImage)
		assertContains(test, apiCall(test, "GET", "/v3/"+entity+"/1", "", 200), testImage)

		apiCall(test, "POST", "/v3/"+entity, `{"name":"Other","image":"`+otherTestImage+`"}`, 201)
		apiCall(test, "POST", "/v3/"+entity+"/merge", `{"targetId":1,"sourceIds":[4]}`, 200)
		assertContains(test, apiCall(test, "GET", "/v3/"+entity+"/1", "", 200), testImage)
	}
}

func TestTracksIncludeAlbumAndArtistImages(test *testing.T) {
	setupTrackWithImages(test)
	apiCall(test, "PUT", "/v3/collections/mix", `{"name":"Mix"}`, 200)
	apiCall(test, "PUT", "/v3/collections/mix/1", "", 200)
	apiCall(test, "PUT", "/v3/tracks/1/weighting", "5", 200)

	for _, path := range []string{
		"/v3/tracks/1",
		"/v3/tracks",
		"/v3/tracks?p.title=Song",
		"/v3/tracks/random",
		"/v3/collections/mix",
		"/v3/collections/mix/random",
	} {
		body := apiCall(test, "GET", path, "", 200)
		assertContains(test, body, `"album":[{"name":"An Album","uri":"/albums/1","image":"`+testImage+`"}]`)
		assertContains(test, body, `"artist":[{"name":"An Artist","uri":"/artists/1","image":"`+otherTestImage+`"}]`)
	}
}

func TestImagesInRDF(test *testing.T) {
	test.Setenv("APP_ORIGIN", "http://localhost")
	setupTrackWithImages(test)
	apiCall(test, "PATCH", "/v3/tracks/1", `{"tags":{"img":[{"name":"https://example.org/track.jpg"}]}}`, 200)
	for path, image := range map[string]string{
		"/v3/tracks/1":  "https://example.org/track.jpg",
		"/v3/albums/1":  testImage,
		"/v3/artists/1": otherTestImage,
	} {
		request := basicRequest(test, "GET", path, "")
		request.Header.Set("Accept", "text/turtle")
		_, body := rawCall(test, request)
		assertContains(test, body, "<http://xmlns.com/foaf/0.1/depiction>")
		assertContains(test, body, "<"+image+">")
	}
}

func TestTrackImageLoganneWithIfNoneMatch(test *testing.T) {
	cases := []struct {
		name, existingTags, url, message, level string
	}{
		{"only img missing", `"title":[{"name":"Song"}]`, "http://example.org/a", `Track "Song" image changed`, "detail"},
		{"img and title missing", ``, "http://example.org/a", `Track "Song" updated`, "routine"},
		{"img missing and url changing", `"title":[{"name":"Song"}]`, "http://example.org/moved", `Track "Song" updated`, "routine"},
	}
	for _, testCase := range cases {
		clearData()
		apiCall(test, "PUT", "/v3/tracks?fingerprint=a", `{"fingerprint":"a","duration":1,"url":"http://example.org/a","tags":{`+testCase.existingTags+`}}`, 200)
		before := loganneRequestCount
		request := basicRequest(test, "PUT", "/v3/tracks?fingerprint=a", `{"fingerprint":"a","duration":1,"url":"`+testCase.url+`","tags":{"title":[{"name":"Song"}],"img":[{"name":"`+testImage+`"}]}}`)
		request.Header.Set("If-None-Match", "*")
		response, body := rawCall(test, request)
		assertEqual(test, testCase.name+" status "+body, 200, response.StatusCode)
		assertEqual(test, testCase.name+" events", before+1, loganneRequestCount)
		assertEqual(test, testCase.name+" message", testCase.message, lastLoganneMessage)
		assertEqual(test, testCase.name+" level", testCase.level, lastLoganneLevel)
	}
}
