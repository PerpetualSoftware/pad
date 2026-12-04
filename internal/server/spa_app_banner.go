package server

import (
	"bytes"
	"html"
	"net/http"
	"regexp"
	"strings"

	"github.com/PerpetualSoftware/pad/internal/store"
)

var itemPathSegment = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func itemShapedPath(r *http.Request) (string, bool) {
	path := r.URL.Path
	if r.URL.RawPath != "" || len(path) > 2048 || !strings.HasPrefix(path, "/") || strings.HasSuffix(path, "/") {
		return "", false
	}
	segments := strings.Split(path[1:], "/")
	if len(segments) != 4 {
		return "", false
	}
	for _, segment := range segments {
		if !itemPathSegment.MatchString(segment) {
			return "", false
		}
	}
	username := strings.ToLower(segments[0])
	if store.IsReservedUsername(username) {
		return "", false
	}
	switch username {
	case "activate", "claim", "setup", "verify-email", "mcp", ".well-known":
		return "", false
	}
	switch strings.ToLower(segments[2]) {
	case "insights", "playbooks", "tags":
		return "", false
	}
	return path, true
}

func injectSpaAppBanner(indexHTML []byte, argument string) []byte {
	meta := `<meta name="apple-itunes-app" content="app-id=6785342186, app-argument=` + html.EscapeString(argument) + `">`
	return bytes.Replace(indexHTML, []byte("</head>"), []byte(meta+"</head>"), 1)
}
