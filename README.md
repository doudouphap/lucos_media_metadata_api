# lucos_media_metadata_api
An API for managing media metadata.


## Dependencies

* docker
* docker compose

## Build-time Dependencies

* [Golang](https://golang.org/)
* github.com/mattn/go-sqlite3
* github.com/jmoiron/sqlx

## Running
`nice -19 docker compose up -d --no-build`

## Building
The build is configured to run in Dockerhub when a commit is pushed to the `main` branch in github.

## Running locally

* Install the build-time dependencies (see above)
* Run `go install`
* Run `lucos_media_metadata_api`

(The install command should add this to your $GOBIN.  Make sure you've added this to your $PATH correctly to find the command)

Accepts the following environment variables:

* *PORT* The tcp port to listen on.  Defaults to 8080

## Testing
Run `go test ./...`

[![CircleCI](https://circleci.com/gh/lucas42/lucos_media_metadata_api.svg?style=shield)](https://circleci.com/gh/lucas42/lucos_media_metadata_api)

For code coverage, run tests with:
`go test ./... -coverprofile=coverage.out`
Then, to view coverage report in browser, run:
`go tool cover -html=coverage.out`


## Images

This API stores image URLs; the images themselves are held elsewhere (normally lucos_images). Every URL must be `http` or `https`. All are published in RDF as `foaf:depiction`.

**Tracks** use the `img` tag, which holds one URL as both `name` and `uri` (send either or both):

```
PATCH /v3/tracks/{id}
{"tags": {"img": [{"name": "https://images.l42.eu/images/..."}]}}
```

Send `"img": []` to remove it. A change to `img` alone is sent to Loganne at level `detail`.

**Albums and artists** have an optional `image` field, accepted by `POST /v3/albums`, `PUT /v3/albums/{id}` and the `artists` equivalents. On `PUT`, leaving `image` out keeps it and `""` clears it. `name` is still required. When merging, the target keeps its image, or takes the first one from the sources.

**Matching images to albums by their tracks.** `PUT /v3/albums/images` takes a full list of images, each with the URLs of the tracks it goes with:

```
PUT /v3/albums/images
{"images": [{"url": "https://images.l42.eu/images/...", "trackUrls": ["https://private.l42.eu/...", "https://private.l42.eu/..."]}]}
```

An image belongs to an album if more than half of the tracks listed with it are on that album, **and** more than half of the album's tracks are listed with it. Only URLs which are the `url` of a track in this API count; others are ignored, and a repeat within one image counts once.

Every matching album gets the image, and **every other album has its image cleared: each request replaces any album image set another way**. This happens in one transaction, so if anything fails, nothing changes. An `albumUpdated` event at level `detail` is sent to Loganne in the background for each album whose image changed.

The response gives the number of albums which now have an image, and the entries which matched none, as they were sent:

```
{"matched": 239, "unmatched": [{"url": "...", "trackUrls": ["..."]}]}
```

A request is refused with a `400` if it isn't valid JSON, `images` is missing or empty, an entry's `trackUrls` is missing or empty, or the same track URL is listed in two entries (`bad_request`), or an entry's `url` isn't an `http` or `https` URL (`invalid_image`).

Wherever a track is returned, its `album` and `artist` tags include the `image` of each, if it has one. That field is read-only.

## Backing Up
Copy the file from the docker host at /var/lib/docker/volumes/lucos_media_metadata_api_db/_data/media.sqlite
For example:
cp /var/lib/docker/volumes/lucos_media_metadata_api_db/_data/media.sqlite manual-backups/media-`date +%F`.sqlite