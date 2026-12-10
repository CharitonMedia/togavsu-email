package server

import (
	_ "embed"
	"net/http"
)

// app.js: the frames' small script. Pages work as plain forms without it; it adds the
// Defer all confirmation and opens OAuth consent pages in their own window, sending the
// page's frame CSRF token with that JSON post.
const appScript = `(function () {
  "use strict";
  document.addEventListener("submit", function (e) {
    var f = e.target;
    if (f.dataset.confirm && !window.confirm(f.dataset.confirm)) { e.preventDefault(); return; }
    if (f.hasAttribute("data-oauth")) {
      e.preventDefault();
      var body = {}; new FormData(f).forEach(function (v, k) { body[k] = v; });
      if (e.submitter && e.submitter.name) { body[e.submitter.name] = e.submitter.value; }
      start(body);
    }
  });
  document.addEventListener("click", function (e) {
    var id = e.target.getAttribute && e.target.getAttribute("data-oauth-reconnect");
    if (id) { start({ account_id: id }); }
  });
  function start(body) {
    var ctx = new URLSearchParams(window.location.search).get("context") || "";
    // The core refuses a signed-in frame write without this page's frame CSRF token,
    // which the page's forms carry in their hidden csrf field; a JSON post sends it as
    // the X-CSRF-Token header.
    var tok = document.querySelector('input[name="csrf"]');
    delete body.csrf;
    fetch(window.location.pathname.replace(/\/[^\/]*$/, "") + "/api/oauth/start?context=" + encodeURIComponent(ctx), {
      method: "POST", headers: { "Content-Type": "application/json", "X-CSRF-Token": tok ? tok.value : "" }, body: JSON.stringify(body)
    }).then(function (r) { return r.json(); }).then(function (res) {
      if (res.url) { window.open(res.url, "_blank", "noopener"); } else { window.alert(res.detail || "The sign-in could not start."); }
    });
  }
})();
`

func appJS(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(appScript))
}

// openAPIDoc describes the module's API for bots, the add-in and integrators. The core
// turns each operation into an MCP tool, so every /api/ route is in it (openapi_test.go).
//
//go:embed openapi.json
var openAPIDoc []byte

// OpenAPI returns the module's API description (served at /m/email/api/openapi.json).
func OpenAPI() []byte { return openAPIDoc }

func openAPI(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(openAPIDoc)
}
