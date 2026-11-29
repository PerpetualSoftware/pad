package server

import (
	"net/http"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestCreateCollection_WhitespaceNameRefused(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)
	path := "/api/v1/workspaces/" + slug + "/collections"

	beforeRR := doRequest(srv, "GET", path, nil)
	if beforeRR.Code != http.StatusOK {
		t.Fatalf("list collections before create: expected 200, got %d: %s", beforeRR.Code, beforeRR.Body.String())
	}
	var before []models.Collection
	parseJSON(t, beforeRR, &before)

	for _, name := range []string{"   ", "\t\n "} {
		rr := doRequest(srv, "POST", path, map[string]interface{}{"name": name})
		if rr.Code != http.StatusBadRequest {
			t.Errorf("name %q: expected 400, got %d: %s", name, rr.Code, rr.Body.String())
		}
		var envelope struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		parseJSON(t, rr, &envelope)
		if envelope.Error.Code != "bad_request" || envelope.Error.Message != "Name is required" {
			t.Errorf("name %q: expected bad_request with message %q, got code %q and message %q", name, "Name is required", envelope.Error.Code, envelope.Error.Message)
		}
	}

	afterRR := doRequest(srv, "GET", path, nil)
	if afterRR.Code != http.StatusOK {
		t.Fatalf("list collections after rejected creates: expected 200, got %d: %s", afterRR.Code, afterRR.Body.String())
	}
	var after []models.Collection
	parseJSON(t, afterRR, &after)
	if len(after) != len(before) {
		t.Errorf("rejected creates changed collection count: got %d, want %d", len(after), len(before))
	}
}

func TestCreateCollection_NameTrimmed(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	rr := doRequest(srv, "POST", "/api/v1/workspaces/"+slug+"/collections", map[string]interface{}{
		"name": "  Spaced Out  ",
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create collection: expected 201, got %d: %s", rr.Code, rr.Body.String())
	}
	var coll models.Collection
	parseJSON(t, rr, &coll)
	if coll.Name != "Spaced Out" || coll.Slug != "spaced-out" {
		t.Errorf("created collection: got name %q and slug %q, want %q and %q", coll.Name, coll.Slug, "Spaced Out", "spaced-out")
	}
}

func TestUpdateCollection_WhitespaceNameRefused(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	createRR := doRequest(srv, "POST", "/api/v1/workspaces/"+slug+"/collections", map[string]interface{}{
		"name": "Original",
	})
	if createRR.Code != http.StatusCreated {
		t.Fatalf("create collection: expected 201, got %d: %s", createRR.Code, createRR.Body.String())
	}
	var coll models.Collection
	parseJSON(t, createRR, &coll)
	path := "/api/v1/workspaces/" + slug + "/collections/" + coll.Slug

	rr := doRequest(srv, "PATCH", path, map[string]interface{}{"name": "   "})
	if rr.Code != http.StatusBadRequest {
		t.Errorf("whitespace name: expected 400, got %d: %s", rr.Code, rr.Body.String())
	}
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	parseJSON(t, rr, &envelope)
	if envelope.Error.Code != "bad_request" || envelope.Error.Message != "Name is required" {
		t.Errorf("expected bad_request with message %q, got code %q and message %q", "Name is required", envelope.Error.Code, envelope.Error.Message)
	}

	getRR := doRequest(srv, "GET", path, nil)
	if getRR.Code != http.StatusOK {
		t.Fatalf("original slug after rejected rename: expected 200, got %d: %s", getRR.Code, getRR.Body.String())
	}
	var refetched models.Collection
	parseJSON(t, getRR, &refetched)
	if refetched.Name != coll.Name || refetched.Slug != coll.Slug {
		t.Errorf("rejected rename changed collection: got name %q and slug %q, want %q and %q", refetched.Name, refetched.Slug, coll.Name, coll.Slug)
	}
}

func TestUpdateCollection_NameTrimmed(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)
	path := "/api/v1/workspaces/" + slug + "/collections"

	createRR := doRequest(srv, "POST", path, map[string]interface{}{"name": "Original"})
	if createRR.Code != http.StatusCreated {
		t.Fatalf("create collection: expected 201, got %d: %s", createRR.Code, createRR.Body.String())
	}
	var coll models.Collection
	parseJSON(t, createRR, &coll)

	rr := doRequest(srv, "PATCH", path+"/"+coll.Slug, map[string]interface{}{"name": "  Renamed  "})
	if rr.Code != http.StatusOK {
		t.Fatalf("rename collection: expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var renamed models.Collection
	parseJSON(t, rr, &renamed)

	getRR := doRequest(srv, "GET", path+"/"+renamed.Slug, nil)
	if getRR.Code != http.StatusOK {
		t.Fatalf("get renamed collection: expected 200, got %d: %s", getRR.Code, getRR.Body.String())
	}
	var refetched models.Collection
	parseJSON(t, getRR, &refetched)
	if refetched.Name != "Renamed" {
		t.Errorf("renamed collection: got name %q, want %q", refetched.Name, "Renamed")
	}
}

func TestUpdateCollection_EmptyNameRefused(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	createRR := doRequest(srv, "POST", "/api/v1/workspaces/"+slug+"/collections", map[string]interface{}{
		"name": "Original",
	})
	if createRR.Code != http.StatusCreated {
		t.Fatalf("create collection: expected 201, got %d: %s", createRR.Code, createRR.Body.String())
	}
	var coll models.Collection
	parseJSON(t, createRR, &coll)
	path := "/api/v1/workspaces/" + slug + "/collections/" + coll.Slug

	rr := doRequest(srv, "PATCH", path, map[string]interface{}{"name": ""})
	if rr.Code != http.StatusBadRequest {
		t.Errorf("empty name: expected 400, got %d: %s", rr.Code, rr.Body.String())
	}
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	parseJSON(t, rr, &envelope)
	if envelope.Error.Code != "bad_request" || envelope.Error.Message != "Name is required" {
		t.Errorf("expected bad_request with message %q, got code %q and message %q", "Name is required", envelope.Error.Code, envelope.Error.Message)
	}

	getRR := doRequest(srv, "GET", path, nil)
	if getRR.Code != http.StatusOK {
		t.Fatalf("original slug after rejected rename: expected 200, got %d: %s", getRR.Code, getRR.Body.String())
	}
	var refetched models.Collection
	parseJSON(t, getRR, &refetched)
	if refetched.Name != coll.Name || refetched.Slug != coll.Slug {
		t.Errorf("rejected rename changed collection: got name %q and slug %q, want %q and %q", refetched.Name, refetched.Slug, coll.Name, coll.Slug)
	}

	rr = doRequest(srv, "PATCH", path, map[string]interface{}{"description": "x"})
	if rr.Code != http.StatusOK {
		t.Fatalf("omitted name: expected 200, got %d: %s", rr.Code, rr.Body.String())
	}

	rr = doRequest(srv, "PATCH", path, map[string]interface{}{"name": "Renamed"})
	if rr.Code != http.StatusOK {
		t.Fatalf("real rename: expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
}
