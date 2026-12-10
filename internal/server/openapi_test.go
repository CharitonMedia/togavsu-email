package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

type openAPIOp struct {
	OperationID string `json:"operationId"`
	Summary     string `json:"summary"`
	Parameters  []struct {
		Name string `json:"name"`
		In   string `json:"in"`
	} `json:"parameters"`
}

type openAPIFile struct {
	Servers []struct {
		URL string `json:"url"`
	} `json:"servers"`
	Paths map[string]map[string]openAPIOp `json:"paths"`
}

func loadOpenAPI(t *testing.T) openAPIFile {
	t.Helper()
	var doc openAPIFile
	if err := json.Unmarshal(OpenAPI(), &doc); err != nil {
		t.Fatalf("openapi.json does not parse: %v", err)
	}
	return doc
}

var pathParam = regexp.MustCompile(`\{([a-z_]+)\}`)

// TestOpenAPICoversEveryAPIRoute fails when a registered /api/ route is missing from
// openapi.json, when the file names a route the module doesn't serve, or when an
// operation lacks an operationId, a summary, or a path parameter. The core turns each
// operation into an MCP tool, so this is what keeps a bot able to do what a screen does.
func TestOpenAPICoversEveryAPIRoute(t *testing.T) {
	doc := loadOpenAPI(t)
	if len(doc.Servers) != one || doc.Servers[zero].URL != ModulePrefix {
		t.Fatalf("servers = %+v, want one server with url %s", doc.Servers, ModulePrefix)
	}

	documented := map[string]bool{}
	ids := map[string]string{}
	for path, ops := range doc.Paths {
		for method, op := range ops {
			key := strings.ToUpper(method) + " " + path
			documented[key] = true
			if op.OperationID == "" {
				t.Errorf("%s has no operationId", key)
			} else if prev, dup := ids[op.OperationID]; dup {
				t.Errorf("operationId %s is used by %s and %s", op.OperationID, prev, key)
			} else {
				ids[op.OperationID] = key
			}
			if strings.TrimSpace(op.Summary) == "" {
				t.Errorf("%s has no summary", key)
			}
			for _, m := range pathParam.FindAllStringSubmatch(path, -one) {
				found := false
				for _, p := range op.Parameters {
					found = found || (p.In == "path" && p.Name == m[one])
				}
				if !found {
					t.Errorf("%s does not describe its path parameter %s", key, m[one])
				}
			}
		}
	}

	served := map[string]bool{}
	for _, rt := range (&Server{}).routes() {
		served[rt.pattern] = true
		method, path, _ := strings.Cut(rt.pattern, " ")
		if !strings.HasPrefix(path, "/api/") || path == "/api/openapi.json" {
			continue
		}
		if !documented[method+" "+path] {
			t.Errorf("%s is served but missing from openapi.json", rt.pattern)
		}
	}
	for key := range documented {
		if !served[key] {
			t.Errorf("openapi.json lists %s, which the module doesn't serve", key)
		}
	}
}

// TestOpenAPIServed checks the handler serves the embedded file without a context token.
func TestOpenAPIServed(t *testing.T) {
	w := httptest.NewRecorder()
	(&Server{}).Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/openapi.json", nil))
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" || w.Body.String() != string(OpenAPI()) {
		t.Fatalf("GET /api/openapi.json: %d %q", w.Code, w.Header().Get("Content-Type"))
	}
}
